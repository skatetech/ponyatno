package users

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
	"boilerplate/internal/shared/reqctx"
)

type Repository interface {
	Get(ctx context.Context, id uuid.UUID) (User, error)
	PasswordHash(ctx context.Context, id uuid.UUID) (string, error)
	List(ctx context.Context, q string, p pagination.Params) ([]User, int64, error)
	UpdateName(ctx context.Context, id uuid.UUID, name string) (User, error)
	UpdatePassword(ctx context.Context, id uuid.UUID, hash string) error
	AdminUpdate(ctx context.Context, id uuid.UUID, name *string, isActive *bool) (User, error)
	Delete(ctx context.Context, id uuid.UUID) error
	RevokeSessions(ctx context.Context, id uuid.UUID) error
	IsLastActiveAdmin(ctx context.Context, id uuid.UUID) (bool, error)
}

// PasswordHasher is provided by the auth module.
type PasswordHasher interface {
	Hash(password string) (string, error)
	Verify(password, encoded string) (bool, error)
}

// CacheInvalidator drops cached permissions when a user changes.
type CacheInvalidator interface {
	Invalidate(ctx context.Context, userIDs ...uuid.UUID)
}

type Service struct {
	repo   Repository
	hasher PasswordHasher
	perms  CacheInvalidator
	audit  audit.Recorder
}

func NewService(repo Repository, hasher PasswordHasher, perms CacheInvalidator, rec audit.Recorder) *Service {
	return &Service{repo: repo, hasher: hasher, perms: perms, audit: rec}
}

func (s *Service) Get(ctx context.Context, id uuid.UUID) (User, error) { return s.repo.Get(ctx, id) }

func (s *Service) List(ctx context.Context, q string, p pagination.Params) ([]User, int64, error) {
	return s.repo.List(ctx, q, p)
}

func (s *Service) UpdateProfile(ctx context.Context, p *reqctx.Principal, req UpdateProfileRequest) (User, error) {
	u, err := s.repo.UpdateName(ctx, p.UserID, req.Name)
	if err != nil {
		return User{}, err
	}
	s.audit.Record(ctx, audit.Event{Action: "users.update_profile", ResourceType: "user", ResourceID: p.UserID.String()})
	return u, nil
}

// ChangePassword verifies the current password and signs out every session.
func (s *Service) ChangePassword(ctx context.Context, p *reqctx.Principal, req ChangePasswordRequest) error {
	hash, err := s.repo.PasswordHash(ctx, p.UserID)
	if err != nil {
		return err
	}
	if ok, err := s.hasher.Verify(req.CurrentPassword, hash); err != nil || !ok {
		s.audit.Record(ctx, audit.Event{Action: "users.change_password", ResourceType: "user",
			ResourceID: p.UserID.String(), Result: audit.Failure})
		return apperr.New(http.StatusUnprocessableEntity, "validation_failed", "validation failed").
			WithDetails(map[string]string{"current_password": "is incorrect"})
	}
	newHash, err := s.hasher.Hash(req.NewPassword)
	if err != nil {
		return err
	}
	if err := s.repo.UpdatePassword(ctx, p.UserID, newHash); err != nil {
		return err
	}
	if err := s.repo.RevokeSessions(ctx, p.UserID); err != nil {
		return err
	}
	s.audit.Record(ctx, audit.Event{Action: "users.change_password", ResourceType: "user", ResourceID: p.UserID.String()})
	return nil
}

func (s *Service) guardLastAdmin(ctx context.Context, id uuid.UUID) error {
	last, err := s.repo.IsLastActiveAdmin(ctx, id)
	if err != nil {
		return err
	}
	if last {
		return apperr.Conflict("last_admin", "cannot deactivate or delete the last admin")
	}
	return nil
}

func (s *Service) AdminUpdate(ctx context.Context, p *reqctx.Principal, id uuid.UUID, req AdminUpdateRequest) (User, error) {
	deactivating := req.IsActive != nil && !*req.IsActive
	if deactivating {
		if id == p.UserID {
			return User{}, apperr.Conflict("self_action", "you cannot deactivate yourself")
		}
		if err := s.guardLastAdmin(ctx, id); err != nil {
			return User{}, err
		}
	}
	u, err := s.repo.AdminUpdate(ctx, id, req.Name, req.IsActive)
	if err != nil {
		return User{}, err
	}
	if deactivating {
		if err := s.repo.RevokeSessions(ctx, id); err != nil {
			return User{}, err
		}
	}
	meta := map[string]any{}
	if req.Name != nil {
		meta["name"] = *req.Name
	}
	if req.IsActive != nil {
		meta["is_active"] = *req.IsActive
	}
	s.audit.Record(ctx, audit.Event{Action: "users.update", ResourceType: "user", ResourceID: id.String(), Metadata: meta})
	return u, nil
}

func (s *Service) Delete(ctx context.Context, p *reqctx.Principal, id uuid.UUID) error {
	if id == p.UserID {
		return apperr.Conflict("self_action", "you cannot delete yourself")
	}
	if err := s.guardLastAdmin(ctx, id); err != nil {
		return err
	}
	u, err := s.repo.Get(ctx, id)
	if err != nil {
		return err
	}
	if err := s.repo.Delete(ctx, id); err != nil {
		return err
	}
	s.perms.Invalidate(ctx, id)
	s.audit.Record(ctx, audit.Event{Action: "users.delete", ResourceType: "user", ResourceID: id.String(),
		Metadata: map[string]any{"email": u.Email}})
	return nil
}
