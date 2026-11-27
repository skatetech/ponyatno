package users

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
	"boilerplate/internal/shared/reqctx"
	"boilerplate/internal/shared/testutil"
)

type fakeRepo struct {
	mu        sync.Mutex
	users     map[uuid.UUID]User
	hashes    map[uuid.UUID]string
	revoked   map[uuid.UUID]int
	lastAdmin uuid.UUID
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{users: map[uuid.UUID]User{}, hashes: map[uuid.UUID]string{}, revoked: map[uuid.UUID]int{}}
}

func (r *fakeRepo) add(email string, hash string) User {
	u := User{ID: uuid.New(), Email: email, IsActive: true, Roles: []string{"user"}}
	r.users[u.ID], r.hashes[u.ID] = u, hash
	return u
}

func (r *fakeRepo) Get(_ context.Context, id uuid.UUID) (User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.users[id]
	if !ok {
		return User{}, apperr.NotFound("user")
	}
	return u, nil
}

func (r *fakeRepo) PasswordHash(_ context.Context, id uuid.UUID) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hashes[id], nil
}

func (r *fakeRepo) List(_ context.Context, q string, _ pagination.Params) ([]User, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []User
	for _, u := range r.users {
		if q == "" || strings.Contains(u.Email, q) {
			out = append(out, u)
		}
	}
	return out, int64(len(out)), nil
}

func (r *fakeRepo) UpdateName(_ context.Context, id uuid.UUID, name string) (User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u := r.users[id]
	u.Name = name
	r.users[id] = u
	return u, nil
}

func (r *fakeRepo) UpdatePassword(_ context.Context, id uuid.UUID, hash string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hashes[id] = hash
	return nil
}

func (r *fakeRepo) AdminUpdate(_ context.Context, id uuid.UUID, name *string, active *bool) (User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.users[id]
	if !ok {
		return User{}, apperr.NotFound("user")
	}
	if name != nil {
		u.Name = *name
	}
	if active != nil {
		u.IsActive = *active
	}
	r.users[id] = u
	return u, nil
}

func (r *fakeRepo) Delete(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.users, id)
	return nil
}

func (r *fakeRepo) RevokeSessions(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.revoked[id]++
	return nil
}

func (r *fakeRepo) IsLastActiveAdmin(_ context.Context, id uuid.UUID) (bool, error) {
	return id == r.lastAdmin, nil
}

// plainHasher stands in for Argon2id: the contract, not the algorithm, is under test here.
type plainHasher struct{}

func (plainHasher) Hash(p string) (string, error)          { return "h:" + p, nil }
func (plainHasher) Verify(p, encoded string) (bool, error) { return "h:"+p == encoded, nil }

type invalidator struct{ ids []uuid.UUID }

func (i *invalidator) Invalidate(_ context.Context, ids ...uuid.UUID) { i.ids = append(i.ids, ids...) }

type env struct {
	svc   *Service
	repo  *fakeRepo
	inv   *invalidator
	audit *audit.Memory
}

func newEnv() env {
	repo, inv, rec := newFakeRepo(), &invalidator{}, audit.NewMemory()
	return env{NewService(repo, plainHasher{}, inv, rec), repo, inv, rec}
}

var ctx = context.Background()

func principal(u User, perms ...string) *reqctx.Principal {
	return reqctx.NewPrincipal(u.ID, u.Email, perms...)
}

func TestChangePassword(t *testing.T) {
	e := newEnv()
	u := e.repo.add("a@example.com", "h:old-password")
	p := principal(u)
	err := e.svc.ChangePassword(ctx, p, ChangePasswordRequest{CurrentPassword: "wrong", NewPassword: "new-password"})
	if !apperr.Is(err, "validation_failed") || e.repo.hashes[u.ID] != "h:old-password" {
		t.Fatalf("wrong current password accepted: %v", err)
	}
	if err := e.svc.ChangePassword(ctx, p, ChangePasswordRequest{CurrentPassword: "old-password", NewPassword: "new-password"}); err != nil {
		t.Fatal(err)
	}
	if e.repo.hashes[u.ID] != "h:new-password" || e.repo.revoked[u.ID] != 1 {
		t.Fatal("password must change and every session must be revoked")
	}
	events := e.audit.Events()
	if len(events) != 2 || events[0].Result != audit.Failure || events[1].Result != audit.Success {
		t.Fatalf("audit: %+v", events)
	}
}

func TestAdminUpdateAndDeleteRules(t *testing.T) {
	e := newEnv()
	admin := e.repo.add("admin@example.com", "")
	target := e.repo.add("t@example.com", "")
	p := principal(admin, PermManage)
	off := false

	if _, err := e.svc.AdminUpdate(ctx, p, admin.ID, AdminUpdateRequest{IsActive: &off}); !apperr.Is(err, "self_action") {
		t.Fatalf("self-deactivation: %v", err)
	}
	if err := e.svc.Delete(ctx, p, admin.ID); !apperr.Is(err, "self_action") {
		t.Fatalf("self-deletion: %v", err)
	}
	e.repo.lastAdmin = target.ID
	if _, err := e.svc.AdminUpdate(ctx, p, target.ID, AdminUpdateRequest{IsActive: &off}); !apperr.Is(err, "last_admin") {
		t.Fatalf("last admin deactivated: %v", err)
	}
	if err := e.svc.Delete(ctx, p, target.ID); !apperr.Is(err, "last_admin") {
		t.Fatalf("last admin deleted: %v", err)
	}
	e.repo.lastAdmin = uuid.Nil

	got, err := e.svc.AdminUpdate(ctx, p, target.ID, AdminUpdateRequest{IsActive: &off})
	if err != nil || got.IsActive || e.repo.revoked[target.ID] != 1 {
		t.Fatalf("deactivation must revoke sessions: %+v %v", got, err)
	}
	name := "Renamed"
	if got, _ := e.svc.AdminUpdate(ctx, p, target.ID, AdminUpdateRequest{Name: &name}); got.Name != "Renamed" || e.repo.revoked[target.ID] != 1 {
		t.Fatal("renaming must not revoke sessions")
	}
	if _, err := e.svc.AdminUpdate(ctx, p, uuid.New(), AdminUpdateRequest{Name: &name}); !apperr.Is(err, "not_found") {
		t.Fatalf("missing user: %v", err)
	}
	if err := e.svc.Delete(ctx, p, target.ID); err != nil {
		t.Fatal(err)
	}
	if len(e.inv.ids) != 1 || e.inv.ids[0] != target.ID {
		t.Fatal("deleting a user must drop their cached permissions")
	}
	if err := e.svc.Delete(ctx, p, target.ID); !apperr.Is(err, "not_found") {
		t.Fatalf("double delete: %v", err)
	}
}

func TestHTTP(t *testing.T) {
	e := newEnv()
	admin := e.repo.add("admin@example.com", "h:admin-password")
	other := e.repo.add("other@example.com", "")
	router := func(p *reqctx.Principal) http.Handler {
		h := NewHandler(e.svc)
		return testutil.Router(p, func(r chi.Router) { h.Routes(r) })
	}
	adminH := router(principal(admin, PermRead, PermManage))
	readerH := router(principal(other, PermRead))
	plainH := router(principal(other))
	id := other.ID.String()

	for _, c := range []struct{ method, path string }{
		{"GET", "/users"}, {"GET", "/users/" + id}, {"PATCH", "/users/" + id}, {"DELETE", "/users/" + id},
		{"PATCH", "/me"}, {"POST", "/me/password"},
	} {
		testutil.Want(t, testutil.Do(t, router(nil), c.method, c.path, map[string]string{}), http.StatusUnauthorized)
	}
	testutil.Want(t, testutil.Do(t, plainH, "GET", "/users", nil), http.StatusForbidden)
	testutil.Want(t, testutil.Do(t, readerH, "PATCH", "/users/"+id, map[string]string{"name": "x"}), http.StatusForbidden)
	testutil.Want(t, testutil.Do(t, readerH, "DELETE", "/users/"+admin.ID.String(), nil), http.StatusForbidden)

	rec := testutil.Do(t, readerH, "GET", "/users?q=admin", nil)
	testutil.Want(t, rec, http.StatusOK)
	if got := testutil.Decode[pagination.Response[User]](t, rec); got.Meta.Total != 1 || got.Items[0].Email != "admin@example.com" {
		t.Fatalf("%+v", got)
	}
	if strings.Contains(rec.Body.String(), "password") {
		t.Fatalf("password hash leaked: %s", rec.Body.String())
	}
	testutil.Want(t, testutil.Do(t, readerH, "GET", "/users/"+id, nil), http.StatusOK)
	testutil.Want(t, testutil.Do(t, readerH, "GET", "/users/"+uuid.NewString(), nil), http.StatusNotFound)
	testutil.Want(t, testutil.Do(t, readerH, "GET", "/users/zzz", nil), http.StatusBadRequest)

	// Profile endpoints need no permission.
	rec = testutil.Do(t, plainH, "PATCH", "/me", map[string]string{"name": "  New Name "})
	testutil.Want(t, rec, http.StatusOK)
	if got := testutil.Decode[User](t, rec); got.Name != "New Name" {
		t.Fatalf("%+v", got)
	}
	testutil.Want(t, testutil.Do(t, plainH, "PATCH", "/me", map[string]string{"name": strings.Repeat("x", 101)}), http.StatusUnprocessableEntity)
	testutil.Want(t, testutil.Do(t, adminH, "POST", "/me/password", map[string]string{"current_password": "admin-password", "new_password": "short"}), http.StatusUnprocessableEntity)
	testutil.Want(t, testutil.Do(t, adminH, "POST", "/me/password", map[string]string{"current_password": "nope", "new_password": "long-enough-1"}), http.StatusUnprocessableEntity)
	testutil.Want(t, testutil.Do(t, adminH, "POST", "/me/password", map[string]string{"current_password": "admin-password", "new_password": "long-enough-1"}), http.StatusNoContent)

	testutil.Want(t, testutil.Do(t, adminH, "PATCH", "/users/"+id, map[string]any{}), http.StatusUnprocessableEntity)
	testutil.Want(t, testutil.Do(t, adminH, "PATCH", "/users/"+id, map[string]any{"is_active": false}), http.StatusOK)
	rec = testutil.Do(t, adminH, "DELETE", "/users/"+admin.ID.String(), nil)
	testutil.Want(t, rec, http.StatusConflict)
	testutil.Want(t, testutil.Do(t, adminH, "DELETE", "/users/"+id, nil), http.StatusNoContent)
}
