package permissions

import (
	"context"
	"net/http"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/platform/cache"
	"boilerplate/internal/platform/lock"
	"boilerplate/internal/platform/pubsub"
	"boilerplate/internal/platform/redisx"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
	"boilerplate/internal/shared/testutil"
)

// fakeRepo mirrors the SQL semantics of PgRepository in memory.
type fakeRepo struct {
	mu        sync.Mutex
	perms     map[string]string
	roles     map[uuid.UUID]*Role
	userRoles map[uuid.UUID]map[uuid.UUID]bool
	effCalls  int
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{perms: map[string]string{}, roles: map[uuid.UUID]*Role{}, userRoles: map[uuid.UUID]map[uuid.UUID]bool{}}
}

func (r *fakeRepo) byName(name string) *Role {
	for _, ro := range r.roles {
		if ro.Name == name {
			return ro
		}
	}
	return nil
}

func add(list []string, p string) []string {
	for _, v := range list {
		if v == p {
			return list
		}
	}
	list = append(list, p)
	sort.Strings(list)
	return list
}

func (r *fakeRepo) Sync(_ context.Context, defs []Def) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, name := range []string{RoleAdmin, RoleUser} {
		if r.byName(name) == nil {
			id := uuid.New()
			r.roles[id] = &Role{ID: id, Name: name, IsSystem: true, Permissions: []string{}}
		}
	}
	keep := map[string]bool{}
	for _, d := range defs {
		keep[d.Name] = true
		_, had := r.perms[d.Name]
		r.perms[d.Name] = d.Description
		admin := r.byName(RoleAdmin)
		admin.Permissions = add(admin.Permissions, d.Name)
		if had {
			continue
		}
		for _, rn := range d.DefaultRoles {
			if ro := r.byName(rn); ro != nil {
				ro.Permissions = add(ro.Permissions, d.Name)
			}
		}
	}
	for name := range r.perms {
		if !keep[name] {
			delete(r.perms, name)
			for _, ro := range r.roles {
				var out []string
				for _, p := range ro.Permissions {
					if p != name {
						out = append(out, p)
					}
				}
				ro.Permissions = out
			}
		}
	}
	return nil
}

func (r *fakeRepo) ListPermissions(context.Context) ([]Permission, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Permission
	for n, d := range r.perms {
		out = append(out, Permission{Name: n, Description: d})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (r *fakeRepo) ListRoles(context.Context) ([]Role, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Role
	for _, ro := range r.roles {
		out = append(out, *ro)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (r *fakeRepo) GetRole(_ context.Context, id uuid.UUID) (Role, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ro, ok := r.roles[id]
	if !ok {
		return Role{}, apperr.NotFound("role")
	}
	cp := *ro
	cp.Permissions = append([]string{}, ro.Permissions...)
	return cp, nil
}

func (r *fakeRepo) CreateRole(_ context.Context, name, desc string) (Role, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byName(name) != nil {
		return Role{}, apperr.Conflict("role_exists", "exists")
	}
	ro := &Role{ID: uuid.New(), Name: name, Description: desc, Permissions: []string{}}
	r.roles[ro.ID] = ro
	return *ro, nil
}

func (r *fakeRepo) UpdateRole(_ context.Context, id uuid.UUID, name, desc string) (Role, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ro, ok := r.roles[id]
	if !ok {
		return Role{}, apperr.NotFound("role")
	}
	ro.Name, ro.Description = name, desc
	return *ro, nil
}

func (r *fakeRepo) DeleteRole(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.roles, id)
	for _, set := range r.userRoles {
		delete(set, id)
	}
	return nil
}

func (r *fakeRepo) SetRolePermissions(_ context.Context, id uuid.UUID, perms []string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roles[id].Permissions = append([]string{}, perms...)
	return nil
}

func (r *fakeRepo) UserRoles(_ context.Context, userID uuid.UUID) ([]Role, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Role
	for id := range r.userRoles[userID] {
		out = append(out, *r.roles[id])
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (r *fakeRepo) SetUserRoles(_ context.Context, userID uuid.UUID, ids []uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	set := map[uuid.UUID]bool{}
	for _, id := range ids {
		if _, ok := r.roles[id]; !ok {
			return apperr.NotFound("user or role")
		}
		set[id] = true
	}
	r.userRoles[userID] = set
	return nil
}

func (r *fakeRepo) AddUserRoleByName(_ context.Context, userID uuid.UUID, name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	ro := r.byName(name)
	if ro == nil {
		return apperr.NotFound("role")
	}
	if r.userRoles[userID] == nil {
		r.userRoles[userID] = map[uuid.UUID]bool{}
	}
	r.userRoles[userID][ro.ID] = true
	return nil
}

func (r *fakeRepo) UserIDsByRole(_ context.Context, roleID uuid.UUID) ([]uuid.UUID, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []uuid.UUID
	for uid, set := range r.userRoles {
		if set[roleID] {
			out = append(out, uid)
		}
	}
	return out, nil
}

func (r *fakeRepo) CountActiveUsersWithRole(ctx context.Context, roleID uuid.UUID) (int64, error) {
	ids, _ := r.UserIDsByRole(ctx, roleID)
	return int64(len(ids)), nil
}

func (r *fakeRepo) Effective(_ context.Context, userID uuid.UUID) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.effCalls++
	set := map[string]bool{}
	for id := range r.userRoles[userID] {
		for _, p := range r.roles[id].Permissions {
			set[p] = true
		}
	}
	out := []string{}
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}

var ctx = context.Background()

var testCatalog = []Def{
	{Name: "items:read", Description: "read", DefaultRoles: []string{RoleUser}},
	{Name: "items:write", Description: "write", DefaultRoles: []string{RoleUser}},
	{Name: "items:write:any", Description: "write any"},
	{Name: "users:manage", Description: "manage"},
	{Name: PermRolesManage, Description: "roles"},
}

type env struct {
	svc    *Service
	repo   *fakeRepo
	shared *cache.Memory
	audit  *audit.Memory
}

func newEnv(t *testing.T) env {
	t.Helper()
	rc, _ := redisx.New("")
	repo, shared, rec := newFakeRepo(), cache.NewMemory(), audit.NewMemory()
	svc := NewService(repo, shared, pubsub.NewHub(rc), lock.NewMemory(), rec)
	svc.Register(testCatalog...)
	if err := svc.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	return env{svc, repo, shared, rec}
}

func (e env) role(t *testing.T, name string) Role {
	t.Helper()
	roles, _ := e.svc.ListRoles(ctx)
	for _, r := range roles {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("role %s not found", name)
	return Role{}
}

func has(set map[string]struct{}, p string) bool { _, ok := set[p]; return ok }

func TestSyncBuildsDefaultMatrix(t *testing.T) {
	e := newEnv(t)
	admin, user := e.role(t, RoleAdmin), e.role(t, RoleUser)
	if len(admin.Permissions) != len(testCatalog) {
		t.Fatalf("admin must hold every permission: %v", admin.Permissions)
	}
	if len(user.Permissions) != 2 || user.Permissions[0] != "items:read" || user.Permissions[1] != "items:write" {
		t.Fatalf("user defaults: %v", user.Permissions)
	}
	if !admin.IsSystem || !user.IsSystem {
		t.Fatal("admin and user are system roles")
	}
}

func TestSyncKeepsOperatorChangesAndAddsNewPermissions(t *testing.T) {
	e := newEnv(t)
	user := e.role(t, RoleUser)
	if _, err := e.svc.SetRolePermissions(ctx, user.ID, []string{"items:read"}); err != nil {
		t.Fatal(err)
	}
	// A new release adds a permission and drops one.
	e.svc.catalog = append([]Def{}, testCatalog[:4]...)
	e.svc.catalog = append(e.svc.catalog, Def{Name: "ai:use", DefaultRoles: []string{RoleUser}}, Def{Name: PermRolesManage})
	e.svc.catalog = append(e.svc.catalog[:3], e.svc.catalog[4:]...) // drop users:manage
	if err := e.svc.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	user = e.role(t, RoleUser)
	if len(user.Permissions) != 2 || user.Permissions[0] != "ai:use" || user.Permissions[1] != "items:read" {
		t.Fatalf("revoked items:write must stay revoked and the new default must be granted: %v", user.Permissions)
	}
	for _, p := range e.role(t, RoleAdmin).Permissions {
		if p == "users:manage" {
			t.Fatal("stale permission must be removed")
		}
	}
}

func TestCatalogChangeDoesNotReadStaleSharedCache(t *testing.T) {
	// Release 1 caches a user's permissions in the shared cache (Redis).
	rc, _ := redisx.New("")
	repo, shared := newFakeRepo(), cache.NewMemory()
	v1 := NewService(repo, shared, pubsub.NewHub(rc), lock.NewMemory(), audit.NewMemory())
	v1.Register(testCatalog...)
	_ = v1.Sync(ctx)
	uid := uuid.New()
	_ = v1.AssignRole(ctx, uid, RoleUser)
	if set, _ := v1.Effective(ctx, uid); has(set, "rag:read") {
		t.Fatal("precondition")
	}
	// Release 2 starts against the same Redis with a new default permission.
	v2 := NewService(repo, shared, pubsub.NewHub(rc), lock.NewMemory(), audit.NewMemory())
	v2.Register(testCatalog...)
	v2.Register(Def{Name: "rag:read", DefaultRoles: []string{RoleUser}})
	_ = v2.Sync(ctx)
	if set, _ := v2.Effective(ctx, uid); !has(set, "rag:read") {
		t.Fatalf("the new release served permissions cached by the old one: %v", set)
	}
}

func TestSyncRejectsDuplicateDefinitions(t *testing.T) {
	e := newEnv(t)
	e.svc.Register(Def{Name: "items:read"})
	if err := e.svc.Sync(ctx); err == nil {
		t.Fatal("duplicate permission names must fail the sync")
	}
}

func TestEffectiveIsCachedAndInvalidated(t *testing.T) {
	e := newEnv(t)
	uid := uuid.New()
	_ = e.svc.AssignRole(ctx, uid, RoleUser)
	set, err := e.svc.Effective(ctx, uid)
	if err != nil || !has(set, "items:write") || has(set, "users:manage") {
		t.Fatalf("%v %v", set, err)
	}
	before := e.repo.effCalls
	for i := 0; i < 5; i++ {
		_, _ = e.svc.Effective(ctx, uid)
	}
	if e.repo.effCalls != before {
		t.Fatal("repeated reads must come from the cache")
	}
	// Changing the matrix invalidates members of that role immediately.
	if _, err := e.svc.SetRolePermissions(ctx, e.role(t, RoleUser).ID, []string{"items:read"}); err != nil {
		t.Fatal(err)
	}
	set, _ = e.svc.Effective(ctx, uid)
	if has(set, "items:write") {
		t.Fatal("stale permissions served after a matrix change")
	}
	// Changing a user's roles invalidates that user.
	if _, err := e.svc.SetUserRoles(ctx, uid, []uuid.UUID{}); err != nil {
		t.Fatal(err)
	}
	if set, _ = e.svc.Effective(ctx, uid); len(set) != 0 {
		t.Fatalf("user without roles has no permissions: %v", set)
	}
}

func TestEffectiveFallsBackToDatabaseWhenSharedCacheIsDown(t *testing.T) {
	rc, _ := redisx.New("") // Redis absent: shared cache always misses
	repo := newFakeRepo()
	svc := NewService(repo, cache.NewRedis(rc), pubsub.NewHub(rc), lock.NewMemory(), audit.NewMemory())
	svc.Register(testCatalog...)
	_ = svc.Sync(ctx)
	uid := uuid.New()
	_ = svc.AssignRole(ctx, uid, RoleUser)
	if set, err := svc.Effective(ctx, uid); err != nil || !has(set, "items:read") {
		t.Fatalf("%v %v", set, err)
	}
}

func TestInvalidationReachesOtherReplicas(t *testing.T) {
	rc, _ := redisx.New("")
	hub := pubsub.NewHub(rc) // stands in for Redis pub/sub between two replicas
	repo, shared := newFakeRepo(), cache.NewMemory()
	a := NewService(repo, shared, hub, lock.NewMemory(), audit.NewMemory())
	b := NewService(repo, shared, hub, lock.NewMemory(), audit.NewMemory())
	a.Register(testCatalog...)
	b.Register(testCatalog...)
	_ = a.Sync(ctx)
	_ = b.Sync(ctx) // every replica syncs the catalog at startup
	bctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go b.Run(bctx)
	time.Sleep(20 * time.Millisecond)

	uid := uuid.New()
	_ = a.AssignRole(ctx, uid, RoleUser)
	if set, _ := b.Effective(ctx, uid); !has(set, "items:write") { // b caches locally
		t.Fatal("precondition failed")
	}
	if _, err := a.SetUserRoles(ctx, uid, []uuid.UUID{}); err != nil { // change on replica a
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		if set, _ := b.Effective(ctx, uid); len(set) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("replica b kept serving stale permissions")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestRoleRules(t *testing.T) {
	e := newEnv(t)
	admin := e.role(t, RoleAdmin)
	if _, err := e.svc.SetRolePermissions(ctx, admin.ID, []string{}); !apperr.Is(err, "system_role") {
		t.Fatalf("admin matrix must be immutable: %v", err)
	}
	if err := e.svc.DeleteRole(ctx, admin.ID); !apperr.Is(err, "system_role") {
		t.Fatalf("system role deleted: %v", err)
	}
	if _, err := e.svc.UpdateRole(ctx, admin.ID, RoleRequest{Name: "root"}); !apperr.Is(err, "system_role") {
		t.Fatalf("system role renamed: %v", err)
	}
	role, err := e.svc.CreateRole(ctx, RoleRequest{Name: "editor", Description: "Edits"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateRole(ctx, RoleRequest{Name: "editor"}); !apperr.Is(err, "role_exists") {
		t.Fatalf("duplicate role: %v", err)
	}
	if _, err := e.svc.SetRolePermissions(ctx, role.ID, []string{"items:read", "nope:nope"}); !apperr.Is(err, "validation_failed") {
		t.Fatalf("unknown permission accepted: %v", err)
	}
	got, err := e.svc.SetRolePermissions(ctx, role.ID, []string{"items:write:any", "items:read", "items:read"})
	if err != nil || len(got.Permissions) != 2 {
		t.Fatalf("%v %v", got.Permissions, err)
	}
	if _, err := e.svc.SetRolePermissions(ctx, uuid.New(), []string{}); !apperr.Is(err, "not_found") {
		t.Fatalf("missing role: %v", err)
	}
	uid := uuid.New()
	if _, err := e.svc.SetUserRoles(ctx, uid, []uuid.UUID{role.ID}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DeleteRole(ctx, role.ID); err != nil {
		t.Fatal(err)
	}
	if set, _ := e.svc.Effective(ctx, uid); len(set) != 0 {
		t.Fatal("deleting a role must drop its members' cached permissions")
	}
	actions := e.audit.Actions()
	want := []string{"roles.create", "roles.set_permissions", "users.set_roles", "roles.delete"}
	if len(actions) != len(want) {
		t.Fatalf("audit = %v", actions)
	}
	for i := range want {
		if actions[i] != want[i] {
			t.Fatalf("audit = %v, want %v", actions, want)
		}
	}
}

func TestLastAdminCannotBeDemoted(t *testing.T) {
	e := newEnv(t)
	admin := e.role(t, RoleAdmin)
	a1, a2 := uuid.New(), uuid.New()
	_ = e.svc.AssignRole(ctx, a1, RoleAdmin)
	if _, err := e.svc.SetUserRoles(ctx, a1, []uuid.UUID{}); !apperr.Is(err, "last_admin") {
		t.Fatalf("last admin demoted: %v", err)
	}
	_ = e.svc.AssignRole(ctx, a2, RoleAdmin)
	if _, err := e.svc.SetUserRoles(ctx, a1, []uuid.UUID{}); err != nil {
		t.Fatalf("with two admins one may be demoted: %v", err)
	}
	if _, err := e.svc.SetUserRoles(ctx, a2, []uuid.UUID{admin.ID}); err != nil {
		t.Fatalf("keeping admin must be allowed: %v", err)
	}
}

func TestMine(t *testing.T) {
	e := newEnv(t)
	uid := uuid.New()
	_ = e.svc.AssignRole(ctx, uid, RoleUser)
	m, err := e.svc.Mine(ctx, uid)
	if err != nil || len(m.Roles) != 1 || m.Roles[0] != RoleUser || len(m.Permissions) != 2 {
		t.Fatalf("%+v %v", m, err)
	}
}

// ---- HTTP ----

func router(e env, p *reqctx.Principal) http.Handler {
	h := NewHandler(e.svc)
	return testutil.Router(p, func(r chi.Router) { h.Routes(r) })
}

func TestHTTPGuards(t *testing.T) {
	e := newEnv(t)
	plain := reqctx.NewPrincipal(uuid.New(), "u@example.com", "items:read")
	for _, c := range []struct{ method, path string }{
		{"GET", "/roles"}, {"POST", "/roles"}, {"GET", "/permissions"},
		{"PUT", "/roles/" + uuid.NewString() + "/permissions"}, {"PUT", "/users/" + uuid.NewString() + "/roles"},
		{"DELETE", "/roles/" + uuid.NewString()},
	} {
		rec := testutil.Do(t, router(e, nil), c.method, c.path, nil)
		testutil.Want(t, rec, http.StatusUnauthorized)
		rec = testutil.Do(t, router(e, plain), c.method, c.path, nil)
		testutil.Want(t, rec, http.StatusForbidden)
	}
	// /me/permissions needs only authentication.
	testutil.Want(t, testutil.Do(t, router(e, nil), "GET", "/me/permissions", nil), http.StatusUnauthorized)
	testutil.Want(t, testutil.Do(t, router(e, plain), "GET", "/me/permissions", nil), http.StatusOK)
}

func TestHTTPRoleLifecycle(t *testing.T) {
	e := newEnv(t)
	adminP := reqctx.NewPrincipal(uuid.New(), "admin@example.com", PermRolesManage)
	h := router(e, adminP)

	rec := testutil.Do(t, h, "GET", "/permissions", nil)
	testutil.Want(t, rec, http.StatusOK)
	if got := testutil.Decode[struct{ Items []Permission }](t, rec); len(got.Items) != len(testCatalog) {
		t.Fatalf("catalog: %+v", got)
	}
	rec = testutil.Do(t, h, "POST", "/roles", map[string]string{"name": "Bad Name"})
	testutil.Want(t, rec, http.StatusUnprocessableEntity)

	rec = testutil.Do(t, h, "POST", "/roles", map[string]string{"name": "editor", "description": "Edits things"})
	testutil.Want(t, rec, http.StatusCreated)
	role := testutil.Decode[Role](t, rec)

	rec = testutil.Do(t, h, "PUT", "/roles/"+role.ID.String()+"/permissions", map[string]any{"permissions": []string{"items:read"}})
	testutil.Want(t, rec, http.StatusOK)
	if got := testutil.Decode[Role](t, rec); len(got.Permissions) != 1 {
		t.Fatalf("%+v", got)
	}
	rec = testutil.Do(t, h, "PUT", "/roles/"+role.ID.String()+"/permissions", map[string]any{})
	testutil.Want(t, rec, http.StatusUnprocessableEntity)
	rec = testutil.Do(t, h, "PUT", "/roles/not-a-uuid/permissions", map[string]any{"permissions": []string{}})
	testutil.Want(t, rec, http.StatusBadRequest)

	rec = testutil.Do(t, h, "PATCH", "/roles/"+role.ID.String(), map[string]string{"name": "writer"})
	testutil.Want(t, rec, http.StatusOK)

	uid := uuid.New()
	rec = testutil.Do(t, h, "PUT", "/users/"+uid.String()+"/roles", map[string]any{"role_ids": []string{role.ID.String()}})
	testutil.Want(t, rec, http.StatusOK)
	rec = testutil.Do(t, h, "GET", "/users/"+uid.String()+"/roles", nil)
	if got := testutil.Decode[struct{ Items []Role }](t, rec); len(got.Items) != 1 || got.Items[0].Name != "writer" {
		t.Fatalf("%+v", got)
	}
	rec = testutil.Do(t, h, "PUT", "/users/"+uid.String()+"/roles", map[string]any{"role_ids": []string{uuid.NewString()}})
	testutil.Want(t, rec, http.StatusNotFound)

	rec = testutil.Do(t, h, "GET", "/roles", nil)
	if got := testutil.Decode[struct{ Items []Role }](t, rec); len(got.Items) != 3 {
		t.Fatalf("roles: %+v", got)
	}
	testutil.Want(t, testutil.Do(t, h, "DELETE", "/roles/"+role.ID.String(), nil), http.StatusNoContent)
	rec = testutil.Do(t, h, "DELETE", "/roles/"+e.role(t, RoleAdmin).ID.String(), nil)
	testutil.Want(t, rec, http.StatusConflict)
	if testutil.ErrorCode(t, rec) != "system_role" {
		t.Fatal(rec.Body.String())
	}
}
