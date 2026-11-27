package files

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"boilerplate/internal/platform/db"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
)

type PgRepository struct{ q *sqlcgen.Queries }

func NewRepository(pool *pgxpool.Pool) *PgRepository { return &PgRepository{q: sqlcgen.New(pool)} }

func toFile(f sqlcgen.File, err error) (File, error) {
	if db.IsNoRows(err) {
		return File{}, apperr.NotFound("file")
	}
	if err != nil {
		return File{}, err
	}
	return File{ID: f.ID, OwnerID: f.OwnerID, OriginalName: f.OriginalName, Mime: f.Mime, Size: f.Size,
		SHA256: f.Sha256, CreatedAt: f.CreatedAt, StorageKey: f.StorageKey}, nil
}

func (r *PgRepository) Create(ctx context.Context, f File) (File, error) {
	return toFile(r.q.CreateFile(ctx, sqlcgen.CreateFileParams{ID: f.ID, OwnerID: f.OwnerID, StorageKey: f.StorageKey,
		OriginalName: f.OriginalName, Mime: f.Mime, Size: f.Size, Sha256: f.SHA256}))
}

func (r *PgRepository) Get(ctx context.Context, id uuid.UUID) (File, error) {
	return toFile(r.q.GetFile(ctx, id))
}

func (r *PgRepository) List(ctx context.Context, owner *uuid.UUID, p pagination.Params) ([]File, int64, error) {
	rows, err := r.q.ListFiles(ctx, sqlcgen.ListFilesParams{OwnerID: owner, Lim: p.Limit(), Off: p.Offset()})
	if err != nil {
		return nil, 0, err
	}
	total, err := r.q.CountFiles(ctx, owner)
	if err != nil {
		return nil, 0, err
	}
	out := make([]File, len(rows))
	for i, row := range rows {
		out[i], _ = toFile(row, nil)
	}
	return out, total, nil
}

func (r *PgRepository) Delete(ctx context.Context, id uuid.UUID) error {
	n, err := r.q.DeleteFile(ctx, id)
	if err != nil {
		return err
	}
	if n == 0 {
		return apperr.NotFound("file")
	}
	return nil
}
