package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/hibiken/asynq"

	"boilerplate/internal/platform/redisx"
)

// Asynq is the Redis-backed Queue.
type Asynq struct {
	rc        *redisx.Client
	client    *asynq.Client
	inspector *asynq.Inspector
	retention time.Duration
}

func NewAsynq(rc *redisx.Client) *Asynq {
	return &Asynq{
		rc:        rc,
		client:    asynq.NewClientFromRedisClient(rc.RDB),
		inspector: asynq.NewInspectorFromRedisClient(rc.RDB),
		retention: 24 * time.Hour,
	}
}

func (a *Asynq) Enqueue(ctx context.Context, task Task, opts ...Option) (string, error) {
	if !a.rc.Up() {
		return "", redisx.ErrUnavailable
	}
	o := buildOptions(opts)
	aopts := []asynq.Option{asynq.Queue(o.Queue), asynq.MaxRetry(o.MaxRetry), asynq.Timeout(o.Timeout)}
	if o.Delay > 0 {
		aopts = append(aopts, asynq.ProcessIn(o.Delay))
	}
	if o.Key != "" {
		// The task id is the idempotency key; retention keeps the id reserved
		// after completion so a late duplicate is still rejected.
		aopts = append(aopts, asynq.TaskID(o.Key), asynq.Retention(a.retention))
	}
	info, err := a.client.EnqueueContext(ctx, asynq.NewTask(task.Type, task.Payload), aopts...)
	if err != nil {
		if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
			return "", ErrDuplicate
		}
		a.rc.MarkDown()
		return "", err
	}
	return info.ID, nil
}

func (a *Asynq) Depth(context.Context) map[string]int {
	out := map[string]int{}
	if !a.rc.Up() {
		return out
	}
	for q := range Priorities {
		info, err := a.inspector.GetQueueInfo(q)
		if err != nil {
			continue // queue not created yet
		}
		out[q] = info.Pending + info.Scheduled + info.Retry + info.Active
	}
	return out
}

// DeadCount returns the number of archived (dead-letter) tasks in a queue.
func (a *Asynq) DeadCount(q string) int {
	info, err := a.inspector.GetQueueInfo(q)
	if err != nil {
		return 0
	}
	return info.Archived
}

// AsynqWorker runs handlers from the registry on an asynq server.
type AsynqWorker struct {
	rc          *redisx.Client
	reg         *Registry
	concurrency int
	backoff     func(retry int) time.Duration
	// scheduleEvery is how often delayed and retrying tasks are moved to the
	// ready queue (asynq default: 5s). Retries cannot start sooner than this.
	scheduleEvery time.Duration
}

func NewAsynqWorker(rc *redisx.Client, reg *Registry, concurrency int) *AsynqWorker {
	return &AsynqWorker{rc: rc, reg: reg, concurrency: concurrency, backoff: Backoff}
}

// SetBackoff overrides the retry delay (tests).
func (w *AsynqWorker) SetBackoff(fn func(retry int) time.Duration) { w.backoff = fn }

// SetScheduleInterval overrides how often delayed/retry tasks are picked up (tests).
func (w *AsynqWorker) SetScheduleInterval(d time.Duration) { w.scheduleEvery = d }

type slogAdapter struct{}

func (slogAdapter) Debug(args ...any) { slog.Debug(fmt.Sprint(args...)) }
func (slogAdapter) Info(args ...any)  { slog.Debug(fmt.Sprint(args...)) }
func (slogAdapter) Warn(args ...any)  { slog.Warn(fmt.Sprint(args...)) }
func (slogAdapter) Error(args ...any) { slog.Warn(fmt.Sprint(args...)) }
func (slogAdapter) Fatal(args ...any) { slog.Error(fmt.Sprint(args...)) }

// Run blocks until ctx is cancelled. It waits for Redis and restarts the
// server after an outage, so the worker survives Redis restarts.
func (w *AsynqWorker) Run(ctx context.Context) error {
	for ctx.Err() == nil {
		if !w.rc.Up() {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(time.Second):
			}
			continue
		}
		srv := asynq.NewServerFromRedisClient(w.rc.RDB, asynq.Config{
			Concurrency:              w.concurrency,
			Queues:                   Priorities,
			Logger:                   slogAdapter{},
			ShutdownTimeout:          20 * time.Second,
			DelayedTaskCheckInterval: w.scheduleEvery,
			RetryDelayFunc: func(n int, _ error, _ *asynq.Task) time.Duration {
				return w.backoff(n)
			},
			ErrorHandler: asynq.ErrorHandlerFunc(func(ctx context.Context, t *asynq.Task, err error) {
				retried, _ := asynq.GetRetryCount(ctx)
				maxRetry, _ := asynq.GetMaxRetry(ctx)
				if retried >= maxRetry || errors.Is(err, asynq.SkipRetry) {
					slog.Error("task moved to dead-letter", "type", t.Type(), "error", err.Error())
				} else {
					slog.Warn("task failed, will retry", "type", t.Type(), "retry", retried, "error", err.Error())
				}
			}),
		})
		handler := asynq.HandlerFunc(func(ctx context.Context, t *asynq.Task) error {
			id, _ := asynq.GetTaskID(ctx)
			retried, _ := asynq.GetRetryCount(ctx)
			maxRetry, _ := asynq.GetMaxRetry(ctx)
			qname, _ := asynq.GetQueueName(ctx)
			ctx = WithInfo(ctx, Info{ID: id, Type: t.Type(), Queue: qname, Retry: retried, MaxRetry: maxRetry})
			err := w.reg.Dispatch(ctx, t.Type(), t.Payload())
			if errors.Is(err, ErrSkipRetry) {
				return fmt.Errorf("%w: %w", err, asynq.SkipRetry)
			}
			return err
		})
		if err := srv.Start(handler); err != nil {
			slog.Warn("queue worker failed to start, retrying", "error", err.Error())
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(2 * time.Second):
			}
			continue
		}
		slog.Info("queue worker started", "backend", "asynq", "concurrency", w.concurrency)
		// Restart the server if Redis stays down, otherwise wait for shutdown.
		down := 0
		t := time.NewTicker(2 * time.Second)
	wait:
		for {
			select {
			case <-ctx.Done():
				break wait
			case <-t.C:
				if w.rc.Up() {
					down = 0
				} else if down++; down >= 5 {
					slog.Warn("redis is down, restarting queue worker when it returns")
					break wait
				}
			}
		}
		t.Stop()
		srv.Shutdown()
	}
	return nil
}
