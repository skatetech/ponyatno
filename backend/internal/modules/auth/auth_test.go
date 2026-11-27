package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/modules/permissions"
	"boilerplate/internal/platform/cache"
	"boilerplate/internal/platform/ratelimit"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
	"boilerplate/internal/shared/testutil"
)

// ---- fakes ----

type fakeRepo struct {
	mu     sync.Mutex
	users  map[uuid.UUID]User
	tokens map[string]*RefreshToken // by hash
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{users: map[uuid.UUID]User{}, tokens: map[string]*RefreshToken{}}
}

func (r *fakeRepo) CreateUser(_ context.Context, email, hash, name string) (User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, u := range r.users {
		if u.Email == email {
			return User{}, apperr.Conflict("email_taken", "taken")
		}
	}
	u := User{ID: uuid.New(), Email: email, Name: name, IsActive: true, PasswordHash: hash, CreatedAt: time.Now()}
	r.users[u.ID] = u
	return u, nil
}

func (r *fakeRepo) GetUserByEmail(_ context.Context, email string) (User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, u := range r.users {
		if u.Email == email {
			return u, nil
		}
	}
	return User{}, apperr.NotFound("user")
}

func (r *fakeRepo) GetUserByID(_ context.Context, id uuid.UUID) (User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.users[id]
	if !ok {
		return User{}, apperr.NotFound("user")
	}
	return u, nil
}

func (r *fakeRepo) CreateRefreshToken(_ context.Context, userID, familyID uuid.UUID, hash string, expires time.Time, _, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tokens[hash] = &RefreshToken{ID: uuid.New(), UserID: userID, FamilyID: familyID, ExpiresAt: expires}
	return nil
}

func (r *fakeRepo) GetRefreshTokenByHash(_ context.Context, hash string) (RefreshToken, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.tokens[hash]
	if !ok {
		return RefreshToken{}, apperr.NotFound("refresh token")
	}
	return *t, nil
}

func (r *fakeRepo) MarkRefreshTokenUsed(_ context.Context, id uuid.UUID) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, t := range r.tokens {
		if t.ID == id && t.UsedAt == nil && t.RevokedAt == nil {
			now := time.Now()
			t.UsedAt = &now
			return true, nil
		}
	}
	return false, nil
}

func (r *fakeRepo) revoke(match func(*RefreshToken) bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	for _, t := range r.tokens {
		if match(t) && t.RevokedAt == nil {
			t.RevokedAt = &now
		}
	}
}

func (r *fakeRepo) RevokeFamily(_ context.Context, id uuid.UUID) error {
	r.revoke(func(t *RefreshToken) bool { return t.FamilyID == id })
	return nil
}

func (r *fakeRepo) RevokeUser(_ context.Context, id uuid.UUID) error {
	r.revoke(func(t *RefreshToken) bool { return t.UserID == id })
	return nil
}

func (r *fakeRepo) DeleteExpired(context.Context) (int64, error) { return 0, nil }

func (r *fakeRepo) setActive(id uuid.UUID, active bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u := r.users[id]
	u.IsActive = active
	r.users[id] = u
}

// backdate makes a used token look like it was used long ago.
func (r *fakeRepo) backdate(plain string, d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t := r.tokens[HashRefreshToken(plain)]; t != nil && t.UsedAt != nil {
		old := t.UsedAt.Add(-d)
		t.UsedAt = &old
	}
}

type fakeAccess struct {
	mu    sync.Mutex
	roles map[uuid.UUID][]string
}

func (a *fakeAccess) AssignRole(_ context.Context, id uuid.UUID, role string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.roles[id] = append(a.roles[id], role)
	return nil
}

func (a *fakeAccess) Mine(_ context.Context, id uuid.UUID) (permissions.MyPermissionsResponse, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return permissions.MyPermissionsResponse{Roles: a.roles[id], Permissions: []string{"items:read"}}, nil
}

// fastHasher keeps tests quick while exercising the real Argon2id code path.
func fastHasher() *Hasher { return &Hasher{Memory: 64, Time: 1, Threads: 1, KeyLen: 32, SaltLen: 16} }

type env struct {
	svc   *Service
	repo  *fakeRepo
	audit *audit.Memory
	now   *time.Time
}

func newEnv(t *testing.T, opt Options) env {
	t.Helper()
	if opt.RefreshTTL == 0 {
		opt.RefreshTTL = time.Hour
	}
	repo := newFakeRepo()
	rec := audit.NewMemory()
	now := time.Now()
	svc := NewService(repo, fastHasher(), NewTokens(strings.Repeat("s", 32), 15*time.Minute),
		&fakeAccess{roles: map[uuid.UUID][]string{}}, rec, ratelimit.NewMemory(), cache.NewMemory(), opt)
	svc.now = func() time.Time { return now }
	return env{svc: svc, repo: repo, audit: rec, now: &now}
}

var ctx = context.Background()

// ---- hashing & tokens ----

func TestHasher(t *testing.T) {
	h := fastHasher()
	a, err := h.Hash("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := h.Hash("correct horse")
	if a == b {
		t.Fatal("salt must make hashes differ")
	}
	if !strings.HasPrefix(a, "$argon2id$v=19$m=64,t=1,p=1$") {
		t.Fatalf("not a PHC string: %s", a)
	}
	if ok, err := h.Verify("correct horse", a); err != nil || !ok {
		t.Fatalf("verify failed: %v %v", ok, err)
	}
	if ok, _ := h.Verify("wrong", a); ok {
		t.Fatal("wrong password accepted")
	}
	// Parameters come from the stored hash, so old hashes keep working after tuning.
	if ok, _ := NewHasher().Verify("correct horse", a); !ok {
		t.Fatal("hash must be verifiable with different default parameters")
	}
	for _, bad := range []string{"", "plain", "$argon2i$v=19$m=64,t=1,p=1$a$b", "$argon2id$v=19$m=64,t=1,p=1$!!$!!"} {
		if _, err := h.Verify("x", bad); err == nil {
			t.Errorf("malformed hash %q accepted", bad)
		}
	}
}

func TestAccessToken(t *testing.T) {
	tok := NewTokens(strings.Repeat("a", 32), time.Minute)
	id := uuid.New()
	s, err := tok.IssueAccess(id, "u@example.com")
	if err != nil {
		t.Fatal(err)
	}
	gotID, email, err := tok.VerifyAccess(s)
	if err != nil || gotID != id || email != "u@example.com" {
		t.Fatalf("verify: %v %v %v", gotID, email, err)
	}
	if _, _, err := NewTokens(strings.Repeat("b", 32), time.Minute).VerifyAccess(s); err == nil {
		t.Fatal("token signed with another secret accepted")
	}
	tok.now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	if _, _, err := tok.VerifyAccess(s); err == nil {
		t.Fatal("expired token accepted")
	}
	// alg=none must be rejected.
	if _, _, err := tok.VerifyAccess("eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0.eyJzdWIiOiJ4In0."); err == nil {
		t.Fatal("unsigned token accepted")
	}
}

func TestRefreshTokenIsOpaqueAndHashed(t *testing.T) {
	p1, h1, _ := NewRefreshToken()
	p2, _, _ := NewRefreshToken()
	if p1 == p2 || len(p1) < 40 || h1 == p1 || HashRefreshToken(p1) != h1 {
		t.Fatal("refresh tokens must be random and stored only as a hash")
	}
}

// ---- service ----

func TestRegisterLoginMe(t *testing.T) {
	e := newEnv(t, Options{RegistrationEnabled: true})
	s, err := e.svc.Register(ctx, RegisterRequest{Email: "a@example.com", Password: "password1", Name: "A"})
	if err != nil {
		t.Fatal(err)
	}
	if s.Refresh == "" || s.Response.AccessToken == "" || s.Response.ExpiresIn != 900 || s.Response.TokenType != "Bearer" {
		t.Fatalf("bad session: %+v", s.Response)
	}
	if len(s.Response.User.Roles) != 1 || s.Response.User.Roles[0] != "user" {
		t.Fatalf("new users must get the user role: %v", s.Response.User.Roles)
	}
	if _, err := e.svc.Register(ctx, RegisterRequest{Email: "a@example.com", Password: "password1"}); !apperr.Is(err, "email_taken") {
		t.Fatalf("duplicate email: %v", err)
	}
	if _, err := e.svc.Login(ctx, LoginRequest{Email: "a@example.com", Password: "nope"}); !apperr.Is(err, "invalid_credentials") {
		t.Fatalf("wrong password: %v", err)
	}
	if _, err := e.svc.Login(ctx, LoginRequest{Email: "ghost@example.com", Password: "password1"}); !apperr.Is(err, "invalid_credentials") {
		t.Fatalf("unknown email must look the same as a wrong password: %v", err)
	}
	s2, err := e.svc.Login(ctx, LoginRequest{Email: "a@example.com", Password: "password1"})
	if err != nil {
		t.Fatal(err)
	}
	me, err := e.svc.Me(ctx, s2.Response.User.ID)
	if err != nil || me.Email != "a@example.com" || len(me.Permissions) == 0 {
		t.Fatalf("me: %+v %v", me, err)
	}
	if _, err := e.svc.Me(ctx, uuid.New()); apperr.From(err).Status != http.StatusUnauthorized {
		t.Fatalf("deleted user: %v", err)
	}
	// Audit trail: every auth event, never the password.
	actions := strings.Join(e.audit.Actions(), ",")
	if !strings.Contains(actions, "auth.register") || strings.Count(actions, "auth.login") != 3 {
		t.Fatalf("audit actions: %s", actions)
	}
	for _, ev := range e.audit.Events() {
		for k, v := range ev.Metadata {
			if strings.Contains(strings.ToLower(k), "password") && v != "[redacted]" {
				t.Fatalf("password leaked into audit metadata: %v", ev.Metadata)
			}
		}
	}
}

func TestRegistrationCanBeDisabled(t *testing.T) {
	e := newEnv(t, Options{RegistrationEnabled: false})
	if _, err := e.svc.Register(ctx, RegisterRequest{Email: "a@example.com", Password: "password1"}); !apperr.Is(err, "registration_disabled") {
		t.Fatalf("got %v", err)
	}
}

func TestRefreshRotation(t *testing.T) {
	e := newEnv(t, Options{RegistrationEnabled: true})
	s1, _ := e.svc.Register(ctx, RegisterRequest{Email: "a@example.com", Password: "password1"})
	s2, err := e.svc.Refresh(ctx, s1.Refresh)
	if err != nil {
		t.Fatal(err)
	}
	if s2.Refresh == s1.Refresh || s2.Refresh == "" {
		t.Fatal("refresh must rotate the token")
	}
	s3, err := e.svc.Refresh(ctx, s2.Refresh)
	if err != nil || s3.Refresh == s2.Refresh {
		t.Fatalf("second rotation failed: %v", err)
	}
	for _, bad := range []string{"", "garbage"} {
		if _, err := e.svc.Refresh(ctx, bad); !apperr.Is(err, "invalid_refresh") {
			t.Fatalf("refresh(%q) = %v", bad, err)
		}
	}
}

func TestRefreshReuseRevokesWholeSession(t *testing.T) {
	e := newEnv(t, Options{RegistrationEnabled: true})
	s1, _ := e.svc.Register(ctx, RegisterRequest{Email: "a@example.com", Password: "password1"})
	s2, _ := e.svc.Refresh(ctx, s1.Refresh)

	// Immediately replaying the old token is treated as a race between tabs: no revocation.
	if _, err := e.svc.Refresh(ctx, s1.Refresh); !apperr.Is(err, "refresh_conflict") {
		t.Fatalf("within grace: %v", err)
	}
	if _, err := e.svc.Refresh(ctx, s2.Refresh); err != nil {
		t.Fatalf("the live token must still work after a benign race: %v", err)
	}

	// A stolen token replayed later revokes the family, including the newest token.
	e2 := newEnv(t, Options{RegistrationEnabled: true})
	a1, _ := e2.svc.Register(ctx, RegisterRequest{Email: "b@example.com", Password: "password1"})
	a2, _ := e2.svc.Refresh(ctx, a1.Refresh)
	e2.repo.backdate(a1.Refresh, time.Minute)
	if _, err := e2.svc.Refresh(ctx, a1.Refresh); !apperr.Is(err, "refresh_reused") {
		t.Fatalf("reuse must be detected: %v", err)
	}
	if _, err := e2.svc.Refresh(ctx, a2.Refresh); !apperr.Is(err, "invalid_refresh") {
		t.Fatalf("the whole family must be revoked: %v", err)
	}
	if !strings.Contains(strings.Join(e2.audit.Actions(), ","), "auth.refresh_reuse") {
		t.Fatal("reuse must be audited")
	}
	// Another session of the same user is not affected.
	other, _ := e2.svc.Login(ctx, LoginRequest{Email: "b@example.com", Password: "password1"})
	if _, err := e2.svc.Refresh(ctx, other.Refresh); err != nil {
		t.Fatalf("independent session must survive: %v", err)
	}
}

func TestRefreshExpiryAndDisabledUser(t *testing.T) {
	e := newEnv(t, Options{RegistrationEnabled: true, RefreshTTL: time.Hour})
	s, _ := e.svc.Register(ctx, RegisterRequest{Email: "a@example.com", Password: "password1"})
	*e.now = e.now.Add(2 * time.Hour)
	if _, err := e.svc.Refresh(ctx, s.Refresh); !apperr.Is(err, "invalid_refresh") {
		t.Fatalf("expired refresh: %v", err)
	}
	*e.now = e.now.Add(-2 * time.Hour)
	e.repo.setActive(s.Response.User.ID, false)
	if _, err := e.svc.Refresh(ctx, s.Refresh); !apperr.Is(err, "invalid_refresh") {
		t.Fatalf("disabled user refresh: %v", err)
	}
	if _, err := e.svc.Login(ctx, LoginRequest{Email: "a@example.com", Password: "password1"}); !apperr.Is(err, "account_disabled") {
		t.Fatalf("disabled user login: %v", err)
	}
}

func TestLogoutAndLogoutAll(t *testing.T) {
	e := newEnv(t, Options{RegistrationEnabled: true})
	s1, _ := e.svc.Register(ctx, RegisterRequest{Email: "a@example.com", Password: "password1"})
	s2, _ := e.svc.Login(ctx, LoginRequest{Email: "a@example.com", Password: "password1"})
	if err := e.svc.Logout(ctx, s1.Refresh); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Refresh(ctx, s1.Refresh); !apperr.Is(err, "invalid_refresh") {
		t.Fatalf("logged out session: %v", err)
	}
	if _, err := e.svc.Refresh(ctx, s2.Refresh); err != nil {
		t.Fatalf("other session must survive logout: %v", err)
	}
	if err := e.svc.Logout(ctx, "unknown"); err != nil {
		t.Fatalf("logout with an unknown token must be a no-op: %v", err)
	}
	s3, _ := e.svc.Login(ctx, LoginRequest{Email: "a@example.com", Password: "password1"})
	if err := e.svc.LogoutAll(ctx, s3.Response.User.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Refresh(ctx, s3.Refresh); !apperr.Is(err, "invalid_refresh") {
		t.Fatalf("logout-all must revoke every session: %v", err)
	}
}

func TestProgressiveDelay(t *testing.T) {
	if FailDelay(1) != 0 || FailDelay(2) != 0 || FailDelay(3) != time.Second || FailDelay(5) != 4*time.Second || FailDelay(100) != 15*time.Minute {
		t.Fatalf("unexpected delays: %v %v %v", FailDelay(3), FailDelay(5), FailDelay(100))
	}
	e := newEnv(t, Options{RegistrationEnabled: true})
	_, _ = e.svc.Register(ctx, RegisterRequest{Email: "a@example.com", Password: "password1"})
	bad := LoginRequest{Email: "a@example.com", Password: "nope"}
	for i := 0; i < 3; i++ {
		if _, err := e.svc.Login(ctx, bad); !apperr.Is(err, "invalid_credentials") {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	// Now even the right password has to wait.
	_, err := e.svc.Login(ctx, LoginRequest{Email: "a@example.com", Password: "password1"})
	ae := apperr.From(err)
	if ae.Code != "too_many_attempts" || ae.Status != 429 || ae.RetryAfter < 1 {
		t.Fatalf("expected a penalty window: %+v", ae)
	}
	*e.now = e.now.Add(2 * time.Second)
	if _, err := e.svc.Login(ctx, LoginRequest{Email: "a@example.com", Password: "password1"}); err != nil {
		t.Fatalf("after the delay the login must work: %v", err)
	}
	// Success resets the counter.
	if _, err := e.svc.Login(ctx, bad); !apperr.Is(err, "invalid_credentials") {
		t.Fatalf("counter must reset: %v", err)
	}
}

func TestEmailRateLimit(t *testing.T) {
	e := newEnv(t, Options{RegistrationEnabled: true, EmailLimitPerMin: 2})
	req := LoginRequest{Email: "x@example.com", Password: "whatever1"}
	_, _ = e.svc.Login(ctx, req)
	_, _ = e.svc.Login(ctx, req)
	if _, err := e.svc.Login(ctx, req); !apperr.Is(err, "rate_limited") {
		t.Fatalf("expected per-email rate limit, got %v", err)
	}
}

func TestEnsureUser(t *testing.T) {
	e := newEnv(t, Options{})
	created, err := e.svc.EnsureUser(ctx, "admin@local.dev", "admin12345", "Admin", "admin")
	if err != nil || !created {
		t.Fatalf("%v %v", created, err)
	}
	created, err = e.svc.EnsureUser(ctx, "admin@local.dev", "other", "Admin", "admin")
	if err != nil || created {
		t.Fatalf("second call must be a no-op: %v %v", created, err)
	}
	if _, err := e.svc.Login(ctx, LoginRequest{Email: "admin@local.dev", Password: "admin12345"}); err != nil {
		t.Fatal(err)
	}
}

// ---- validation ----

func TestValidation(t *testing.T) {
	r := RegisterRequest{Email: "  A@Example.COM ", Password: "password1", Name: " Bob "}
	if errs := r.Validate(); len(errs) != 0 || r.Email != "a@example.com" || r.Name != "Bob" {
		t.Fatalf("normalisation failed: %v %+v", errs, r)
	}
	for _, email := range []string{"", "nope", "a@b", "Bob <a@example.com>", "a b@example.com"} {
		r := RegisterRequest{Email: email, Password: "password1"}
		if errs := r.Validate(); errs["email"] == "" {
			t.Errorf("email %q accepted", email)
		}
	}
	short := RegisterRequest{Email: "a@example.com", Password: "short"}
	if errs := short.Validate(); errs["password"] == "" {
		t.Error("short password accepted")
	}
	long := RegisterRequest{Email: "a@example.com", Password: strings.Repeat("x", 200)}
	if errs := long.Validate(); errs["password"] == "" {
		t.Error("oversized password accepted (Argon2 DoS)")
	}
	l := LoginRequest{}
	if errs := l.Validate(); errs["email"] == "" || errs["password"] == "" {
		t.Error("empty login accepted")
	}
}

// ---- HTTP ----

func newHTTP(t *testing.T, p *reqctx.Principal, cookie CookieOptions) (http.Handler, env) {
	e := newEnv(t, Options{RegistrationEnabled: true})
	h := NewHandler(e.svc, cookie)
	return testutil.Router(p, func(r chi.Router) {
		h.PublicRoutes(r, func(next http.Handler) http.Handler { return next })
		h.Routes(r)
	}), e
}

func refreshCookie(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == RefreshCookie {
			return c
		}
	}
	return nil
}

func TestHTTPRegisterSetsHttpOnlyCookie(t *testing.T) {
	h, _ := newHTTP(t, nil, CookieOptions{Secure: true, SameSite: "strict"})
	rec := testutil.Do(t, h, "POST", "/auth/register", map[string]string{"email": "a@example.com", "password": "password1"})
	testutil.Want(t, rec, http.StatusCreated)
	c := refreshCookie(rec)
	if c == nil || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != CookiePath || c.MaxAge <= 0 {
		t.Fatalf("cookie attributes: %+v", c)
	}
	body := rec.Body.String()
	if strings.Contains(body, c.Value) || strings.Contains(body, "password") {
		t.Fatalf("refresh token or password hash leaked into the body: %s", body)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("token responses must not be cached")
	}
	resp := testutil.Decode[TokenResponse](t, rec)
	if resp.AccessToken == "" || resp.User.Email != "a@example.com" {
		t.Fatalf("%+v", resp)
	}
}

func TestHTTPValidationAndErrors(t *testing.T) {
	h, _ := newHTTP(t, nil, CookieOptions{})
	rec := testutil.Do(t, h, "POST", "/auth/register", map[string]string{"email": "bad", "password": "x"})
	testutil.Want(t, rec, http.StatusUnprocessableEntity)
	if testutil.ErrorCode(t, rec) != "validation_failed" || !strings.Contains(rec.Body.String(), `"email"`) {
		t.Fatalf("body: %s", rec.Body.String())
	}
	rec = testutil.Do(t, h, "POST", "/auth/login", "{not json")
	testutil.Want(t, rec, http.StatusBadRequest)
	rec = testutil.Do(t, h, "POST", "/auth/login", map[string]string{"email": "a@example.com", "password": "password1"})
	testutil.Want(t, rec, http.StatusUnauthorized)
	if testutil.ErrorCode(t, rec) != "invalid_credentials" {
		t.Fatal(rec.Body.String())
	}
	// Protected routes without a principal.
	testutil.Want(t, testutil.Do(t, h, "GET", "/me", nil), http.StatusUnauthorized)
	testutil.Want(t, testutil.Do(t, h, "POST", "/auth/logout-all", nil), http.StatusUnauthorized)
}

func TestHTTPRefreshLogoutFlow(t *testing.T) {
	h, _ := newHTTP(t, nil, CookieOptions{AllowedOrigins: []string{"https://app.example.com"}})
	rec := testutil.Do(t, h, "POST", "/auth/register", map[string]string{"email": "a@example.com", "password": "password1"})
	c := refreshCookie(rec)

	call := func(path, origin string, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, nil)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		return out
	}
	// No cookie.
	rec = call("/auth/refresh", "", nil)
	testutil.Want(t, rec, http.StatusUnauthorized)
	if testutil.ErrorCode(t, rec) != "invalid_refresh" {
		t.Fatal(rec.Body.String())
	}
	// Cross-site origin is refused before the cookie is even read.
	testutil.Want(t, call("/auth/refresh", "https://evil.example.com", c), http.StatusForbidden)
	testutil.Want(t, call("/auth/logout", "https://evil.example.com", c), http.StatusForbidden)

	rec = call("/auth/refresh", "https://app.example.com", c)
	testutil.Want(t, rec, http.StatusOK)
	c2 := refreshCookie(rec)
	if c2 == nil || c2.Value == c.Value {
		t.Fatal("cookie must be rotated")
	}
	rec = call("/auth/logout", "", c2)
	testutil.Want(t, rec, http.StatusNoContent)
	if cleared := refreshCookie(rec); cleared == nil || cleared.MaxAge >= 0 {
		t.Fatalf("logout must clear the cookie: %+v", cleared)
	}
	rec = call("/auth/refresh", "", c2)
	testutil.Want(t, rec, http.StatusUnauthorized)
	if cleared := refreshCookie(rec); cleared == nil || cleared.MaxAge >= 0 {
		t.Fatal("a rejected refresh must clear the stale cookie")
	}
}

func TestHTTPMeAndLogoutAll(t *testing.T) {
	// Register through a public router, then call protected routes as that user.
	pub, e := newHTTP(t, nil, CookieOptions{})
	rec := testutil.Do(t, pub, "POST", "/auth/register", map[string]string{"email": "a@example.com", "password": "password1"})
	resp := testutil.Decode[TokenResponse](t, rec)
	c := refreshCookie(rec)

	hd := NewHandler(e.svc, CookieOptions{})
	authed := testutil.Router(reqctx.NewPrincipal(resp.User.ID, "a@example.com"), func(r chi.Router) { hd.Routes(r) })
	rec = testutil.Do(t, authed, "GET", "/me", nil)
	testutil.Want(t, rec, http.StatusOK)
	if me := testutil.Decode[Me](t, rec); me.Email != "a@example.com" || len(me.Roles) != 1 {
		t.Fatalf("%+v", me)
	}
	testutil.Want(t, testutil.Do(t, authed, "POST", "/auth/logout-all", nil), http.StatusNoContent)
	if _, err := e.svc.Refresh(ctx, c.Value); !apperr.Is(err, "invalid_refresh") {
		t.Fatalf("logout-all must revoke the refresh token: %v", err)
	}
}
