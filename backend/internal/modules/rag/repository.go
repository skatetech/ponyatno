package rag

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

func toDoc(d sqlcgen.RagDocument, err error) (Document, error) {
	if db.IsNoRows(err) {
		return Document{}, apperr.NotFound("document")
	}
	if err != nil {
		return Document{}, err
	}
	return Document{ID: d.ID, OwnerID: d.OwnerID, Collection: d.Collection, Name: d.Name, Status: d.Status,
		Error: d.Error, ChunkCount: int(d.ChunkCount), JobID: d.JobID, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt, FileID: d.FileID}, nil
}

func (r *PgRepository) Create(ctx context.Context, owner uuid.UUID, collection string, fileID uuid.UUID, name string) (Document, error) {
	return toDoc(r.q.CreateRagDocument(ctx, sqlcgen.CreateRagDocumentParams{OwnerID: owner, Collection: collection, FileID: &fileID, Name: name}))
}

func (r *PgRepository) Get(ctx context.Context, id uuid.UUID) (Document, error) {
	return toDoc(r.q.GetRagDocument(ctx, id))
}

func (r *PgRepository) List(ctx context.Context, owner *uuid.UUID, collection string, p pagination.Params) ([]Document, int64, error) {
	rows, err := r.q.ListRagDocuments(ctx, sqlcgen.ListRagDocumentsParams{OwnerID: owner, Collection: collection, Lim: p.Limit(), Off: p.Offset()})
	if err != nil {
		return nil, 0, err
	}
	total, err := r.q.CountRagDocuments(ctx, sqlcgen.CountRagDocumentsParams{OwnerID: owner, Collection: collection})
	if err != nil {
		return nil, 0, err
	}
	out := make([]Document, len(rows))
	for i, row := range rows {
		out[i], _ = toDoc(row, nil)
	}
	return out, total, nil
}

func (r *PgRepository) SetStatus(ctx context.Context, id uuid.UUID, status, errMsg string, chunks int) (Document, error) {
	if len(errMsg) > 1000 {
		errMsg = errMsg[:1000]
	}
	return toDoc(r.q.SetRagDocumentStatus(ctx, sqlcgen.SetRagDocumentStatusParams{ID: id, Status: status, Error: errMsg, ChunkCount: int32(chunks)}))
}

func (r *PgRepository) SetJob(ctx context.Context, id, jobID uuid.UUID) error {
	return r.q.SetRagDocumentJob(ctx, sqlcgen.SetRagDocumentJobParams{ID: id, JobID: &jobID})
}

func (r *PgRepository) Delete(ctx context.Context, id uuid.UUID) error {
	n, err := r.q.DeleteRagDocument(ctx, id)
	if err != nil {
		return err
	}
	if n == 0 {
		return apperr.NotFound("document")
	}
	return nil
}
