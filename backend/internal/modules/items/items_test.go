package items

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
	"boilerplate/internal/shared/reqctx"
	"boilerplate/internal/shared/testutil"
)

type fakeRepo struct {
	mu    sync.Mutex
	items map[uuid.UUID]Item
	seq   int
}

func newFakeRepo() *fakeRepo { return &fakeRepo{items: map[uuid.UUID]Item{}} }

func (r *fakeRepo) Create(_ context.Context, owner uuid.UUID, title, desc, status string) (Item, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	it := Item{ID: uuid.New(), OwnerID: owner, Title: title, Description: desc, Status: status,
		CreatedAt: time.Unix(int64(r.seq), 0)}
	r.items[it.ID] = it
	return it, nil
}

func (r *fakeRepo) Get(_ context.Context, id uuid.UUID) (Item, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	it, ok := r.items[id]
	if !ok {
		return Item{}, apperr.NotFound("item")
	}
	return it, nil
}

func (r *fakeRepo) List(_ context.Context, f Filter, p pagination.Params) ([]Item, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Item
	for _, it := range r.items {
		if f.OwnerID != nil && it.OwnerID != *f.OwnerID {
			continue
		}
		if f.Status != "" && it.Status != f.Status {
			continue
		}
		if f.Query != "" && !strings.Contains(strings.ToLower(it.Title), strings.ToLower(f.Query)) {
			continue
		}
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	total := int64(len(out))
	lo := min(int(p.Offset()), len(out))
	hi := min(lo+int(p.Limit()), len(out))
	return out[lo:hi], total, nil
}

func (r *fakeRepo) Update(_ context.Context, it Item) (Item, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items[it.ID] = it
	return it, nil
}

func (r *fakeRepo) Delete(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.items, id)
	return nil
}

type env struct {
	svc   *Service
	audit *audit.Memory
	alice *reqctx.Principal
	bob   *reqctx.Principal
	admin *reqctx.Principal
}

func newEnv() env {
	rec := audit.NewMemory()
	return env{
		svc:   NewService(newFakeRepo(), rec),
		audit: rec,
		alice: reqctx.NewPrincipal(uuid.New(), "alice@example.com", PermRead, PermWrite),
		bob:   reqctx.NewPrincipal(uuid.New(), "bob@example.com", PermRead, PermWrite),
		admin: reqctx.NewPrincipal(uuid.New(), "admin@example.com", PermRead, PermWrite, PermReadAny, PermWriteAny),
	}
}

func (e env) router(p *reqctx.Principal) http.Handler {
	h := NewHandler(e.svc)
	return testutil.Router(p, func(r chi.Router) { h.Routes(r) })
}

var ctx = context.Background()

func TestServiceOwnership(t *testing.T) {
	e := newEnv()
	it, err := e.svc.Create(ctx, e.alice, CreateRequest{Title: "mine", Status: "todo"})
	if err != nil || it.OwnerID != e.alice.UserID {
		t.Fatalf("%+v %v", it, err)
	}
	// Bob holds items:read / items:write but only for his own items.
	if _, err := e.svc.Get(ctx, e.bob, it.ID); !apperr.Is(err, "not_found") {
		t.Fatalf("foreign read must look like 404: %v", err)
	}
	title := "hacked"
	if _, err := e.svc.Update(ctx, e.bob, it.ID, UpdateRequest{Title: &title}); !apperr.Is(err, "not_found") {
		t.Fatalf("foreign update: %v", err)
	}
	if err := e.svc.Delete(ctx, e.bob, it.ID); !apperr.Is(err, "not_found") {
		t.Fatalf("foreign delete: %v", err)
	}
	// :any lifts the ownership check.
	if _, err := e.svc.Get(ctx, e.admin, it.ID); err != nil {
		t.Fatalf("admin read: %v", err)
	}
	done := "done"
	got, err := e.svc.Update(ctx, e.admin, it.ID, UpdateRequest{Status: &done})
	if err != nil || got.Status != "done" || got.Title != "mine" {
		t.Fatalf("partial update: %+v %v", got, err)
	}
	// A read-only principal cannot write even its own item.
	ro := reqctx.NewPrincipal(e.alice.UserID, "alice@example.com", PermRead)
	if err := e.svc.Delete(ctx, ro, it.ID); !apperr.Is(err, "not_found") {
		t.Fatalf("read-only delete: %v", err)
	}
	if err := e.svc.Delete(ctx, e.alice, it.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Get(ctx, e.alice, it.ID); !apperr.Is(err, "not_found") {
		t.Fatalf("deleted item: %v", err)
	}
	want := []string{"items.create", "items.update", "items.delete"}
	if got := e.audit.Actions(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("audit = %v, want %v (failed attempts must not be recorded as writes)", got, want)
	}
	for _, ev := range e.audit.Events() {
		if ev.ResourceID != it.ID.String() || ev.ResourceType != "item" {
			t.Fatalf("audit event lacks the resource: %+v", ev)
		}
	}
}

func TestServiceListScopes(t *testing.T) {
	e := newEnv()
	for i := 0; i < 3; i++ {
		_, _ = e.svc.Create(ctx, e.alice, CreateRequest{Title: "a", Status: "todo"})
	}
	_, _ = e.svc.Create(ctx, e.bob, CreateRequest{Title: "b", Status: "done"})
	pg := pagination.Params{Page: 1, PerPage: 20}
	if _, total, _ := e.svc.List(ctx, e.alice, Filter{}, false, pg); total != 3 {
		t.Fatalf("alice sees %d", total)
	}
	if _, _, err := e.svc.List(ctx, e.alice, Filter{}, true, pg); !apperr.Is(err, "forbidden") {
		t.Fatalf("scope=all without :any: %v", err)
	}
	if _, total, _ := e.svc.List(ctx, e.admin, Filter{}, true, pg); total != 4 {
		t.Fatalf("admin scope=all sees %d", total)
	}
	if _, total, _ := e.svc.List(ctx, e.admin, Filter{}, false, pg); total != 0 {
		t.Fatalf("admin default scope is own items, got %d", total)
	}
	if _, total, _ := e.svc.List(ctx, e.admin, Filter{Status: "done"}, true, pg); total != 1 {
		t.Fatalf("status filter: %d", total)
	}
}

func TestServiceUpdateValidation(t *testing.T) {
	e := newEnv()
	it, _ := e.svc.Create(ctx, e.alice, CreateRequest{Title: "x", Status: "todo"})
	empty, bad := "  ", "archived"
	if _, err := e.svc.Update(ctx, e.alice, it.ID, UpdateRequest{Title: &empty}); !apperr.Is(err, "validation_failed") {
		t.Fatalf("blank title: %v", err)
	}
	if _, err := e.svc.Update(ctx, e.alice, it.ID, UpdateRequest{Status: &bad}); !apperr.Is(err, "validation_failed") {
		t.Fatalf("bad status: %v", err)
	}
}

func TestHTTPCrud(t *testing.T) {
	e := newEnv()
	h := e.router(e.alice)

	rec := testutil.Do(t, h, "POST", "/items/", map[string]string{"title": "  Buy milk  ", "description": "2%"})
	testutil.Want(t, rec, http.StatusCreated)
	it := testutil.Decode[Item](t, rec)
	if it.Title != "Buy milk" || it.Status != "todo" || it.OwnerID != e.alice.UserID {
		t.Fatalf("%+v", it)
	}
	rec = testutil.Do(t, h, "GET", "/items/"+it.ID.String(), nil)
	testutil.Want(t, rec, http.StatusOK)

	rec = testutil.Do(t, h, "PATCH", "/items/"+it.ID.String(), map[string]string{"status": "done"})
	testutil.Want(t, rec, http.StatusOK)
	if got := testutil.Decode[Item](t, rec); got.Status != "done" || got.Title != "Buy milk" {
		t.Fatalf("%+v", got)
	}
	rec = testutil.Do(t, h, "GET", "/items/?status=done&q=milk&page=1&per_page=5", nil)
	testutil.Want(t, rec, http.StatusOK)
	list := testutil.Decode[pagination.Response[Item]](t, rec)
	if list.Meta.Total != 1 || list.Meta.PerPage != 5 || len(list.Items) != 1 {
		t.Fatalf("%+v", list)
	}
	testutil.Want(t, testutil.Do(t, h, "DELETE", "/items/"+it.ID.String(), nil), http.StatusNoContent)
	testutil.Want(t, testutil.Do(t, h, "GET", "/items/"+it.ID.String(), nil), http.StatusNotFound)
}

func TestHTTPValidation(t *testing.T) {
	e := newEnv()
	h := e.router(e.alice)
	cases := []struct {
		method, path string
		body         any
		status       int
		code         string
	}{
		{"POST", "/items/", map[string]string{"title": ""}, 422, "validation_failed"},
		{"POST", "/items/", map[string]string{"title": strings.Repeat("x", 201)}, 422, "validation_failed"},
		{"POST", "/items/", map[string]string{"title": "ok", "status": "nope"}, 422, "validation_failed"},
		{"POST", "/items/", "{broken", 400, "bad_request"},
		{"POST", "/items/", "", 400, "bad_request"},
		{"GET", "/items/not-a-uuid", nil, 400, "bad_request"},
		{"GET", "/items/?status=weird", nil, 422, "validation_failed"},
		{"GET", "/items/" + uuid.NewString(), nil, 404, "not_found"},
		{"PATCH", "/items/" + uuid.NewString(), map[string]string{}, 422, "validation_failed"},
		{"GET", "/items/?scope=all", nil, 403, "forbidden"},
	}
	for _, c := range cases {
		rec := testutil.Do(t, h, c.method, c.path, c.body)
		if rec.Code != c.status || testutil.ErrorCode(t, rec) != c.code {
			t.Errorf("%s %s: got %d %s, want %d %s", c.method, c.path, rec.Code, rec.Body.String(), c.status, c.code)
		}
	}
}

func TestHTTPPaginationHardMax(t *testing.T) {
	e := newEnv()
	for i := 0; i < 120; i++ {
		_, _ = e.svc.Create(ctx, e.alice, CreateRequest{Title: "x", Status: "todo"})
	}
	rec := testutil.Do(t, e.router(e.alice), "GET", "/items/?per_page=100000", nil)
	list := testutil.Decode[pagination.Response[Item]](t, rec)
	if len(list.Items) != pagination.MaxPerPage || list.Meta.PerPage != pagination.MaxPerPage || list.Meta.Total != 120 {
		t.Fatalf("per_page must be capped at %d: got %d items, meta %+v", pagination.MaxPerPage, len(list.Items), list.Meta)
	}
}

func TestHTTPAuthGuards(t *testing.T) {
	e := newEnv()
	it, _ := e.svc.Create(ctx, e.alice, CreateRequest{Title: "secret", Status: "todo"})
	path := "/items/" + it.ID.String()
	routes := []struct{ method, path string }{
		{"GET", "/items/"}, {"POST", "/items/"}, {"GET", path}, {"PATCH", path}, {"DELETE", path},
	}
	noPerms := reqctx.NewPrincipal(uuid.New(), "nobody@example.com")
	readOnly := reqctx.NewPrincipal(uuid.New(), "ro@example.com", PermRead)
	for _, r := range routes {
		testutil.Want(t, testutil.Do(t, e.router(nil), r.method, r.path, map[string]string{"title": "x"}), http.StatusUnauthorized)
		rec := testutil.Do(t, e.router(noPerms), r.method, r.path, map[string]string{"title": "x"})
		testutil.Want(t, rec, http.StatusForbidden)
		if !strings.Contains(rec.Body.String(), "missing permission") {
			t.Fatalf("403 must name the permission: %s", rec.Body.String())
		}
	}
	testutil.Want(t, testutil.Do(t, e.router(readOnly), "POST", "/items/", map[string]string{"title": "x"}), http.StatusForbidden)
	// Someone else's resource: 404, and it is untouched.
	for _, m := range []string{"GET", "PATCH", "DELETE"} {
		testutil.Want(t, testutil.Do(t, e.router(e.bob), m, path, map[string]string{"title": "pwned"}), http.StatusNotFound)
	}
	if got, _ := e.svc.Get(ctx, e.alice, it.ID); got.Title != "secret" {
		t.Fatalf("foreign write went through: %+v", got)
	}
	testutil.Want(t, testutil.Do(t, e.router(e.admin), "GET", path, nil), http.StatusOK)
}
