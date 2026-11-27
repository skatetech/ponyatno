package audit

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5/pgxpool"

	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/pagination"
)

type PgRepository struct{ q *sqlcgen.Queries }

func NewRepository(pool *pgxpool.Pool) *PgRepository {
	return &PgRepository{q: sqlcgen.New(pool)}
}

func (r *PgRepository) Insert(ctx context.Context, e Event) error {
	meta := []byte("{}")
	if len(e.Metadata) > 0 {
		b, err := json.Marshal(e.Metadata)
		if err != nil {
			return err
		}
		meta = b
	}
	return r.q.InsertAudit(ctx, sqlcgen.InsertAuditParams{
		ActorID: e.ActorID, ActorEmail: e.ActorEmail, Action: e.Action,
		ResourceType: e.ResourceType, ResourceID: e.ResourceID, Metadata: meta,
		Ip: e.IP, UserAgent: e.UserAgent, RequestID: e.RequestID, Result: e.Result, CreatedAt: e.At,
	})
}

func (r *PgRepository) List(ctx context.Context, f Filter, p pagination.Params) ([]Entry, int64, error) {
	rows, err := r.q.ListAudit(ctx, sqlcgen.ListAuditParams{
		ActorID: f.ActorID, Action: f.Action, ResourceType: f.ResourceType, ResourceID: f.ResourceID,
		Result: f.Result, FromTime: f.From, ToTime: f.To, Lim: p.Limit(), Off: p.Offset(),
	})
	if err != nil {
		return nil, 0, err
	}
	total, err := r.q.CountAudit(ctx, sqlcgen.CountAuditParams{
		ActorID: f.ActorID, Action: f.Action, ResourceType: f.ResourceType, ResourceID: f.ResourceID,
		Result: f.Result, FromTime: f.From, ToTime: f.To,
	})
	if err != nil {
		return nil, 0, err
	}
	out := make([]Entry, len(rows))
	for i, a := range rows {
		out[i] = Entry{ID: a.ID, ActorID: a.ActorID, ActorEmail: a.ActorEmail, Action: a.Action,
			ResourceType: a.ResourceType, ResourceID: a.ResourceID, Metadata: a.Metadata, IP: a.Ip,
			UserAgent: a.UserAgent, RequestID: a.RequestID, Result: a.Result, CreatedAt: a.CreatedAt}
	}
	return out, total, nil
}
