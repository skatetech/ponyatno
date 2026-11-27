package auth

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"boilerplate/internal/platform/db"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/apperr"
)

type PgRepository struct{ q *sqlcgen.Queries }

func NewRepository(pool *pgxpool.Pool) *PgRepository { return &PgRepository{q: sqlcgen.New(pool)} }

func toUser(u sqlcgen.User) User {
	return User{ID: u.ID, Email: u.Email, Name: u.Name, IsActive: u.IsActive, CreatedAt: u.CreatedAt, PasswordHash: u.PasswordHash}
}

func (r *PgRepository) CreateUser(ctx context.Context, email, hash, name string) (User, error) {
	u, err := r.q.CreateUser(ctx, sqlcgen.CreateUserParams{Email: email, PasswordHash: hash, Name: name})
	if db.IsUnique(err) {
		return User{}, apperr.Conflict("email_taken", "a user with this email already exists")
	}
	if err != nil {
		return User{}, err
	}
	return toUser(u), nil
}

func (r *PgRepository) GetUserByEmail(ctx context.Context, email string) (User, error) {
	u, err := r.q.GetUserByEmail(ctx, email)
	if db.IsNoRows(err) {
		return User{}, apperr.NotFound("user")
	}
	if err != nil {
		return User{}, err
	}
	return toUser(u), nil
}

func (r *PgRepository) GetUserByID(ctx context.Context, id uuid.UUID) (User, error) {
	u, err := r.q.GetUserByID(ctx, id)
	if db.IsNoRows(err) {
		return User{}, apperr.NotFound("user")
	}
	if err != nil {
		return User{}, err
	}
	return toUser(u), nil
}

func (r *PgRepository) CreateRefreshToken(ctx context.Context, userID, familyID uuid.UUID, hash string, expires time.Time, ip, ua string) error {
	_, err := r.q.CreateRefreshToken(ctx, sqlcgen.CreateRefreshTokenParams{
		UserID: userID, FamilyID: familyID, TokenHash: hash, ExpiresAt: expires, Ip: ip, UserAgent: ua})
	return err
}

func (r *PgRepository) GetRefreshTokenByHash(ctx context.Context, hash string) (RefreshToken, error) {
	t, err := r.q.GetRefreshTokenByHash(ctx, hash)
	if db.IsNoRows(err) {
		return RefreshToken{}, apperr.NotFound("refresh token")
	}
	if err != nil {
		return RefreshToken{}, err
	}
	return RefreshToken{ID: t.ID, UserID: t.UserID, FamilyID: t.FamilyID, ExpiresAt: t.ExpiresAt, UsedAt: t.UsedAt, RevokedAt: t.RevokedAt}, nil
}

func (r *PgRepository) MarkRefreshTokenUsed(ctx context.Context, id uuid.UUID) (bool, error) {
	n, err := r.q.MarkRefreshTokenUsed(ctx, id)
	return n == 1, err
}

func (r *PgRepository) RevokeFamily(ctx context.Context, familyID uuid.UUID) error {
	return r.q.RevokeRefreshFamily(ctx, familyID)
}

func (r *PgRepository) RevokeUser(ctx context.Context, userID uuid.UUID) error {
	return r.q.RevokeUserRefreshTokens(ctx, userID)
}

func (r *PgRepository) DeleteExpired(ctx context.Context) (int64, error) {
	return r.q.DeleteExpiredRefreshTokens(ctx)
}
