//go:build integration

// Package integration runs against real Postgres (pgvector) and Redis started
// by testcontainers. Run with `make test-integration` (needs Docker).
package integration

import (
	"context"
	"fmt"
	"log"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	dbfs "boilerplate/db"
	"boilerplate/internal/platform/db"
	"boilerplate/internal/platform/redisx"
)

var (
	pgURL    string
	redisURL string
	pool     *pgxpool.Pool
)

func TestMain(m *testing.M) {
	ctx := context.Background()
	pg, err := tcpostgres.Run(ctx, "pgvector/pgvector:pg17",
		tcpostgres.WithDatabase("app"), tcpostgres.WithUsername("app"), tcpostgres.WithPassword("app"),
		tcpostgres.BasicWaitStrategies())
	if err != nil {
		log.Fatalf("start postgres: %v", err)
	}
	rd, err := tcredis.Run(ctx, "redis:7-alpine")
	if err != nil {
		log.Fatalf("start redis: %v", err)
	}
	if pgURL, err = pg.ConnectionString(ctx, "sslmode=disable"); err != nil {
		log.Fatal(err)
	}
	if redisURL, err = rd.ConnectionString(ctx); err != nil {
		log.Fatal(err)
	}
	if pool, err = db.Connect(ctx, db.Options{URL: pgURL, MaxConns: 20}); err != nil {
		log.Fatal(err)
	}
	if err := db.Migrate(ctx, pool, dbfs.Migrations()); err != nil {
		log.Fatal(err)
	}
	code := m.Run()
	pool.Close()
	_ = testcontainers.TerminateContainer(pg)
	_ = testcontainers.TerminateContainer(rd)
	os.Exit(code)
}

var ctx = context.Background()

func uniq(prefix string) string { return fmt.Sprintf("%s-%s", prefix, uuid.NewString()[:8]) }

// newRedis connects to the shared Redis and waits until it is reported up.
func newRedis(t *testing.T) *redisx.Client {
	t.Helper()
	rc, err := redisx.New(redisURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rc.Close() })
	if !rc.Up() {
		t.Fatal("redis is not up")
	}
	return rc
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
