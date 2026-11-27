package items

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

func toItem(i sqlcgen.Item, err error) (Item, error) {
	if db.IsNoRows(err) {
		return Item{}, apperr.NotFound("item")
	}
	if err != nil {
		return Item{}, err
	}
	return Item{ID: i.ID, OwnerID: i.OwnerID, Title: i.Title, Description: i.Description,
		Status: i.Status, CreatedAt: i.CreatedAt, UpdatedAt: i.UpdatedAt}, nil
}

func (r *PgRepository) Create(ctx context.Context, owner uuid.UUID, title, description, status string) (Item, error) {
	return toItem(r.q.CreateItem(ctx, sqlcgen.CreateItemParams{OwnerID: owner, Title: title, Description: description, Status: status}))
}

func (r *PgRepository) Get(ctx context.Context, id uuid.UUID) (Item, error) {
	return toItem(r.q.GetItem(ctx, id))
}

func (r *PgRepository) List(ctx context.Context, f Filter, p pagination.Params) ([]Item, int64, error) {
	rows, err := r.q.ListItems(ctx, sqlcgen.ListItemsParams{OwnerID: f.OwnerID, Status: f.Status, Q: f.Query, Lim: p.Limit(), Off: p.Offset()})
	if err != nil {
		return nil, 0, err
	}
	total, err := r.q.CountItems(ctx, sqlcgen.CountItemsParams{OwnerID: f.OwnerID, Status: f.Status, Q: f.Query})
	if err != nil {
		return nil, 0, err
	}
	out := make([]Item, len(rows))
	for i, row := range rows {
		out[i], _ = toItem(row, nil)
	}
	return out, total, nil
}

func (r *PgRepository) Update(ctx context.Context, it Item) (Item, error) {
	return toItem(r.q.UpdateItem(ctx, sqlcgen.UpdateItemParams{ID: it.ID, Title: it.Title, Description: it.Description, Status: it.Status}))
}

func (r *PgRepository) Delete(ctx context.Context, id uuid.UUID) error {
	n, err := r.q.DeleteItem(ctx, id)
	if err != nil {
		return err
	}
	if n == 0 {
		return apperr.NotFound("item")
	}
	return nil
}
