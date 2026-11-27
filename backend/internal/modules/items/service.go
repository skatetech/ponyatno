package items

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
	"boilerplate/internal/shared/reqctx"
)

// Repository is declared by the consumer so tests can swap it for a fake.
type Repository interface {
	Create(ctx context.Context, owner uuid.UUID, title, description, status string) (Item, error)
	Get(ctx context.Context, id uuid.UUID) (Item, error)
	List(ctx context.Context, f Filter, p pagination.Params) ([]Item, int64, error)
	Update(ctx context.Context, it Item) (Item, error)
	Delete(ctx context.Context, id uuid.UUID) error
}

type Service struct {
	repo  Repository
	audit audit.Recorder
}

func NewService(repo Repository, rec audit.Recorder) *Service {
	return &Service{repo: repo, audit: rec}
}

func (s *Service) Create(ctx context.Context, p *reqctx.Principal, req CreateRequest) (Item, error) {
	it, err := s.repo.Create(ctx, p.UserID, req.Title, req.Description, req.Status)
	if err != nil {
		return Item{}, err
	}
	s.audit.Record(ctx, audit.Event{Action: "items.create", ResourceType: "item", ResourceID: it.ID.String(),
		Metadata: map[string]any{"title": it.Title}})
	return it, nil
}

// load fetches the item and enforces ownership: the base permission covers
// the caller's own items, `<perm>:any` covers everyone's. A foreign item is
// reported as 404 so its existence is not leaked.
func (s *Service) load(ctx context.Context, p *reqctx.Principal, id uuid.UUID, perm string) (Item, error) {
	it, err := s.repo.Get(ctx, id)
	if err != nil {
		return Item{}, err
	}
	if !p.CanAccess(perm, it.OwnerID) {
		return Item{}, apperr.NotFound("item")
	}
	return it, nil
}

func (s *Service) Get(ctx context.Context, p *reqctx.Principal, id uuid.UUID) (Item, error) {
	return s.load(ctx, p, id, PermRead)
}

// List returns the caller's items; scope=all needs items:read:any.
func (s *Service) List(ctx context.Context, p *reqctx.Principal, f Filter, all bool, pg pagination.Params) ([]Item, int64, error) {
	if all {
		if !p.Can(PermReadAny) {
			return nil, 0, apperr.MissingPermission(PermReadAny)
		}
	} else {
		f.OwnerID = &p.UserID
	}
	return s.repo.List(ctx, f, pg)
}

func (s *Service) Update(ctx context.Context, p *reqctx.Principal, id uuid.UUID, req UpdateRequest) (Item, error) {
	it, err := s.load(ctx, p, id, PermWrite)
	if err != nil {
		return Item{}, err
	}
	if req.Title != nil {
		it.Title = strings.TrimSpace(*req.Title)
	}
	if req.Description != nil {
		it.Description = strings.TrimSpace(*req.Description)
	}
	if req.Status != nil {
		it.Status = *req.Status
	}
	if errs := validate(it.Title, it.Description, it.Status); len(errs) > 0 {
		return Item{}, apperr.Validation(errs)
	}
	out, err := s.repo.Update(ctx, it)
	if err != nil {
		return Item{}, err
	}
	s.audit.Record(ctx, audit.Event{Action: "items.update", ResourceType: "item", ResourceID: id.String(),
		Metadata: map[string]any{"title": out.Title, "status": out.Status}})
	return out, nil
}

func (s *Service) Delete(ctx context.Context, p *reqctx.Principal, id uuid.UUID) error {
	it, err := s.load(ctx, p, id, PermWrite)
	if err != nil {
		return err
	}
	if err := s.repo.Delete(ctx, id); err != nil {
		return err
	}
	s.audit.Record(ctx, audit.Event{Action: "items.delete", ResourceType: "item", ResourceID: id.String(),
		Metadata: map[string]any{"title": it.Title}})
	return nil
}
