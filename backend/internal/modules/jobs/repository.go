package jobs

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"boilerplate/internal/platform/db"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
)

type PgRepository struct{ q *sqlcgen.Queries }

func NewRepository(pool *pgxpool.Pool) *PgRepository { return &PgRepository{q: sqlcgen.New(pool)} }

func toJob(j sqlcgen.Job, err error) (Job, error) {
	if db.IsNoRows(err) {
		return Job{}, apperr.NotFound("job")
	}
	if err != nil {
		return Job{}, err
	}
	return Job{ID: j.ID, Type: j.Type, OwnerID: j.OwnerID, Status: j.Status, Progress: int(j.Progress),
		Message: j.Message, Payload: j.Payload, Result: j.Result, Error: j.Error, Attempts: int(j.Attempts),
		CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt, StartedAt: j.StartedAt, FinishedAt: j.FinishedAt}, nil
}

func (r *PgRepository) Create(ctx context.Context, id uuid.UUID, taskType string, owner *uuid.UUID, payload []byte) (Job, error) {
	return toJob(r.q.CreateJob(ctx, sqlcgen.CreateJobParams{ID: id, Type: taskType, OwnerID: owner, Payload: payload}))
}

func (r *PgRepository) Get(ctx context.Context, id uuid.UUID) (Job, error) {
	return toJob(r.q.GetJob(ctx, id))
}

func (r *PgRepository) List(ctx context.Context, f Filter, p pagination.Params) ([]Job, int64, error) {
	rows, err := r.q.ListJobs(ctx, sqlcgen.ListJobsParams{OwnerID: f.OwnerID, Status: f.Status, Type: f.Type, Lim: p.Limit(), Off: p.Offset()})
	if err != nil {
		return nil, 0, err
	}
	total, err := r.q.CountJobs(ctx, sqlcgen.CountJobsParams{OwnerID: f.OwnerID, Status: f.Status, Type: f.Type})
	if err != nil {
		return nil, 0, err
	}
	out := make([]Job, len(rows))
	for i, j := range rows {
		out[i], _ = toJob(j, nil)
	}
	return out, total, nil
}

func (r *PgRepository) MarkRunning(ctx context.Context, id uuid.UUID) (Job, error) {
	return toJob(r.q.MarkJobRunning(ctx, id))
}

func (r *PgRepository) UpdateProgress(ctx context.Context, id uuid.UUID, progress int, message string) (Job, error) {
	return toJob(r.q.UpdateJobProgress(ctx, sqlcgen.UpdateJobProgressParams{ID: id, Progress: int32(progress), Message: message}))
}

func (r *PgRepository) MarkSucceeded(ctx context.Context, id uuid.UUID, result []byte) (Job, error) {
	return toJob(r.q.MarkJobSucceeded(ctx, sqlcgen.MarkJobSucceededParams{ID: id, Result: result}))
}

func (r *PgRepository) MarkFailed(ctx context.Context, id uuid.UUID, status, errMsg string) (Job, error) {
	if len(errMsg) > 2000 {
		errMsg = errMsg[:2000]
	}
	return toJob(r.q.MarkJobFailed(ctx, sqlcgen.MarkJobFailedParams{ID: id, Status: status, Error: errMsg}))
}

func (r *PgRepository) DeleteOlderThan(ctx context.Context, t time.Time) (int64, error) {
	return r.q.DeleteOldJobs(ctx, &t)
}
