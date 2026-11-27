package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/platform/metrics"
	"boilerplate/internal/platform/pubsub"
	"boilerplate/internal/platform/queue"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
	"boilerplate/internal/shared/reqctx"
)

type Repository interface {
	Create(ctx context.Context, id uuid.UUID, taskType string, owner *uuid.UUID, payload []byte) (Job, error)
	Get(ctx context.Context, id uuid.UUID) (Job, error)
	List(ctx context.Context, f Filter, p pagination.Params) ([]Job, int64, error)
	MarkRunning(ctx context.Context, id uuid.UUID) (Job, error)
	UpdateProgress(ctx context.Context, id uuid.UUID, progress int, message string) (Job, error)
	MarkSucceeded(ctx context.Context, id uuid.UUID, result []byte) (Job, error)
	MarkFailed(ctx context.Context, id uuid.UUID, status, errMsg string) (Job, error)
	DeleteOlderThan(ctx context.Context, t time.Time) (int64, error)
}

// Run is passed to a job handler.
type Run struct {
	Job      Job
	progress func(pct int, msg string)
}

// Decode unmarshals the job payload.
func (r *Run) Decode(dst any) error {
	if err := json.Unmarshal(r.Job.Payload, dst); err != nil {
		return fmt.Errorf("%w: bad payload: %w", queue.ErrSkipRetry, err)
	}
	return nil
}

// Progress reports progress (0-100) to the jobs table and SSE subscribers.
func (r *Run) Progress(pct int, msg string) { r.progress(pct, msg) }

// Func does the work and returns a JSON-serialisable result.
type Func func(ctx context.Context, run *Run) (any, error)

type Service struct {
	repo    Repository
	queue   queue.Queue
	reg     *queue.Registry
	ps      pubsub.PubSub
	metrics *metrics.Metrics
	opts    map[string][]queue.Option
}

func NewService(repo Repository, q queue.Queue, reg *queue.Registry, ps pubsub.PubSub, m *metrics.Metrics) *Service {
	s := &Service{repo: repo, queue: q, reg: reg, ps: ps, metrics: m, opts: map[string][]queue.Option{}}
	s.Register(TaskDemo, s.demo, queue.MaxRetry(3), queue.Timeout(2*time.Minute))
	reg.Register(TaskCleanup, func(ctx context.Context, _ []byte) error {
		_, err := repo.DeleteOlderThan(ctx, time.Now().Add(-7*24*time.Hour))
		return err
	})
	return s
}

func channel(id uuid.UUID) string { return "job:" + id.String() }

func (s *Service) publish(ctx context.Context, j Job) {
	b, err := json.Marshal(j)
	if err == nil {
		s.ps.Publish(ctx, channel(j.ID), b)
	}
}

type envelope struct {
	JobID uuid.UUID `json:"job_id"`
}

// Register binds a tracked handler to a task type. opts are the default
// queue options for this type (queue name, retries, timeout).
func (s *Service) Register(taskType string, h Func, opts ...queue.Option) {
	s.opts[taskType] = opts
	s.reg.Register(taskType, func(ctx context.Context, payload []byte) error {
		var env envelope
		if err := json.Unmarshal(payload, &env); err != nil {
			return fmt.Errorf("%w: bad envelope", queue.ErrSkipRetry)
		}
		return s.execute(ctx, taskType, env.JobID, h)
	})
}

func (s *Service) count(taskType, outcome string) {
	if s.metrics != nil {
		s.metrics.JobsTotal.WithLabelValues(taskType, outcome).Inc()
	}
}

func (s *Service) execute(ctx context.Context, taskType string, id uuid.UUID, h Func) error {
	// State updates must land even if the task context is already cancelled.
	bg := context.WithoutCancel(ctx)
	job, err := s.repo.MarkRunning(bg, id)
	if err != nil {
		if apperr.Is(err, "not_found") {
			return fmt.Errorf("%w: job %s is gone or already finished", queue.ErrSkipRetry, id)
		}
		return err
	}
	s.publish(bg, job)
	run := &Run{Job: job, progress: func(pct int, msg string) {
		pct = max(0, min(100, pct))
		if j, err := s.repo.UpdateProgress(bg, id, pct, msg); err == nil {
			s.publish(bg, j)
		}
	}}
	result, err := h(ctx, run)
	if err == nil {
		raw, merr := json.Marshal(result)
		if merr != nil {
			raw = []byte(`null`)
		}
		j, uerr := s.repo.MarkSucceeded(bg, id, raw)
		if uerr != nil {
			return uerr
		}
		s.publish(bg, j)
		s.count(taskType, "succeeded")
		return nil
	}
	status := StatusRetrying
	if queue.InfoFrom(ctx).Last() || errors.Is(err, queue.ErrSkipRetry) {
		status = StatusFailed
	}
	if j, uerr := s.repo.MarkFailed(bg, id, status, err.Error()); uerr == nil {
		s.publish(bg, j)
	} else {
		slog.Error("jobs: cannot record failure", "job_id", id.String(), "error", uerr.Error())
	}
	s.count(taskType, status)
	return err
}

// Enqueue creates the job row and schedules the task. When the queue is
// unavailable the job is marked failed and 503 queue_unavailable is returned.
func (s *Service) Enqueue(ctx context.Context, owner *uuid.UUID, taskType string, payload any, opts ...queue.Option) (Job, error) {
	if _, ok := s.opts[taskType]; !ok {
		return Job{}, fmt.Errorf("jobs: task type %q is not registered", taskType)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return Job{}, err
	}
	id := uuid.New()
	job, err := s.repo.Create(ctx, id, taskType, owner, raw)
	if err != nil {
		return Job{}, err
	}
	env, _ := json.Marshal(envelope{JobID: id})
	all := append([]queue.Option{queue.Key("job:" + id.String())}, s.opts[taskType]...)
	all = append(all, opts...)
	if _, err := s.queue.Enqueue(ctx, queue.Task{Type: taskType, Payload: env}, all...); err != nil {
		_, _ = s.repo.MarkFailed(context.WithoutCancel(ctx), id, StatusFailed, "queue unavailable")
		if errors.Is(err, queue.ErrUnavailable) {
			return Job{}, apperr.Unavailable("queue_unavailable", "background queue is unavailable, try again later").WithRetryAfter(5)
		}
		return Job{}, err
	}
	s.count(taskType, "enqueued")
	return job, nil
}

// Get returns a job the principal may see (own jobs or jobs:read:any).
func (s *Service) Get(ctx context.Context, p *reqctx.Principal, id uuid.UUID) (Job, error) {
	job, err := s.repo.Get(ctx, id)
	if err != nil {
		return Job{}, err
	}
	if p.Can(PermReadAny) || (job.OwnerID != nil && *job.OwnerID == p.UserID) {
		return job, nil
	}
	// Do not reveal that the job exists.
	return Job{}, apperr.NotFound("job")
}

func (s *Service) List(ctx context.Context, p *reqctx.Principal, f Filter, all bool, pg pagination.Params) ([]Job, int64, error) {
	if !all || !p.Can(PermReadAny) {
		f.OwnerID = &p.UserID
	}
	return s.repo.List(ctx, f, pg)
}

// Watch streams job updates until the job is terminal or ctx is done.
// It polls as a safety net in case a pub/sub message is lost.
func (s *Service) Watch(ctx context.Context, p *reqctx.Principal, id uuid.UUID, emit func(Job) error) error {
	ch, cancel := s.ps.Subscribe(channel(id))
	defer cancel()
	job, err := s.Get(ctx, p, id)
	if err != nil {
		return err
	}
	last := job.UpdatedAt
	if err := emit(job); err != nil || job.Terminal() {
		return err
	}
	poll := time.NewTicker(3 * time.Second)
	defer poll.Stop()
	for {
		var next Job
		select {
		case <-ctx.Done():
			return nil
		case msg := <-ch:
			if json.Unmarshal(msg, &next) != nil {
				continue
			}
		case <-poll.C:
			if next, err = s.repo.Get(ctx, id); err != nil {
				return nil
			}
		}
		if !next.UpdatedAt.After(last) {
			continue
		}
		last = next.UpdatedAt
		if err := emit(next); err != nil || next.Terminal() {
			return err
		}
	}
}

// StartDemo enqueues the demo job.
func (s *Service) StartDemo(ctx context.Context, p *reqctx.Principal, req DemoRequest) (Job, error) {
	return s.Enqueue(ctx, &p.UserID, TaskDemo, req)
}

func (s *Service) demo(ctx context.Context, run *Run) (any, error) {
	var req DemoRequest
	if err := run.Decode(&req); err != nil {
		return nil, err
	}
	if run.Job.Attempts <= req.FailTimes {
		return nil, fmt.Errorf("simulated failure %d of %d", run.Job.Attempts, req.FailTimes)
	}
	for i := 1; i <= req.Steps; i++ {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(req.StepMS) * time.Millisecond):
		}
		run.Progress(i*100/req.Steps, fmt.Sprintf("step %d of %d", i, req.Steps))
	}
	return map[string]any{"steps": req.Steps, "attempts": run.Job.Attempts}, nil
}
