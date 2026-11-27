package permissions

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"boilerplate/internal/platform/db"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/apperr"
)

type PgRepository struct {
	pool *pgxpool.Pool
	q    *sqlcgen.Queries
}

func NewRepository(pool *pgxpool.Pool) *PgRepository {
	return &PgRepository{pool: pool, q: sqlcgen.New(pool)}
}

// Sync upserts the catalog and system roles in one transaction. An advisory
// lock serialises replicas that start at the same time.
func (r *PgRepository) Sync(ctx context.Context, defs []Def) error {
	return db.InTx(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(871001)"); err != nil {
			return err
		}
		q := r.q.WithTx(tx)
		existing, err := q.ListPermissions(ctx)
		if err != nil {
			return err
		}
		had := map[string]bool{}
		for _, p := range existing {
			had[p.Name] = true
		}
		roles := map[string]uuid.UUID{}
		for name, desc := range map[string]string{RoleAdmin: "Full access", RoleUser: "Default role for registered users"} {
			row, err := q.UpsertSystemRole(ctx, sqlcgen.UpsertSystemRoleParams{Name: name, Description: desc})
			if err != nil {
				return err
			}
			roles[name] = row.ID
		}
		names := make([]string, 0, len(defs))
		for _, d := range defs {
			names = append(names, d.Name)
			if err := q.UpsertPermission(ctx, sqlcgen.UpsertPermissionParams{Name: d.Name, Description: d.Description}); err != nil {
				return err
			}
			// admin always holds every permission
			if err := q.AddRolePermission(ctx, sqlcgen.AddRolePermissionParams{RoleID: roles[RoleAdmin], Permission: d.Name}); err != nil {
				return err
			}
			if had[d.Name] {
				continue // keep whatever the operator configured in the matrix
			}
			for _, rn := range d.DefaultRoles {
				if id, ok := roles[rn]; ok {
					if err := q.AddRolePermission(ctx, sqlcgen.AddRolePermissionParams{RoleID: id, Permission: d.Name}); err != nil {
						return err
					}
				}
			}
		}
		return q.DeleteStalePermissions(ctx, names)
	})
}

func (r *PgRepository) ListPermissions(ctx context.Context) ([]Permission, error) {
	rows, err := r.q.ListPermissions(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Permission, len(rows))
	for i, p := range rows {
		out[i] = Permission{Name: p.Name, Description: p.Description}
	}
	return out, nil
}

func toRole(r sqlcgen.Role, perms []string) Role {
	if perms == nil {
		perms = []string{}
	}
	return Role{ID: r.ID, Name: r.Name, Description: r.Description, IsSystem: r.IsSystem, Permissions: perms, CreatedAt: r.CreatedAt}
}

func (r *PgRepository) ListRoles(ctx context.Context) ([]Role, error) {
	roles, err := r.q.ListRoles(ctx)
	if err != nil {
		return nil, err
	}
	all, err := r.q.ListAllRolePermissions(ctx)
	if err != nil {
		return nil, err
	}
	byRole := map[uuid.UUID][]string{}
	for _, rp := range all {
		byRole[rp.RoleID] = append(byRole[rp.RoleID], rp.Permission)
	}
	out := make([]Role, len(roles))
	for i, role := range roles {
		out[i] = toRole(role, byRole[role.ID])
	}
	return out, nil
}

func (r *PgRepository) GetRole(ctx context.Context, id uuid.UUID) (Role, error) {
	role, err := r.q.GetRole(ctx, id)
	if db.IsNoRows(err) {
		return Role{}, apperr.NotFound("role")
	}
	if err != nil {
		return Role{}, err
	}
	perms, err := r.q.ListRolePermissions(ctx, id)
	if err != nil {
		return Role{}, err
	}
	return toRole(role, perms), nil
}

func (r *PgRepository) CreateRole(ctx context.Context, name, description string) (Role, error) {
	role, err := r.q.CreateRole(ctx, sqlcgen.CreateRoleParams{Name: name, Description: description})
	if db.IsUnique(err) {
		return Role{}, apperr.Conflict("role_exists", "a role with this name already exists")
	}
	if err != nil {
		return Role{}, err
	}
	return toRole(role, nil), nil
}

func (r *PgRepository) UpdateRole(ctx context.Context, id uuid.UUID, name, description string) (Role, error) {
	_, err := r.q.UpdateRole(ctx, sqlcgen.UpdateRoleParams{ID: id, Name: name, Description: description})
	switch {
	case db.IsNoRows(err):
		return Role{}, apperr.NotFound("role")
	case db.IsUnique(err):
		return Role{}, apperr.Conflict("role_exists", "a role with this name already exists")
	case err != nil:
		return Role{}, err
	}
	return r.GetRole(ctx, id)
}

func (r *PgRepository) DeleteRole(ctx context.Context, id uuid.UUID) error {
	n, err := r.q.DeleteRole(ctx, id)
	if err != nil {
		return err
	}
	if n == 0 {
		return apperr.NotFound("role")
	}
	return nil
}

func (r *PgRepository) SetRolePermissions(ctx context.Context, roleID uuid.UUID, perms []string) error {
	return db.InTx(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		if err := q.DeleteRolePermissions(ctx, roleID); err != nil {
			return err
		}
		for _, p := range perms {
			if err := q.AddRolePermission(ctx, sqlcgen.AddRolePermissionParams{RoleID: roleID, Permission: p}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *PgRepository) UserRoles(ctx context.Context, userID uuid.UUID) ([]Role, error) {
	rows, err := r.q.ListUserRoles(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]Role, len(rows))
	for i, role := range rows {
		out[i] = toRole(role, nil)
	}
	return out, nil
}

func (r *PgRepository) SetUserRoles(ctx context.Context, userID uuid.UUID, roleIDs []uuid.UUID) error {
	err := db.InTx(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		if err := q.DeleteUserRoles(ctx, userID); err != nil {
			return err
		}
		for _, id := range roleIDs {
			if err := q.AddUserRole(ctx, sqlcgen.AddUserRoleParams{UserID: userID, RoleID: id}); err != nil {
				return err
			}
		}
		return nil
	})
	if db.IsForeignKey(err) {
		return apperr.NotFound("user or role")
	}
	return err
}

func (r *PgRepository) AddUserRoleByName(ctx context.Context, userID uuid.UUID, roleName string) error {
	role, err := r.q.GetRoleByName(ctx, roleName)
	if db.IsNoRows(err) {
		return apperr.NotFound("role")
	}
	if err != nil {
		return err
	}
	return r.q.AddUserRole(ctx, sqlcgen.AddUserRoleParams{UserID: userID, RoleID: role.ID})
}

func (r *PgRepository) UserIDsByRole(ctx context.Context, roleID uuid.UUID) ([]uuid.UUID, error) {
	return r.q.ListUserIDsByRole(ctx, roleID)
}

func (r *PgRepository) CountActiveUsersWithRole(ctx context.Context, roleID uuid.UUID) (int64, error) {
	return r.q.CountUsersWithRole(ctx, roleID)
}

func (r *PgRepository) Effective(ctx context.Context, userID uuid.UUID) ([]string, error) {
	return r.q.EffectivePermissions(ctx, userID)
}
