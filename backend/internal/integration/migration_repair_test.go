//go:build integration

package integration

import (
	"testing"
	"time"

	dbfs "boilerplate/db"
	"boilerplate/internal/platform/db/sqlcgen"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

// Reproduce the deployed version history in its own database inside the disposable container:
// versions 2, 3 and 9 are recorded but their tables are missing, so the repair migration must
// recreate all four and keep data on re-application.
func TestRepairLegacyTelegramAndIMAP(t *testing.T) {
	const database = "legacy_repair"
	// The container is shared by the whole package and may be reused between runs.
	if _, err := pool.Exec(ctx, "DROP DATABASE IF EXISTS "+database+" WITH (FORCE)"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "CREATE DATABASE "+database); err != nil {
		t.Fatal(err)
	}
	cfg := pool.Config()
	cfg.ConnConfig.Database = database
	legacy, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	sqlDB := stdlib.OpenDBFromPool(legacy)
	defer sqlDB.Close()
	migrator, err := goose.NewProvider(goose.DialectPostgres, sqlDB, dbfs.Migrations())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = migrator.UpTo(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if _, err = legacy.Exec(ctx, `DROP TABLE IF EXISTS telegram_update_receipts, imap_accounts,
            telegram_google_pending, telegram_widget_messages;
        INSERT INTO goose_db_version(version_id,is_applied) VALUES(9,true)`); err != nil {
		t.Fatal(err)
	}
	if _, err = migrator.Up(ctx); err != nil {
		t.Fatal(err)
	}

	q := sqlcgen.New(legacy)
	if n, err := q.ClaimTelegramUpdate(ctx, 123); err != nil || n != 1 {
		t.Fatalf("claim: %d %v", n, err)
	}
	userID := uuid.New()
	if _, err = legacy.Exec(ctx, "INSERT INTO users(id,email,password_hash,name) VALUES ($1,'test@example.test','hash','test')", userID); err != nil {
		t.Fatal(err)
	}
	args := sqlcgen.SaveIMAPParams{UserID: userID, Provider: "yandex", Email: "test@example.test", PasswordEnc: []byte("sealed")}
	if err = q.SaveIMAP(ctx, args); err != nil {
		t.Fatal(err)
	}
	if _, err = q.SavePendingTelegramGoogle(ctx, sqlcgen.SavePendingTelegramGoogleParams{
		UserID: userID, Email: "google@example.test", RefreshTokenEnc: []byte("refresh"), ExpiresAt: time.Now().Add(10 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	var linkID uuid.UUID
	if err = legacy.QueryRow(ctx,
		"INSERT INTO telegram_links(telegram_user_id,chat_id,user_id) VALUES (7001,8001,$1) RETURNING id", userID).Scan(&linkID); err != nil {
		t.Fatal(err)
	}
	widget := sqlcgen.SaveTelegramWidgetMessageParams{ChatID: 8001, MessageID: 9001, LinkID: linkID, Kind: "list"}
	if err = q.SaveTelegramWidgetMessage(ctx, widget); err != nil {
		t.Fatal(err)
	}

	// Re-running the repair (e.g. after a redeploy that lost only its version row)
	// must be a no-op for existing data.
	if _, err = legacy.Exec(ctx, "DELETE FROM goose_db_version WHERE version_id = 10"); err != nil {
		t.Fatal(err)
	}
	if _, err = migrator.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := q.ClaimTelegramUpdate(ctx, 123); err != nil || n != 0 {
		t.Fatalf("lost receipt: %d %v", n, err)
	}
	if a, err := q.GetIMAP(ctx, userID); err != nil || string(a.PasswordEnc) != "sealed" {
		t.Fatalf("lost mailbox: %v", err)
	}
	if p, err := q.PendingTelegramGoogle(ctx, userID); err != nil || p.Email != "google@example.test" {
		t.Fatalf("lost google link: %v", err)
	}
	if kind, err := q.GetTelegramWidgetKind(ctx, sqlcgen.GetTelegramWidgetKindParams{ChatID: 8001, MessageID: 9001, LinkID: linkID}); err != nil || kind != "list" {
		t.Fatalf("lost widget: %q %v", kind, err)
	}
}
