package telegram

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"boilerplate/internal/platform/lock"
)

// Store persists the getUpdates offset so it survives restarts.
type Store interface {
	GetOffset(ctx context.Context) (int64, error)
	SetOffset(ctx context.Context, offset int64) error
}

// Handler processes one update (implemented by the assistant-backed handler).
type Handler interface {
	Handle(ctx context.Context, u Update)
}

// Poller is the single-instance long-polling consumer. A distributed lock with
// auto-extension guarantees only one process polls, even with WORKER_EMBEDDED
// or multiple replicas.
type Poller struct {
	client  *Client
	store   Store
	handler Handler
	locker  lock.Locker
}

func NewPoller(client *Client, store Store, handler Handler, locker lock.Locker) *Poller {
	return &Poller{client: client, store: store, handler: handler, locker: locker}
}

func (p *Poller) Run(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		err := lock.With(ctx, p.locker, "telegram:poller", 30*time.Second, func(ctx context.Context) error {
			offset, err := p.store.GetOffset(ctx)
			if err != nil {
				return err
			}
			updates, err := p.client.GetUpdates(ctx, offset, 25)
			if err != nil {
				return err
			}
			var maxID int64
			for _, u := range updates {
				p.handler.Handle(ctx, u)
				if u.UpdateID > maxID {
					maxID = u.UpdateID
				}
			}
			if len(updates) > 0 {
				return p.store.SetOffset(ctx, maxID+1)
			}
			return nil
		})
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, lock.ErrNotAcquired):
			sleep(ctx, 5*time.Second) // another replica is polling
		case err != nil:
			slog.Warn("telegram: poll batch failed", "error", err.Error())
			sleep(ctx, 3*time.Second)
		}
	}
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
