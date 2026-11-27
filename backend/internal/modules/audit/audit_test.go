package audit

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"boilerplate/internal/platform/queue"
	"boilerplate/internal/shared/pagination"
	"boilerplate/internal/shared/reqctx"
	"boilerplate/internal/shared/testutil"
)

type fakeRepo struct {
	mu      sync.Mutex
	entries []Entry
	fail    bool
}

func (r *fakeRepo) Insert(_ context.Context, e Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail {
		return errors.New("db down")
	}
	meta, _ := json.Marshal(e.Metadata)
	r.entries = append(r.entries, Entry{ID: int64(len(r.entries) + 1), ActorID: e.ActorID, ActorEmail: e.ActorEmail,
		Action: e.Action, ResourceType: e.ResourceType, ResourceID: e.ResourceID, Metadata: meta, IP: e.IP,
		UserAgent: e.UserAgent, RequestID: e.RequestID, Result: e.Result, CreatedAt: e.At})
	return nil
}

func (r *fakeRepo) List(_ context.Context, f Filter, _ pagination.Params) ([]Entry, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Entry
	for _, e := range r.entries {
		if f.ActorID != nil && (e.ActorID == nil || *e.ActorID != *f.ActorID) {
			continue
		}
		if f.Action != "" && len(e.Action) >= len(f.Action) && e.Action[:len(f.Action)] != f.Action {
			continue
		}
		if f.Result != "" && e.Result != f.Result {
			continue
		}
		out = append(out, e)
	}
	return out, int64(len(out)), nil
}

func (r *fakeRepo) all() []Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Entry(nil), r.entries...)
}

func reqCtx(p *reqctx.Principal) context.Context {
	ctx := reqctx.WithMeta(context.Background(), reqctx.Meta{RequestID: "req-1", IP: "203.0.113.9", UserAgent: "curl/8"})
	if p != nil {
		ctx = reqctx.WithPrincipal(ctx, p)
	}
	return ctx
}

func TestSanitizeRedactsSecretsRecursively(t *testing.T) {
	in := map[string]any{
		"email": "a@example.com", "Password": "hunter2", "api_key": "sk-123", "refresh_token": "abc",
		"nested": map[string]any{"client_secret": "x", "ok": 1},
		"list":   []any{map[string]any{"Authorization": "Bearer x"}, "plain"},
		"long":   string(make([]byte, 5000)),
	}
	out := Sanitize(in)
	b, _ := json.Marshal(out)
	for _, leaked := range []string{"hunter2", "sk-123", `"abc"`, "Bearer x"} {
		if contains(string(b), leaked) {
			t.Fatalf("secret %q leaked: %s", leaked, b)
		}
	}
	if out["email"] != "a@example.com" || out["nested"].(map[string]any)["ok"] != 1 {
		t.Fatalf("non-secret values must survive: %v", out)
	}
	if len(out["long"].(string)) > 2100 {
		t.Fatal("long values must be truncated")
	}
	if in["Password"] != "hunter2" {
		t.Fatal("input must not be mutated")
	}
	if Sanitize(nil) != nil {
		t.Fatal("nil stays nil")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestRecordGoesThroughQueueWithRequestContext(t *testing.T) {
	repo := &fakeRepo{}
	reg := queue.NewRegistry()
	mem := queue.NewMemory(reg, 1)
	svc := NewService(repo, mem)
	svc.RegisterHandlers(reg)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = mem.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	actor := reqctx.NewPrincipal(uuid.New(), "alice@example.com")
	svc.Record(reqCtx(actor), Event{Action: "items.create", ResourceType: "item", ResourceID: "42",
		Metadata: map[string]any{"title": "x", "password": "p"}})
	if len(repo.all()) != 0 && !mem.Idle() {
		t.Log("written before the queue drained (fine, just fast)")
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(repo.all()) == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	got := repo.all()
	if len(got) != 1 {
		t.Fatalf("entries = %d", len(got))
	}
	e := got[0]
	if e.ActorID == nil || *e.ActorID != actor.UserID || e.ActorEmail != "alice@example.com" ||
		e.IP != "203.0.113.9" || e.UserAgent != "curl/8" || e.RequestID != "req-1" || e.Result != Success || e.CreatedAt.IsZero() {
		t.Fatalf("context was not captured: %+v", e)
	}
	if contains(string(e.Metadata), `"p"`) || !contains(string(e.Metadata), "[redacted]") {
		t.Fatalf("metadata not sanitised: %s", e.Metadata)
	}
}

func TestRecordFallsBackToSyncWriteWhenQueueIsDown(t *testing.T) {
	repo := &fakeRepo{}
	svc := NewService(repo, &queue.Fallback{}) // no backend at all
	svc.Record(reqCtx(nil), Event{Action: "auth.login", Result: Failure})
	got := repo.all()
	if len(got) != 1 || got[0].Result != Failure || got[0].ActorID != nil {
		t.Fatalf("event must be written synchronously: %+v", got)
	}
	// Queue down and database down: the caller still must not fail or panic.
	repo.fail = true
	svc.Record(reqCtx(nil), Event{Action: "auth.login"})
}

func TestRecordSurvivesCancelledRequest(t *testing.T) {
	repo := &fakeRepo{}
	svc := NewService(repo, &queue.Fallback{})
	ctx, cancel := context.WithCancel(reqCtx(nil))
	cancel()
	svc.Record(ctx, Event{Action: "items.delete"})
	if len(repo.all()) != 1 {
		t.Fatal("audit must be written even if the request context is cancelled")
	}
}

func TestQueueHandlerRejectsGarbage(t *testing.T) {
	reg := queue.NewRegistry()
	NewService(&fakeRepo{}, &queue.Fallback{}).RegisterHandlers(reg)
	if err := reg.Dispatch(context.Background(), TaskWrite, []byte("{broken")); !errors.Is(err, queue.ErrSkipRetry) {
		t.Fatalf("malformed payload must not be retried: %v", err)
	}
}

func TestMemoryRecorder(t *testing.T) {
	m := NewMemory()
	m.Record(reqCtx(nil), Event{Action: "a"})
	m.Record(reqCtx(nil), Event{Action: "b"})
	if got := m.Actions(); len(got) != 2 || got[1] != "b" || m.Events()[0].RequestID != "req-1" {
		t.Fatalf("%v", got)
	}
}

func TestHTTPListAndGuards(t *testing.T) {
	repo := &fakeRepo{}
	svc := NewService(repo, &queue.Fallback{})
	alice := reqctx.NewPrincipal(uuid.New(), "alice@example.com")
	bob := reqctx.NewPrincipal(uuid.New(), "bob@example.com")
	auditor := reqctx.NewPrincipal(uuid.New(), "auditor@example.com", PermRead)
	svc.Record(reqCtx(alice), Event{Action: "items.create"})
	svc.Record(reqCtx(alice), Event{Action: "auth.login", Result: Failure})
	svc.Record(reqCtx(bob), Event{Action: "items.create"})

	router := func(p *reqctx.Principal) http.Handler {
		h := NewHandler(svc)
		return testutil.Router(p, func(r chi.Router) { h.Routes(r) })
	}
	type list = pagination.Response[Entry]

	testutil.Want(t, testutil.Do(t, router(nil), "GET", "/audit", nil), http.StatusUnauthorized)
	testutil.Want(t, testutil.Do(t, router(nil), "GET", "/me/audit", nil), http.StatusUnauthorized)
	testutil.Want(t, testutil.Do(t, router(alice), "GET", "/audit", nil), http.StatusForbidden)

	rec := testutil.Do(t, router(auditor), "GET", "/audit", nil)
	testutil.Want(t, rec, http.StatusOK)
	if got := testutil.Decode[list](t, rec); got.Meta.Total != 3 {
		t.Fatalf("auditor sees %d", got.Meta.Total)
	}
	rec = testutil.Do(t, router(auditor), "GET", "/audit?actor_id="+bob.UserID.String()+"&action=items.&result=success", nil)
	if got := testutil.Decode[list](t, rec); got.Meta.Total != 1 {
		t.Fatalf("filters: %d", got.Meta.Total)
	}
	// Own log needs no permission and cannot be widened to someone else.
	rec = testutil.Do(t, router(alice), "GET", "/me/audit?actor_id="+bob.UserID.String(), nil)
	testutil.Want(t, rec, http.StatusOK)
	mine := testutil.Decode[list](t, rec)
	if mine.Meta.Total != 2 {
		t.Fatalf("alice sees %d of her own events", mine.Meta.Total)
	}
	for _, e := range mine.Items {
		if *e.ActorID != alice.UserID {
			t.Fatal("/me/audit leaked another user's events")
		}
	}
	for _, q := range []string{"result=maybe", "actor_id=nope", "from=yesterday", "to=12"} {
		testutil.Want(t, testutil.Do(t, router(auditor), "GET", "/audit?"+q, nil), http.StatusUnprocessableEntity)
	}
	testutil.Want(t, testutil.Do(t, router(auditor), "GET", "/audit?from=2026-01-01T00:00:00Z&to=2030-01-01T00:00:00Z", nil), http.StatusOK)
}
