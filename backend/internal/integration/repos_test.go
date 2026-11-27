//go:build integration

package integration

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/modules/ai"
	"boilerplate/internal/modules/audit"
	"boilerplate/internal/modules/auth"
	"boilerplate/internal/modules/files"
	"boilerplate/internal/modules/items"
	"boilerplate/internal/modules/jobs"
	"boilerplate/internal/modules/permissions"
	"boilerplate/internal/modules/rag"
	"boilerplate/internal/modules/users"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
)

func newUser(t *testing.T) auth.User {
	t.Helper()
	u, err := auth.NewRepository(pool).CreateUser(ctx, uniq("u")+"@example.com", "hash", "Test")
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestAuthRepository(t *testing.T) {
	repo := auth.NewRepository(pool)
	email := uniq("Mixed") + "@Example.com"
	u, err := repo.CreateUser(ctx, email, "h", "n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateUser(ctx, strings_ToLower(email), "h", "n"); !apperr.Is(err, "email_taken") {
		t.Fatalf("emails are case-insensitive (citext): %v", err)
	}
	if got, err := repo.GetUserByEmail(ctx, strings_ToLower(email)); err != nil || got.ID != u.ID {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := repo.GetUserByEmail(ctx, "ghost@example.com"); !apperr.Is(err, "not_found") {
		t.Fatalf("%v", err)
	}

	fam := uuid.New()
	if err := repo.CreateRefreshToken(ctx, u.ID, fam, "hash-"+fam.String(), time.Now().Add(time.Hour), "1.1.1.1", "ua"); err != nil {
		t.Fatal(err)
	}
	rt, err := repo.GetRefreshTokenByHash(ctx, "hash-"+fam.String())
	if err != nil || rt.FamilyID != fam || rt.UsedAt != nil {
		t.Fatalf("%+v %v", rt, err)
	}
	// Rotation is atomic: of many concurrent refreshes exactly one wins.
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, err := repo.MarkRefreshTokenUsed(ctx, rt.ID); err == nil && ok {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d concurrent refreshes won, want exactly 1", wins.Load())
	}
	if err := repo.RevokeFamily(ctx, fam); err != nil {
		t.Fatal(err)
	}
	if rt, _ = repo.GetRefreshTokenByHash(ctx, "hash-"+fam.String()); rt.RevokedAt == nil {
		t.Fatal("family not revoked")
	}
	if _, err := repo.GetRefreshTokenByHash(ctx, "missing"); !apperr.Is(err, "not_found") {
		t.Fatalf("%v", err)
	}
}

func strings_ToLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func TestPermissionsRepository(t *testing.T) {
	repo := permissions.NewRepository(pool)
	defs := []permissions.Def{
		{Name: "it:read", Description: "read", DefaultRoles: []string{permissions.RoleUser}},
		{Name: "it:write:any", Description: "write any"},
	}
	for i := 0; i < 3; i++ { // idempotent; concurrent replicas are serialised by an advisory lock
		if err := repo.Sync(ctx, defs); err != nil {
			t.Fatal(err)
		}
	}
	roles, err := repo.ListRoles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]permissions.Role{}
	for _, r := range roles {
		by[r.Name] = r
	}
	if !by["admin"].IsSystem || len(by["admin"].Permissions) != 2 || len(by["user"].Permissions) != 1 || by["user"].Permissions[0] != "it:read" {
		t.Fatalf("matrix: %+v", by)
	}
	// A change by the operator survives the next sync; removed permissions disappear everywhere.
	if err := repo.SetRolePermissions(ctx, by["user"].ID, []string{}); err != nil {
		t.Fatal(err)
	}
	if err := repo.Sync(ctx, defs[:1]); err != nil {
		t.Fatal(err)
	}
	roles, _ = repo.ListRoles(ctx)
	for _, r := range roles {
		if r.Name == "user" && len(r.Permissions) != 0 {
			t.Fatalf("operator change was overwritten: %+v", r)
		}
		if r.Name == "admin" && (len(r.Permissions) != 1 || r.Permissions[0] != "it:read") {
			t.Fatalf("stale permission left behind: %+v", r)
		}
	}

	u := newUser(t)
	custom, err := repo.CreateRole(ctx, uniq("r"), "d")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateRole(ctx, custom.Name, "d"); !apperr.Is(err, "role_exists") {
		t.Fatalf("%v", err)
	}
	if err := repo.SetRolePermissions(ctx, custom.ID, []string{"it:read"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetUserRoles(ctx, u.ID, []uuid.UUID{custom.ID}); err != nil {
		t.Fatal(err)
	}
	if eff, _ := repo.Effective(ctx, u.ID); len(eff) != 1 || eff[0] != "it:read" {
		t.Fatalf("effective: %v", eff)
	}
	if err := repo.SetUserRoles(ctx, u.ID, []uuid.UUID{uuid.New()}); !apperr.Is(err, "not_found") {
		t.Fatalf("unknown role: %v", err)
	}
	if err := repo.DeleteRole(ctx, custom.ID); err != nil {
		t.Fatal(err)
	}
	if eff, _ := repo.Effective(ctx, u.ID); len(eff) != 0 {
		t.Fatalf("deleting a role must remove its permissions from members: %v", eff)
	}
	if err := repo.DeleteRole(ctx, by["admin"].ID); !apperr.Is(err, "not_found") {
		t.Fatalf("system roles cannot be deleted at the SQL level: %v", err)
	}
}

func TestItemsRepository(t *testing.T) {
	repo := items.NewRepository(pool)
	alice, bob := newUser(t), newUser(t)
	for i := 0; i < 25; i++ {
		status := "todo"
		if i%5 == 0 {
			status = "done"
		}
		if _, err := repo.Create(ctx, alice.ID, "Task "+string(rune('A'+i%26)), "", status); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond) // distinct created_at for stable ordering
	}
	if _, err := repo.Create(ctx, bob.ID, "Bob's task", "", "todo"); err != nil {
		t.Fatal(err)
	}
	pg := pagination.Params{Page: 1, PerPage: 10}
	list, total, err := repo.List(ctx, items.Filter{OwnerID: &alice.ID}, pg)
	if err != nil || total != 25 || len(list) != 10 {
		t.Fatalf("%d %d %v", total, len(list), err)
	}
	for i := 1; i < len(list); i++ {
		if list[i].CreatedAt.After(list[i-1].CreatedAt) {
			t.Fatal("newest first")
		}
	}
	page3, _, _ := repo.List(ctx, items.Filter{OwnerID: &alice.ID}, pagination.Params{Page: 3, PerPage: 10})
	if len(page3) != 5 {
		t.Fatalf("last page: %d", len(page3))
	}
	if _, total, _ := repo.List(ctx, items.Filter{OwnerID: &alice.ID, Status: "done"}, pg); total != 5 {
		t.Fatalf("status filter: %d", total)
	}
	if _, total, _ := repo.List(ctx, items.Filter{OwnerID: &bob.ID, Query: "bob's"}, pg); total != 1 {
		t.Fatalf("case-insensitive search: %d", total)
	}
	if _, total, _ := repo.List(ctx, items.Filter{OwnerID: &bob.ID}, pg); total != 1 {
		t.Fatal("owners must not see each other's rows")
	}
	it, _ := repo.Create(ctx, alice.ID, "x", "", "todo")
	it.Title, it.Status = "y", "done"
	if got, err := repo.Update(ctx, it); err != nil || got.Title != "y" || !got.UpdatedAt.After(it.CreatedAt) {
		t.Fatalf("%+v %v", got, err)
	}
	if err := repo.Delete(ctx, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(ctx, it.ID); !apperr.Is(err, "not_found") {
		t.Fatalf("%v", err)
	}
	if _, err := repo.Create(ctx, alice.ID, "bad", "", "archived"); err == nil {
		t.Fatal("the status CHECK constraint must reject unknown statuses")
	}
}

func TestAuditRepository(t *testing.T) {
	repo := audit.NewRepository(pool)
	actor := newUser(t)
	tag := uniq("res")
	now := time.Now().UTC()
	for i, e := range []audit.Event{
		{ActorID: &actor.ID, Action: "auth.login", ResourceType: "user", ResourceID: tag, Result: audit.Success, At: now.Add(-2 * time.Hour)},
		{ActorID: &actor.ID, Action: "auth.login", ResourceType: "user", ResourceID: tag, Result: audit.Failure, At: now.Add(-time.Hour)},
		{ActorID: &actor.ID, Action: "items.create", ResourceType: "item", ResourceID: tag, Result: audit.Success, At: now,
			Metadata: map[string]any{"k": "v"}, IP: "10.0.0.1", UserAgent: "ua", RequestID: "rid"},
	} {
		if err := repo.Insert(ctx, e); err != nil {
			t.Fatalf("%d: %v", i, err)
		}
	}
	pg := pagination.Params{Page: 1, PerPage: 20}
	all, total, err := repo.List(ctx, audit.Filter{ActorID: &actor.ID}, pg)
	if err != nil || total != 3 || all[0].Action != "items.create" {
		t.Fatalf("newest first: %+v %v", all, err)
	}
	if all[0].IP != "10.0.0.1" || all[0].RequestID != "rid" || string(all[0].Metadata) != `{"k": "v"}` {
		t.Fatalf("%+v", all[0])
	}
	check := func(name string, f audit.Filter, want int64) {
		t.Helper()
		f.ActorID = &actor.ID
		if _, n, err := repo.List(ctx, f, pg); err != nil || n != want {
			t.Errorf("%s: got %d (%v), want %d", name, n, err, want)
		}
	}
	check("action prefix", audit.Filter{Action: "auth."}, 2)
	check("result", audit.Filter{Result: audit.Failure}, 1)
	check("resource type", audit.Filter{ResourceType: "item"}, 1)
	check("resource id", audit.Filter{ResourceID: tag}, 3)
	from, to := now.Add(-90*time.Minute), now.Add(-30*time.Minute)
	check("time range", audit.Filter{From: &from, To: &to}, 1)
}

func TestJobsRepository(t *testing.T) {
	repo := jobs.NewRepository(pool)
	owner := newUser(t)
	id := uuid.New()
	j, err := repo.Create(ctx, id, "demo", &owner.ID, []byte(`{"a":1}`))
	if err != nil || j.Status != jobs.StatusQueued {
		t.Fatalf("%+v %v", j, err)
	}
	j, _ = repo.MarkRunning(ctx, id)
	if j.Status != jobs.StatusRunning || j.Attempts != 1 || j.StartedAt == nil {
		t.Fatalf("%+v", j)
	}
	j, _ = repo.UpdateProgress(ctx, id, 40, "working")
	if j.Progress != 40 {
		t.Fatalf("%+v", j)
	}
	if j, _ = repo.MarkFailed(ctx, id, jobs.StatusRetrying, "boom"); j.Status != jobs.StatusRetrying || j.FinishedAt != nil {
		t.Fatalf("a retrying job is not finished: %+v", j)
	}
	if j, _ = repo.MarkRunning(ctx, id); j.Attempts != 2 || j.Error != "" {
		t.Fatalf("%+v", j)
	}
	j, _ = repo.MarkSucceeded(ctx, id, []byte(`{"ok":true}`))
	if j.Status != jobs.StatusSucceeded || j.Progress != 100 || j.FinishedAt == nil || string(j.Result) != `{"ok": true}` {
		t.Fatalf("%+v", j)
	}
	if _, err := repo.MarkRunning(ctx, id); err == nil {
		// MarkRunning accepts queued/retrying/running only; a succeeded job must not restart.
		got, _ := repo.Get(ctx, id)
		if got.Status != jobs.StatusSucceeded {
			t.Fatalf("a finished job was restarted: %+v", got)
		}
	}
	mine, total, _ := repo.List(ctx, jobs.Filter{OwnerID: &owner.ID, Status: jobs.StatusSucceeded}, pagination.Params{Page: 1, PerPage: 10})
	if total != 1 || len(mine) != 1 {
		t.Fatalf("%d", total)
	}
}

func TestFilesAndRAGStore(t *testing.T) {
	owner, other := newUser(t), newUser(t)
	frepo := files.NewRepository(pool)
	f, err := frepo.Create(ctx, files.File{ID: uuid.New(), OwnerID: owner.ID, StorageKey: uuid.NewString() + ".txt",
		OriginalName: "a.txt", Mime: "text/plain", Size: 3, SHA256: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	rrepo := rag.NewRepository(pool)
	doc, err := rrepo.Create(ctx, owner.ID, "hr", f.ID, "a.txt")
	if err != nil || doc.Status != rag.StatusProcessing {
		t.Fatalf("%+v %v", doc, err)
	}
	store := rag.NewPgVectorStore(pool)
	m := ai.NewMock()
	texts := []string{"Employees get 28 days of paid vacation per year.", "Laptops are replaced every three years.", "Remote work is allowed three days a week."}
	vecs, _, _ := m.Embed(ctx, texts)
	chunks := make([]rag.Chunk, len(texts))
	for i := range texts {
		chunks[i] = rag.Chunk{Index: i, Content: texts[i], Embedding: vecs[i]}
	}
	if err := store.Replace(ctx, doc, chunks); err != nil {
		t.Fatal(err)
	}
	if err := store.Replace(ctx, doc, chunks); err != nil { // re-ingestion replaces, never duplicates
		t.Fatal(err)
	}
	var count int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM rag_chunks WHERE document_id = $1`, doc.ID).Scan(&count)
	if count != 3 {
		t.Fatalf("Replace must be idempotent: %d chunks", count)
	}
	q, _, _ := m.Embed(ctx, []string{"how many vacation days"})
	search := func(owner uuid.UUID, collection string, emb []float32) []rag.Hit {
		hits, err := store.Search(ctx, rag.Query{OwnerID: owner, Collection: collection, Embedding: emb, TopK: 3})
		if err != nil {
			t.Fatal(err)
		}
		return hits
	}
	if hits := search(owner.ID, "", q[0]); len(hits) != 0 {
		t.Fatalf("documents still processing must not be searchable: %d", len(hits))
	}
	if _, err := rrepo.SetStatus(ctx, doc.ID, rag.StatusReady, "", 3); err != nil {
		t.Fatal(err)
	}
	hits := search(owner.ID, "", q[0])
	if len(hits) != 3 || hits[0].Index != 0 || hits[0].Score <= hits[1].Score || hits[0].DocumentName != "a.txt" {
		t.Fatalf("cosine ranking: %+v", hits)
	}
	if len(search(owner.ID, "hr", q[0])) != 3 || len(search(owner.ID, "other", q[0])) != 0 {
		t.Fatal("collection filter")
	}
	if len(search(other.ID, "", q[0])) != 0 {
		t.Fatal("another owner's vectors leaked")
	}
	if len(search(owner.ID, "", []float32{1, 0, 0})) != 0 {
		t.Fatal("vectors of a different dimension must be ignored, not crash")
	}
	if err := rrepo.Delete(ctx, doc.ID); err != nil {
		t.Fatal(err)
	}
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM rag_chunks WHERE document_id = $1`, doc.ID).Scan(&count)
	if count != 0 {
		t.Fatal("deleting a document must cascade to its chunks")
	}
}

func TestAIUsageRepository(t *testing.T) {
	repo := ai.NewUsageRepository(pool)
	u := newUser(t)
	for i := 0; i < 3; i++ {
		if err := repo.Insert(ctx, &u.ID, "mock", "mock-1", "chat", ai.Usage{InputTokens: 100, OutputTokens: 20}, 0.5, "rid"); err != nil {
			t.Fatal(err)
		}
	}
	since := time.Now().Add(-time.Hour)
	if n, _ := repo.TokensSince(ctx, u.ID, since); n != 360 {
		t.Fatalf("%d", n)
	}
	reqs, in, out, cost, _ := repo.Summary(ctx, u.ID, since)
	if reqs != 3 || in != 300 || out != 60 || cost != 1.5 {
		t.Fatalf("%d %d %d %v", reqs, in, out, cost)
	}
	if n, _ := repo.TokensSince(ctx, u.ID, time.Now().Add(time.Hour)); n != 0 {
		t.Fatal("window start must be respected")
	}
}

func TestUsersRepository(t *testing.T) {
	repo := users.NewRepository(pool)
	prepo := permissions.NewRepository(pool)
	if err := prepo.Sync(ctx, []permissions.Def{{Name: "x:y"}}); err != nil {
		t.Fatal(err)
	}
	u := newUser(t)
	got, err := repo.Get(ctx, u.ID)
	if err != nil || got.Email != u.Email || !got.IsActive || got.Roles == nil {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := repo.Get(ctx, uuid.New()); !apperr.Is(err, "not_found") {
		t.Fatalf("%v", err)
	}
	if h, _ := repo.PasswordHash(ctx, u.ID); h != "hash" {
		t.Fatalf("hash: %q", h)
	}
	if err := repo.UpdatePassword(ctx, u.ID, "new-hash"); err != nil {
		t.Fatal(err)
	}
	if h, _ := repo.PasswordHash(ctx, u.ID); h != "new-hash" {
		t.Fatalf("hash: %q", h)
	}
	if n, err := repo.UpdateName(ctx, u.ID, "Renamed"); err != nil || n.Name != "Renamed" {
		t.Fatalf("%+v %v", n, err)
	}
	off, name := false, "Admin edit"
	if a, err := repo.AdminUpdate(ctx, u.ID, &name, &off); err != nil || a.IsActive || a.Name != "Admin edit" {
		t.Fatalf("%+v %v", a, err)
	}
	if a, _ := repo.AdminUpdate(ctx, u.ID, nil, nil); a.Name != "Admin edit" || a.IsActive {
		t.Fatalf("nil fields must keep their values: %+v", a)
	}
	// Search and pagination.
	tag := uniq("needle")
	for i := 0; i < 3; i++ {
		if _, err := auth.NewRepository(pool).CreateUser(ctx, tag+string(rune('a'+i))+"@example.com", "h", ""); err != nil {
			t.Fatal(err)
		}
	}
	list, total, err := repo.List(ctx, tag, pagination.Params{Page: 1, PerPage: 2})
	if err != nil || total != 3 || len(list) != 2 {
		t.Fatalf("%d %d %v", total, len(list), err)
	}

	// Last-admin guard works on real role data.
	adminRole, _ := prepo.ListRoles(ctx)
	var adminID uuid.UUID
	for _, r := range adminRole {
		if r.Name == permissions.RoleAdmin {
			adminID = r.ID
		}
	}
	if adminID == uuid.Nil {
		t.Fatal("admin role missing")
	}
	only := newUser(t)
	if _, err := pool.Exec(ctx, `DELETE FROM user_roles WHERE role_id = $1`, adminID); err != nil {
		t.Fatal(err)
	}
	if err := prepo.SetUserRoles(ctx, only.ID, []uuid.UUID{adminID}); err != nil {
		t.Fatal(err)
	}
	if last, err := repo.IsLastActiveAdmin(ctx, only.ID); err != nil || !last {
		t.Fatalf("sole admin: %v %v", last, err)
	}
	second := newUser(t)
	_ = prepo.SetUserRoles(ctx, second.ID, []uuid.UUID{adminID})
	if last, _ := repo.IsLastActiveAdmin(ctx, only.ID); last {
		t.Fatal("with two admins neither is the last")
	}
	if last, _ := repo.IsLastActiveAdmin(ctx, u.ID); last {
		t.Fatal("a non-admin is never the last admin")
	}
	if err := repo.RevokeSessions(ctx, only.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(ctx, second.ID); !apperr.Is(err, "not_found") {
		t.Fatalf("%v", err)
	}
	// The dev seed admin must keep working for the other tests that share this database.
	if _, err := pool.Exec(ctx, `INSERT INTO user_roles (user_id, role_id) SELECT id, $1 FROM users WHERE email = 'admin@local.dev' ON CONFLICT DO NOTHING`, adminID); err != nil {
		t.Fatal(err)
	}
}
