package permissions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/platform/cache"
	"boilerplate/internal/platform/lock"
	"boilerplate/internal/platform/pubsub"
	"boilerplate/internal/shared/apperr"
)

type Repository interface {
	Sync(ctx context.Context, defs []Def) error
	ListPermissions(ctx context.Context) ([]Permission, error)
	ListRoles(ctx context.Context) ([]Role, error)
	GetRole(ctx context.Context, id uuid.UUID) (Role, error)
	CreateRole(ctx context.Context, name, description string) (Role, error)
	UpdateRole(ctx context.Context, id uuid.UUID, name, description string) (Role, error)
	DeleteRole(ctx context.Context, id uuid.UUID) error
	SetRolePermissions(ctx context.Context, roleID uuid.UUID, perms []string) error
	UserRoles(ctx context.Context, userID uuid.UUID) ([]Role, error)
	SetUserRoles(ctx context.Context, userID uuid.UUID, roleIDs []uuid.UUID) error
	AddUserRoleByName(ctx context.Context, userID uuid.UUID, roleName string) error
	UserIDsByRole(ctx context.Context, roleID uuid.UUID) ([]uuid.UUID, error)
	CountActiveUsersWithRole(ctx context.Context, roleID uuid.UUID) (int64, error)
	Effective(ctx context.Context, userID uuid.UUID) ([]string, error)
}

const (
	invalidateChannel = "perms.invalidate"
	sharedTTL         = 5 * time.Minute
	localTTL          = 10 * time.Second
)

type Service struct {
	repo    Repository
	shared  cache.Cache // Redis: shared between replicas, fail-open
	local   *cache.Memory
	ps      pubsub.PubSub
	locker  lock.Locker
	audit   audit.Recorder
	catalog []Def
	// epoch is a fingerprint of the code catalog. It is part of the shared
	// cache key, so a release that adds or removes permissions never reads
	// entries cached by the previous release.
	epoch string
}

func NewService(repo Repository, shared cache.Cache, ps pubsub.PubSub, locker lock.Locker, rec audit.Recorder) *Service {
	return &Service{repo: repo, shared: shared, local: cache.NewMemory(), ps: ps, locker: locker, audit: rec}
}

// Register adds module permissions to the catalog. Call before Sync.
func (s *Service) Register(defs ...Def) { s.catalog = append(s.catalog, defs...) }

func (s *Service) Catalog() []Def { return s.catalog }

// Sync writes the code catalog to the database (idempotent).
func (s *Service) Sync(ctx context.Context) error {
	seen := map[string]bool{}
	for _, d := range s.catalog {
		if seen[d.Name] {
			return errors.New("permissions: duplicate permission " + d.Name)
		}
		seen[d.Name] = true
	}
	if err := s.repo.Sync(ctx, s.catalog); err != nil {
		return err
	}
	names := make([]string, 0, len(s.catalog))
	for _, d := range s.catalog {
		names = append(names, d.Name+"="+strings.Join(d.DefaultRoles, "+"))
	}
	sort.Strings(names)
	sum := sha256.Sum256([]byte(strings.Join(names, ",")))
	s.epoch = hex.EncodeToString(sum[:6])
	s.InvalidateAll(ctx)
	return nil
}

// Run listens for invalidation events from other replicas.
func (s *Service) Run(ctx context.Context) {
	ch, cancel := s.ps.Subscribe(invalidateChannel)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return
		case msg := <-ch:
			var ids []string
			if json.Unmarshal(msg, &ids) != nil || len(ids) == 0 {
				s.local.Clear()
				continue
			}
			for _, id := range ids {
				s.local.Delete(ctx, s.key(id))
			}
		}
	}
}

func (s *Service) key(userID string) string { return "perms:" + s.epoch + ":" + userID }

// Effective returns the user's permissions: local cache → Redis → database.
func (s *Service) Effective(ctx context.Context, userID uuid.UUID) (map[string]struct{}, error) {
	k := s.key(userID.String())
	if b, ok := s.local.Get(ctx, k); ok {
		return decodeSet(b), nil
	}
	if b, ok := s.shared.Get(ctx, k); ok {
		s.local.Set(ctx, k, b, localTTL)
		return decodeSet(b), nil
	}
	list, err := s.repo.Effective(ctx, userID)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(list)
	s.shared.Set(ctx, k, b, sharedTTL)
	s.local.Set(ctx, k, b, localTTL)
	return decodeSet(b), nil
}

func decodeSet(b []byte) map[string]struct{} {
	var list []string
	_ = json.Unmarshal(b, &list)
	set := make(map[string]struct{}, len(list))
	for _, p := range list {
		set[p] = struct{}{}
	}
	return set
}

// Invalidate drops cached permissions for the given users on all replicas.
func (s *Service) Invalidate(ctx context.Context, userIDs ...uuid.UUID) {
	if len(userIDs) == 0 {
		return
	}
	ids := make([]string, len(userIDs))
	keys := make([]string, len(userIDs))
	for i, id := range userIDs {
		ids[i] = id.String()
		keys[i] = s.key(ids[i])
	}
	s.shared.Delete(ctx, keys...)
	s.local.Delete(ctx, keys...)
	b, _ := json.Marshal(ids)
	s.ps.Publish(ctx, invalidateChannel, b)
}

// InvalidateAll clears local caches everywhere; shared entries expire by TTL
// or are removed per role by invalidateRole.
func (s *Service) InvalidateAll(ctx context.Context) {
	s.local.Clear()
	s.ps.Publish(ctx, invalidateChannel, []byte("[]"))
}

func (s *Service) invalidateRole(ctx context.Context, roleID uuid.UUID) {
	ids, err := s.repo.UserIDsByRole(ctx, roleID)
	if err != nil {
		slog.Warn("permissions: cannot list role members for invalidation", "error", err.Error())
		s.InvalidateAll(ctx)
		return
	}
	s.Invalidate(ctx, ids...)
}

// withRoleLock serialises matrix changes for one role across replicas, so a
// concurrent change cannot interleave between the write and the invalidation.
func (s *Service) withRoleLock(ctx context.Context, roleID uuid.UUID, fn func(ctx context.Context) error) error {
	err := lock.With(ctx, s.locker, "perms:role:"+roleID.String(), 10*time.Second, fn)
	if errors.Is(err, lock.ErrNotAcquired) {
		return apperr.Conflict("role_busy", "role is being modified, retry")
	}
	return err
}

func (s *Service) ListPermissions(ctx context.Context) ([]Permission, error) {
	return s.repo.ListPermissions(ctx)
}

func (s *Service) ListRoles(ctx context.Context) ([]Role, error) { return s.repo.ListRoles(ctx) }

func (s *Service) CreateRole(ctx context.Context, req RoleRequest) (Role, error) {
	role, err := s.repo.CreateRole(ctx, req.Name, req.Description)
	if err != nil {
		return Role{}, err
	}
	s.audit.Record(ctx, audit.Event{Action: "roles.create", ResourceType: "role", ResourceID: role.ID.String(), Metadata: map[string]any{"name": role.Name}})
	return role, nil
}

func (s *Service) UpdateRole(ctx context.Context, id uuid.UUID, req RoleRequest) (Role, error) {
	cur, err := s.repo.GetRole(ctx, id)
	if err != nil {
		return Role{}, err
	}
	if cur.IsSystem && cur.Name != req.Name {
		return Role{}, apperr.Conflict("system_role", "system roles cannot be renamed")
	}
	role, err := s.repo.UpdateRole(ctx, id, req.Name, req.Description)
	if err != nil {
		return Role{}, err
	}
	s.audit.Record(ctx, audit.Event{Action: "roles.update", ResourceType: "role", ResourceID: id.String(), Metadata: map[string]any{"name": role.Name}})
	return role, nil
}

func (s *Service) DeleteRole(ctx context.Context, id uuid.UUID) error {
	cur, err := s.repo.GetRole(ctx, id)
	if err != nil {
		return err
	}
	if cur.IsSystem {
		return apperr.Conflict("system_role", "system roles cannot be deleted")
	}
	return s.withRoleLock(ctx, id, func(ctx context.Context) error {
		members, _ := s.repo.UserIDsByRole(ctx, id)
		if err := s.repo.DeleteRole(ctx, id); err != nil {
			return err
		}
		s.Invalidate(ctx, members...)
		s.audit.Record(ctx, audit.Event{Action: "roles.delete", ResourceType: "role", ResourceID: id.String(), Metadata: map[string]any{"name": cur.Name}})
		return nil
	})
}

// SetRolePermissions replaces the permission set of a role.
func (s *Service) SetRolePermissions(ctx context.Context, id uuid.UUID, perms []string) (Role, error) {
	cur, err := s.repo.GetRole(ctx, id)
	if err != nil {
		return Role{}, err
	}
	if cur.Name == RoleAdmin {
		return Role{}, apperr.Conflict("system_role", "the admin role always has every permission")
	}
	known := map[string]bool{}
	for _, d := range s.catalog {
		known[d.Name] = true
	}
	uniq := map[string]bool{}
	bad := []string{}
	for _, p := range perms {
		if !known[p] {
			bad = append(bad, p)
		}
		uniq[p] = true
	}
	if len(bad) > 0 {
		return Role{}, apperr.New(http.StatusUnprocessableEntity, "validation_failed", "unknown permissions").
			WithDetails(map[string]any{"permissions": "unknown: " + joinSorted(bad)})
	}
	clean := make([]string, 0, len(uniq))
	for p := range uniq {
		clean = append(clean, p)
	}
	sort.Strings(clean)
	var out Role
	err = s.withRoleLock(ctx, id, func(ctx context.Context) error {
		if err := s.repo.SetRolePermissions(ctx, id, clean); err != nil {
			return err
		}
		s.invalidateRole(ctx, id)
		out, err = s.repo.GetRole(ctx, id)
		return err
	})
	if err != nil {
		return Role{}, err
	}
	s.audit.Record(ctx, audit.Event{Action: "roles.set_permissions", ResourceType: "role", ResourceID: id.String(), Metadata: map[string]any{"name": cur.Name, "before": cur.Permissions, "after": clean}})
	return out, nil
}

func joinSorted(s []string) string {
	sort.Strings(s)
	out := ""
	for i, v := range s {
		if i > 0 {
			out += ", "
		}
		out += v
	}
	return out
}

func (s *Service) UserRoles(ctx context.Context, userID uuid.UUID) ([]Role, error) {
	return s.repo.UserRoles(ctx, userID)
}

// SetUserRoles replaces a user's roles. The last active admin cannot be demoted.
func (s *Service) SetUserRoles(ctx context.Context, userID uuid.UUID, roleIDs []uuid.UUID) ([]Role, error) {
	before, err := s.repo.UserRoles(ctx, userID)
	if err != nil {
		return nil, err
	}
	keepsAdmin := false
	var adminID uuid.UUID
	for _, r := range before {
		if r.Name == RoleAdmin {
			adminID = r.ID
		}
	}
	for _, id := range roleIDs {
		if id == adminID {
			keepsAdmin = true
		}
	}
	if adminID != uuid.Nil && !keepsAdmin {
		n, err := s.repo.CountActiveUsersWithRole(ctx, adminID)
		if err != nil {
			return nil, err
		}
		if n <= 1 {
			return nil, apperr.Conflict("last_admin", "cannot remove the admin role from the last admin")
		}
	}
	if err := s.repo.SetUserRoles(ctx, userID, roleIDs); err != nil {
		return nil, err
	}
	s.Invalidate(ctx, userID)
	after, err := s.repo.UserRoles(ctx, userID)
	if err != nil {
		return nil, err
	}
	s.audit.Record(ctx, audit.Event{Action: "users.set_roles", ResourceType: "user", ResourceID: userID.String(), Metadata: map[string]any{"before": roleNames(before), "after": roleNames(after)}})
	return after, nil
}

// AssignRole adds a role by name (used on registration and by the seed).
func (s *Service) AssignRole(ctx context.Context, userID uuid.UUID, roleName string) error {
	if err := s.repo.AddUserRoleByName(ctx, userID, roleName); err != nil {
		return err
	}
	s.Invalidate(ctx, userID)
	return nil
}

// RoleNames returns the names of the user's roles.
func (s *Service) RoleNames(ctx context.Context, userID uuid.UUID) ([]string, error) {
	roles, err := s.repo.UserRoles(ctx, userID)
	if err != nil {
		return nil, err
	}
	return roleNames(roles), nil
}

func roleNames(roles []Role) []string {
	out := make([]string, len(roles))
	for i, r := range roles {
		out[i] = r.Name
	}
	return out
}

// Mine returns the caller's roles and effective permissions.
func (s *Service) Mine(ctx context.Context, userID uuid.UUID) (MyPermissionsResponse, error) {
	names, err := s.RoleNames(ctx, userID)
	if err != nil {
		return MyPermissionsResponse{}, err
	}
	set, err := s.Effective(ctx, userID)
	if err != nil {
		return MyPermissionsResponse{}, err
	}
	perms := make([]string, 0, len(set))
	for p := range set {
		perms = append(perms, p)
	}
	sort.Strings(perms)
	return MyPermissionsResponse{Roles: names, Permissions: perms}, nil
}
