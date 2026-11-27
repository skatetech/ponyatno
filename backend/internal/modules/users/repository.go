package users

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"boilerplate/internal/platform/db"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
	"boilerplate/internal/shared/perm"
)

type PgRepository struct{ q *sqlcgen.Queries }

func NewRepository(pool *pgxpool.Pool) *PgRepository { return &PgRepository{q: sqlcgen.New(pool)} }

func toUser(u sqlcgen.User, roles []string) User {
	if roles == nil {
		roles = []string{}
	}
	return User{ID: u.ID, Email: u.Email, Name: u.Name, IsActive: u.IsActive, Roles: roles, CreatedAt: u.CreatedAt, UpdatedAt: u.UpdatedAt}
}

func (r *PgRepository) withRoles(ctx context.Context, rows []sqlcgen.User) ([]User, error) {
	ids := make([]uuid.UUID, len(rows))
	for i, u := range rows {
		ids[i] = u.ID
	}
	roles, err := r.q.ListRolesForUsers(ctx, ids)
	if err != nil {
		return nil, err
	}
	byUser := map[uuid.UUID][]string{}
	for _, ro := range roles {
		byUser[ro.UserID] = append(byUser[ro.UserID], ro.Name)
	}
	out := make([]User, len(rows))
	for i, u := range rows {
		out[i] = toUser(u, byUser[u.ID])
	}
	return out, nil
}

func (r *PgRepository) one(ctx context.Context, u sqlcgen.User, err error) (User, error) {
	if db.IsNoRows(err) {
		return User{}, apperr.NotFound("user")
	}
	if err != nil {
		return User{}, err
	}
	list, err := r.withRoles(ctx, []sqlcgen.User{u})
	if err != nil {
		return User{}, err
	}
	return list[0], nil
}

func (r *PgRepository) Get(ctx context.Context, id uuid.UUID) (User, error) {
	u, err := r.q.GetUserByID(ctx, id)
	return r.one(ctx, u, err)
}

func (r *PgRepository) PasswordHash(ctx context.Context, id uuid.UUID) (string, error) {
	u, err := r.q.GetUserByID(ctx, id)
	if db.IsNoRows(err) {
		return "", apperr.NotFound("user")
	}
	return u.PasswordHash, err
}

func (r *PgRepository) List(ctx context.Context, q string, p pagination.Params) ([]User, int64, error) {
	rows, err := r.q.ListUsers(ctx, sqlcgen.ListUsersParams{Q: q, Lim: p.Limit(), Off: p.Offset()})
	if err != nil {
		return nil, 0, err
	}
	total, err := r.q.CountUsers(ctx, q)
	if err != nil {
		return nil, 0, err
	}
	out, err := r.withRoles(ctx, rows)
	return out, total, err
}

func (r *PgRepository) UpdateName(ctx context.Context, id uuid.UUID, name string) (User, error) {
	u, err := r.q.UpdateUserName(ctx, sqlcgen.UpdateUserNameParams{ID: id, Name: name})
	return r.one(ctx, u, err)
}

func (r *PgRepository) UpdatePassword(ctx context.Context, id uuid.UUID, hash string) error {
	return r.q.UpdateUserPassword(ctx, sqlcgen.UpdateUserPasswordParams{ID: id, PasswordHash: hash})
}

func (r *PgRepository) AdminUpdate(ctx context.Context, id uuid.UUID, name *string, isActive *bool) (User, error) {
	u, err := r.q.UpdateUserAdmin(ctx, sqlcgen.UpdateUserAdminParams{ID: id, Name: name, IsActive: isActive})
	return r.one(ctx, u, err)
}

func (r *PgRepository) Delete(ctx context.Context, id uuid.UUID) error {
	n, err := r.q.DeleteUser(ctx, id)
	if err != nil {
		return err
	}
	if n == 0 {
		return apperr.NotFound("user")
	}
	return nil
}

func (r *PgRepository) RevokeSessions(ctx context.Context, id uuid.UUID) error {
	return r.q.RevokeUserRefreshTokens(ctx, id)
}

func (r *PgRepository) IsLastActiveAdmin(ctx context.Context, id uuid.UUID) (bool, error) {
	role, err := r.q.GetRoleByName(ctx, perm.RoleAdmin)
	if db.IsNoRows(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	roles, err := r.q.ListUserRoles(ctx, id)
	if err != nil {
		return false, err
	}
	isAdmin := false
	for _, ro := range roles {
		if ro.ID == role.ID {
			isAdmin = true
		}
	}
	if !isAdmin {
		return false, nil
	}
	u, err := r.q.GetUserByID(ctx, id)
	if err != nil {
		if db.IsNoRows(err) {
			return false, apperr.NotFound("user")
		}
		return false, err
	}
	if !u.IsActive {
		return false, nil
	}
	n, err := r.q.CountUsersWithRole(ctx, role.ID)
	return n <= 1, err
}
