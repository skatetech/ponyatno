package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/modules/permissions"
	"boilerplate/internal/platform/cache"
	"boilerplate/internal/platform/queue"
	"boilerplate/internal/platform/ratelimit"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
)

const TaskCleanup = "auth.cleanup_tokens"

type Repository interface {
	CreateUser(ctx context.Context, email, passwordHash, name string) (User, error)
	GetUserByEmail(ctx context.Context, email string) (User, error)
	GetUserByID(ctx context.Context, id uuid.UUID) (User, error)
	CreateRefreshToken(ctx context.Context, userID, familyID uuid.UUID, hash string, expires time.Time, ip, ua string) error
	GetRefreshTokenByHash(ctx context.Context, hash string) (RefreshToken, error)
	MarkRefreshTokenUsed(ctx context.Context, id uuid.UUID) (bool, error)
	RevokeFamily(ctx context.Context, familyID uuid.UUID) error
	RevokeUser(ctx context.Context, userID uuid.UUID) error
	DeleteExpired(ctx context.Context) (int64, error)
}

// Access is what auth needs from the permissions module.
type Access interface {
	AssignRole(ctx context.Context, userID uuid.UUID, roleName string) error
	Mine(ctx context.Context, userID uuid.UUID) (permissions.MyPermissionsResponse, error)
}

type Options struct {
	RefreshTTL          time.Duration
	RegistrationEnabled bool
	EmailLimitPerMin    int
	// ReuseGrace tolerates two tabs refreshing at the same moment.
	ReuseGrace time.Duration
}

type Service struct {
	repo    Repository
	hasher  *Hasher
	tokens  *Tokens
	access  Access
	audit   audit.Recorder
	limiter ratelimit.Limiter
	state   cache.Cache // login failure counters; must work without Redis
	opt     Options
	now     func() time.Time
	// dummyHash equalises timing for unknown emails.
	dummyHash string
}

func NewService(repo Repository, hasher *Hasher, tokens *Tokens, access Access, rec audit.Recorder,
	limiter ratelimit.Limiter, state cache.Cache, opt Options) *Service {
	if opt.ReuseGrace == 0 {
		opt.ReuseGrace = 10 * time.Second
	}
	dummy, _ := hasher.Hash("dummy-password-for-timing")
	return &Service{repo: repo, hasher: hasher, tokens: tokens, access: access, audit: rec,
		limiter: limiter, state: state, opt: opt, now: time.Now, dummyHash: dummy}
}

func (s *Service) Hasher() *Hasher { return s.hasher }

// RegisterHandlers wires the periodic cleanup of expired refresh tokens.
func (s *Service) RegisterHandlers(reg *queue.Registry) {
	reg.Register(TaskCleanup, func(ctx context.Context, _ []byte) error {
		_, err := s.repo.DeleteExpired(ctx)
		return err
	})
}

var (
	errInvalidCredentials = apperr.New(http.StatusUnauthorized, "invalid_credentials", "invalid email or password")
	errInvalidRefresh     = apperr.New(http.StatusUnauthorized, "invalid_refresh", "refresh token is invalid or expired")
)

func (s *Service) limitEmail(ctx context.Context, email string) error {
	if s.opt.EmailLimitPerMin <= 0 {
		return nil
	}
	res, err := s.limiter.Allow(ctx, "auth:email:"+email, s.opt.EmailLimitPerMin, time.Minute)
	if err == nil && !res.Allowed {
		return apperr.TooMany("too many attempts for this email", int(res.RetryAfter.Seconds()+0.999))
	}
	return nil
}

// ---- progressive delay ----

type failState struct {
	Fails int       `json:"fails"`
	Until time.Time `json:"until"`
}

const (
	failFreeAttempts = 3
	failMaxDelay     = 15 * time.Minute
	failStateTTL     = 30 * time.Minute
)

func failKey(email string) string { return "authfail:" + email }

func (s *Service) loadFails(ctx context.Context, email string) failState {
	var st failState
	if b, ok := s.state.Get(ctx, failKey(email)); ok {
		_ = json.Unmarshal(b, &st)
	}
	return st
}

// checkDelay rejects the attempt while the account is in a penalty window.
func (s *Service) checkDelay(ctx context.Context, email string) error {
	st := s.loadFails(ctx, email)
	if wait := st.Until.Sub(s.now()); wait > 0 {
		return apperr.New(http.StatusTooManyRequests, "too_many_attempts",
			"too many failed attempts, try again later").WithRetryAfter(int(wait.Seconds() + 0.999))
	}
	return nil
}

// FailDelay is the penalty after the n-th consecutive failure: 0,0,1s,2s,4s… up to 15m.
func FailDelay(fails int) time.Duration {
	if fails < failFreeAttempts {
		return 0
	}
	shift := fails - failFreeAttempts
	if shift > 20 {
		return failMaxDelay
	}
	d := time.Duration(1<<uint(shift)) * time.Second
	if d > failMaxDelay {
		d = failMaxDelay
	}
	return d
}

func (s *Service) recordFailure(ctx context.Context, email string) {
	st := s.loadFails(ctx, email)
	st.Fails++
	st.Until = s.now().Add(FailDelay(st.Fails))
	b, _ := json.Marshal(st)
	s.state.Set(ctx, failKey(email), b, failStateTTL)
}

// ---- use cases ----

func (s *Service) Register(ctx context.Context, req RegisterRequest) (*Session, error) {
	if !s.opt.RegistrationEnabled {
		return nil, apperr.New(http.StatusForbidden, "registration_disabled", "registration is disabled")
	}
	if err := s.limitEmail(ctx, req.Email); err != nil {
		return nil, err
	}
	hash, err := s.hasher.Hash(req.Password)
	if err != nil {
		return nil, err
	}
	user, err := s.repo.CreateUser(ctx, req.Email, hash, req.Name)
	if err != nil {
		if apperr.Is(err, "email_taken") {
			s.audit.Record(ctx, audit.Event{Action: "auth.register", ResourceType: "user", Result: audit.Failure,
				ActorEmail: req.Email, Metadata: map[string]any{"reason": "email_taken"}})
		}
		return nil, err
	}
	if err := s.access.AssignRole(ctx, user.ID, permissions.RoleUser); err != nil {
		return nil, err
	}
	s.audit.Record(ctx, audit.Event{Action: "auth.register", ResourceType: "user", ResourceID: user.ID.String(),
		ActorID: &user.ID, ActorEmail: user.Email})
	return s.newSession(ctx, user, uuid.New())
}

func (s *Service) Login(ctx context.Context, req LoginRequest) (*Session, error) {
	if err := s.limitEmail(ctx, req.Email); err != nil {
		return nil, err
	}
	if err := s.checkDelay(ctx, req.Email); err != nil {
		return nil, err
	}
	fail := func(reason string, user *User) {
		s.recordFailure(ctx, req.Email)
		e := audit.Event{Action: "auth.login", ResourceType: "user", Result: audit.Failure,
			ActorEmail: req.Email, Metadata: map[string]any{"reason": reason}}
		if user != nil {
			e.ActorID, e.ResourceID = &user.ID, user.ID.String()
		}
		s.audit.Record(ctx, e)
	}
	user, err := s.repo.GetUserByEmail(ctx, req.Email)
	if err != nil {
		if apperr.Is(err, "not_found") {
			_, _ = s.hasher.Verify(req.Password, s.dummyHash)
			fail("unknown_email", nil)
			return nil, errInvalidCredentials
		}
		return nil, err
	}
	ok, err := s.hasher.Verify(req.Password, user.PasswordHash)
	if err != nil || !ok {
		fail("wrong_password", &user)
		return nil, errInvalidCredentials
	}
	if !user.IsActive {
		fail("account_disabled", &user)
		return nil, apperr.New(http.StatusForbidden, "account_disabled", "this account is disabled")
	}
	s.state.Delete(ctx, failKey(req.Email))
	sess, err := s.newSession(ctx, user, uuid.New())
	if err != nil {
		return nil, err
	}
	s.audit.Record(ctx, audit.Event{Action: "auth.login", ResourceType: "user", ResourceID: user.ID.String(),
		ActorID: &user.ID, ActorEmail: user.Email})
	return sess, nil
}

// Refresh rotates the refresh token. Presenting an already used token means it
// was stolen or replayed: the whole token family is revoked.
func (s *Service) Refresh(ctx context.Context, plain string) (*Session, error) {
	return s.refreshForUser(ctx, plain, nil)
}

func (s *Service) refreshForUser(ctx context.Context, plain string, userID *uuid.UUID) (*Session, error) {
	if plain == "" {
		return nil, errInvalidRefresh
	}
	rt, err := s.repo.GetRefreshTokenByHash(ctx, HashRefreshToken(plain))
	if err != nil {
		if apperr.Is(err, "not_found") {
			return nil, errInvalidRefresh
		}
		return nil, err
	}
	if rt.RevokedAt != nil || s.now().After(rt.ExpiresAt) || (userID != nil && rt.UserID != *userID) {
		return nil, errInvalidRefresh
	}
	reuse := func() error {
		_ = s.repo.RevokeFamily(ctx, rt.FamilyID)
		s.audit.Record(ctx, audit.Event{Action: "auth.refresh_reuse", ResourceType: "user",
			ResourceID: rt.UserID.String(), ActorID: &rt.UserID, Result: audit.Failure,
			Metadata: map[string]any{"family_id": rt.FamilyID.String()}})
		return apperr.New(http.StatusUnauthorized, "refresh_reused", "refresh token was already used; session revoked")
	}
	conflict := apperr.Conflict("refresh_conflict", "refresh already in progress, retry")
	if rt.UsedAt != nil {
		if s.now().Sub(*rt.UsedAt) <= s.opt.ReuseGrace {
			return nil, conflict
		}
		return nil, reuse()
	}
	marked, err := s.repo.MarkRefreshTokenUsed(ctx, rt.ID)
	if err != nil {
		return nil, err
	}
	if !marked { // lost the race with a concurrent refresh
		return nil, conflict
	}
	user, err := s.repo.GetUserByID(ctx, rt.UserID)
	if err != nil || !user.IsActive {
		_ = s.repo.RevokeFamily(ctx, rt.FamilyID)
		return nil, errInvalidRefresh
	}
	sess, err := s.newSession(ctx, user, rt.FamilyID)
	if err != nil {
		return nil, err
	}
	s.audit.Record(ctx, audit.Event{Action: "auth.refresh", ResourceType: "user", ResourceID: user.ID.String(),
		ActorID: &user.ID, ActorEmail: user.Email})
	return sess, nil
}

// Logout revokes the session the refresh token belongs to. Unknown tokens are ignored.
func (s *Service) Logout(ctx context.Context, plain string) error {
	if plain == "" {
		return nil
	}
	rt, err := s.repo.GetRefreshTokenByHash(ctx, HashRefreshToken(plain))
	if err != nil {
		if apperr.Is(err, "not_found") {
			return nil
		}
		return err
	}
	if err := s.repo.RevokeFamily(ctx, rt.FamilyID); err != nil {
		return err
	}
	s.audit.Record(ctx, audit.Event{Action: "auth.logout", ResourceType: "user", ResourceID: rt.UserID.String(), ActorID: &rt.UserID})
	return nil
}

// LogoutAll revokes every session of the user.
func (s *Service) LogoutAll(ctx context.Context, userID uuid.UUID) error {
	if err := s.repo.RevokeUser(ctx, userID); err != nil {
		return err
	}
	s.audit.Record(ctx, audit.Event{Action: "auth.logout_all", ResourceType: "user", ResourceID: userID.String()})
	return nil
}

func (s *Service) Me(ctx context.Context, userID uuid.UUID) (Me, error) {
	user, err := s.repo.GetUserByID(ctx, userID)
	if err != nil {
		if apperr.Is(err, "not_found") {
			return Me{}, apperr.Unauthorized("user no longer exists")
		}
		return Me{}, err
	}
	return s.me(ctx, user)
}

func (s *Service) me(ctx context.Context, user User) (Me, error) {
	mine, err := s.access.Mine(ctx, user.ID)
	if err != nil {
		return Me{}, err
	}
	return Me{User: user, Roles: mine.Roles, Permissions: mine.Permissions}, nil
}

func (s *Service) newSession(ctx context.Context, user User, familyID uuid.UUID) (*Session, error) {
	access, err := s.tokens.IssueAccess(user.ID, user.Email)
	if err != nil {
		return nil, err
	}
	plain, hash, err := NewRefreshToken()
	if err != nil {
		return nil, err
	}
	expires := s.now().Add(s.opt.RefreshTTL)
	meta := reqctx.MetaFrom(ctx)
	if err := s.repo.CreateRefreshToken(ctx, user.ID, familyID, hash, expires, meta.IP, meta.UserAgent); err != nil {
		return nil, err
	}
	me, err := s.me(ctx, user)
	if err != nil {
		return nil, err
	}
	return &Session{
		Response: TokenResponse{AccessToken: access, TokenType: "Bearer",
			ExpiresIn: int(s.tokens.TTL().Seconds()), User: me},
		Refresh: plain, RefreshExpires: expires,
	}, nil
}

// EnsureUser creates a user with the given role if the email is free (dev seed).
func (s *Service) EnsureUser(ctx context.Context, email, password, name, role string) (bool, error) {
	if _, err := s.repo.GetUserByEmail(ctx, email); err == nil {
		return false, nil
	} else if !apperr.Is(err, "not_found") {
		return false, err
	}
	hash, err := s.hasher.Hash(password)
	if err != nil {
		return false, err
	}
	user, err := s.repo.CreateUser(ctx, email, hash, name)
	if err != nil {
		if apperr.Is(err, "email_taken") {
			return false, nil
		}
		return false, err
	}
	if err := s.access.AssignRole(ctx, user.ID, role); err != nil {
		return false, err
	}
	if role != permissions.RoleUser {
		if err := s.access.AssignRole(ctx, user.ID, permissions.RoleUser); err != nil && !errors.Is(err, context.Canceled) {
			return false, err
		}
	}
	return true, nil
}
