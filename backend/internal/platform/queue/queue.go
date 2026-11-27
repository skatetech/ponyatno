// Package queue is the background task abstraction: an Enqueue interface, a
// handler registry, an asynq (Redis) backend and an in-memory backend.
package queue

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	Critical = "critical"
	Default  = "default"
	Low      = "low"
)

// Priorities are the relative weights of the queues.
var Priorities = map[string]int{Critical: 6, Default: 3, Low: 1}

var (
	// ErrDuplicate is returned when a task with the same idempotency key already exists.
	ErrDuplicate = errors.New("queue: duplicate task")
	// ErrUnavailable is returned when no backend can accept the task.
	ErrUnavailable = errors.New("queue: unavailable")
	// ErrSkipRetry wraps handler errors that must go straight to dead-letter.
	ErrSkipRetry = errors.New("queue: skip retry")
)

type Task struct {
	Type    string
	Payload []byte
}

type Options struct {
	Queue    string
	MaxRetry int
	Timeout  time.Duration
	Delay    time.Duration
	Key      string // idempotency key; empty = no deduplication
}

type Option func(*Options)

func InQueue(name string) Option     { return func(o *Options) { o.Queue = name } }
func MaxRetry(n int) Option          { return func(o *Options) { o.MaxRetry = n } }
func Timeout(d time.Duration) Option { return func(o *Options) { o.Timeout = d } }
func Delay(d time.Duration) Option   { return func(o *Options) { o.Delay = d } }
func Key(k string) Option            { return func(o *Options) { o.Key = k } }

func buildOptions(opts []Option) Options {
	o := Options{Queue: Default, MaxRetry: 5, Timeout: 5 * time.Minute}
	for _, fn := range opts {
		fn(&o)
	}
	if _, ok := Priorities[o.Queue]; !ok {
		o.Queue = Default
	}
	return o
}

type Queue interface {
	// Enqueue schedules a task and returns its id.
	Enqueue(ctx context.Context, task Task, opts ...Option) (string, error)
	// Depth returns the number of waiting tasks per queue.
	Depth(ctx context.Context) map[string]int
}

// Info describes the delivery a handler is processing.
type Info struct {
	ID       string
	Type     string
	Queue    string
	Retry    int // how many times the task has been retried so far
	MaxRetry int
}

// Last reports whether a failure now is final (goes to dead-letter).
func (i Info) Last() bool { return i.Retry >= i.MaxRetry }

type infoKey struct{}

func WithInfo(ctx context.Context, i Info) context.Context {
	return context.WithValue(ctx, infoKey{}, i)
}

func InfoFrom(ctx context.Context) Info {
	i, _ := ctx.Value(infoKey{}).(Info)
	return i
}

type HandlerFunc func(ctx context.Context, payload []byte) error

// Registry maps task types to handlers. Both backends dispatch through it.
type Registry struct {
	mu       sync.RWMutex
	handlers map[string]HandlerFunc
}

func NewRegistry() *Registry { return &Registry{handlers: map[string]HandlerFunc{}} }

func (r *Registry) Register(taskType string, h HandlerFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.handlers[taskType]; dup {
		panic("queue: handler already registered for " + taskType)
	}
	r.handlers[taskType] = h
}

func (r *Registry) Types() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.handlers))
	for t := range r.handlers {
		out = append(out, t)
	}
	return out
}

// Dispatch runs the handler, converting panics into errors.
func (r *Registry) Dispatch(ctx context.Context, taskType string, payload []byte) (err error) {
	r.mu.RLock()
	h, ok := r.handlers[taskType]
	r.mu.RUnlock()
	if !ok {
		return fmt.Errorf("%w: no handler for task type %q", ErrSkipRetry, taskType)
	}
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("task %s panicked: %v", taskType, rec)
		}
	}()
	return h(ctx, payload)
}

// Worker processes tasks until ctx is cancelled.
type Worker interface {
	Run(ctx context.Context) error
}

// Backoff is the default retry delay: 2s, 4s, 8s ... capped at 5 minutes.
func Backoff(retry int) time.Duration {
	d := time.Duration(1<<uint(min(retry+1, 9))) * time.Second
	if d > 5*time.Minute {
		d = 5 * time.Minute
	}
	return d
}

// Fallback enqueues to Primary and, when it fails and Local is set (local
// mode), to the in-process queue. In production Local is nil and the caller
// gets ErrUnavailable, which handlers map to 503 queue_unavailable.
type Fallback struct {
	Primary    Queue
	Local      Queue
	OnFallback func(err error)
}

func (f *Fallback) Enqueue(ctx context.Context, task Task, opts ...Option) (string, error) {
	var perr error
	if f.Primary != nil {
		id, err := f.Primary.Enqueue(ctx, task, opts...)
		if err == nil || errors.Is(err, ErrDuplicate) {
			return id, err
		}
		perr = err
	}
	if f.Local != nil {
		if f.OnFallback != nil && perr != nil {
			f.OnFallback(perr)
		}
		return f.Local.Enqueue(ctx, task, opts...)
	}
	if perr == nil {
		perr = errors.New("no queue backend configured")
	}
	return "", fmt.Errorf("%w: %w", ErrUnavailable, perr)
}

func (f *Fallback) Depth(ctx context.Context) map[string]int {
	out := map[string]int{Critical: 0, Default: 0, Low: 0}
	for _, q := range []Queue{f.Primary, f.Local} {
		if q == nil {
			continue
		}
		for k, v := range q.Depth(ctx) {
			out[k] += v
		}
	}
	return out
}
