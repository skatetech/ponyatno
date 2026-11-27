package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"boilerplate/internal/platform/lock"
)

// Periodic describes a task that must run once per interval across all replicas.
type Periodic struct {
	Name     string
	Interval time.Duration
	Task     Task
	Opts     []Option
}

// Scheduler enqueues periodic tasks. Every replica may run it: a distributed
// lock per tick plus an idempotency key guarantee a single enqueue.
type Scheduler struct {
	q      Queue
	locker lock.Locker
	tasks  []Periodic
}

func NewScheduler(q Queue, locker lock.Locker) *Scheduler {
	return &Scheduler{q: q, locker: locker}
}

func (s *Scheduler) Add(p Periodic) { s.tasks = append(s.tasks, p) }

func (s *Scheduler) Run(ctx context.Context) {
	done := make(chan struct{}, len(s.tasks))
	for _, p := range s.tasks {
		go func(p Periodic) {
			defer func() { done <- struct{}{} }()
			t := time.NewTicker(p.Interval)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case now := <-t.C:
					s.tick(ctx, p, now)
				}
			}
		}(p)
	}
	for range s.tasks {
		<-done
	}
}

func (s *Scheduler) tick(ctx context.Context, p Periodic, now time.Time) {
	slot := now.UnixNano() / int64(p.Interval)
	// The lock is intentionally not released: it expires shortly before the
	// next tick, so other replicas skip this slot.
	_, err := s.locker.Acquire(ctx, "periodic:"+p.Name, p.Interval*9/10)
	if errors.Is(err, lock.ErrNotAcquired) {
		return
	}
	if err != nil {
		slog.Warn("periodic task skipped: lock unavailable", "task", p.Name, "error", err.Error())
		return
	}
	opts := append([]Option{Key(fmt.Sprintf("periodic:%s:%d", p.Name, slot))}, p.Opts...)
	if _, err := s.q.Enqueue(ctx, p.Task, opts...); err != nil && !errors.Is(err, ErrDuplicate) {
		slog.Warn("periodic task enqueue failed", "task", p.Name, "error", err.Error())
	}
}
