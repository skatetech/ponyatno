package ai

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"boilerplate/internal/platform/db/sqlcgen"
)

type PgUsageRepository struct{ q *sqlcgen.Queries }

func NewUsageRepository(pool *pgxpool.Pool) *PgUsageRepository {
	return &PgUsageRepository{q: sqlcgen.New(pool)}
}

func (r *PgUsageRepository) Insert(ctx context.Context, userID *uuid.UUID, provider, model, kind string, u Usage, cost float64, requestID string) error {
	return r.q.InsertAIUsage(ctx, sqlcgen.InsertAIUsageParams{UserID: userID, Provider: provider, Model: model, Kind: kind,
		InputTokens: int64(u.InputTokens), OutputTokens: int64(u.OutputTokens), CostUsd: cost, RequestID: requestID})
}

func (r *PgUsageRepository) TokensSince(ctx context.Context, userID uuid.UUID, since time.Time) (int64, error) {
	return r.q.SumUserTokensSince(ctx, sqlcgen.SumUserTokensSinceParams{UserID: &userID, CreatedAt: since})
}

func (r *PgUsageRepository) Summary(ctx context.Context, userID uuid.UUID, since time.Time) (int64, int64, int64, float64, error) {
	row, err := r.q.UsageSummarySince(ctx, sqlcgen.UsageSummarySinceParams{UserID: &userID, CreatedAt: since})
	return row.Requests, row.InputTokens, row.OutputTokens, row.CostUsd, err
}
