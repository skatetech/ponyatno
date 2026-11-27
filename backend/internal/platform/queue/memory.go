package queue

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

// DeadTask is a task that exhausted its retries.
type DeadTask struct {
	ID    string
	Task  Task
	Error string
}

type memTask struct {
	id    string
	task  Task
	opts  Options
	retry int
}

// Memory is an in-process Queue + Worker with the same semantics as the Redis
// backend: priorities, retry with backoff, dead-letter, timeout, idempotency
// keys and delayed tasks. It is used in tests and in local mode without Redis.
type Memory struct {
	reg         *Registry
	concurrency int
	backoff     func(retry int) time.Duration
	keyTTL      time.Duration

	chans map[string]chan *memTask
	wake  chan struct{}

	mu      sync.Mutex
	keys    map[string]time.Time
	dead    []DeadTask
	pending map[string]int

	inflight atomic.Int64
	started  atomic.Bool
	closed   atomic.Bool
}

type MemoryOption func(*Memory)

func WithBackoff(fn func(retry int) time.Duration) MemoryOption {
	return func(m *Memory) { m.backoff = fn }
}

func NewMemory(reg *Registry, concurrency int, opts ...MemoryOption) *Memory {
	if concurrency <= 0 {
		concurrency = 4
	}
	m := &Memory{
		reg: reg, concurrency: concurrency, backoff: Backoff, keyTTL: 24 * time.Hour,
		chans:   map[string]chan *memTask{},
		wake:    make(chan struct{}, 1),
		keys:    map[string]time.Time{},
		pending: map[string]int{},
	}
	for q := range Priorities {
		m.chans[q] = make(chan *memTask, 10000)
	}
	for _, o := range opts {
		o(m)
	}
	return m
}

func (m *Memory) Enqueue(_ context.Context, task Task, opts ...Option) (string, error) {
	if m.closed.Load() {
		return "", ErrUnavailable
	}
	o := buildOptions(opts)
	id := uuid.NewString()
	m.mu.Lock()
	if o.Key != "" {
		now := time.Now()
		if exp, ok := m.keys[o.Key]; ok && now.Before(exp) {
			m.mu.Unlock()
			return "", ErrDuplicate
		}
		m.keys[o.Key] = now.Add(m.keyTTL)
		id = o.Key
	}
	m.pending[o.Queue]++
	m.mu.Unlock()

	t := &memTask{id: id, task: task, opts: o}
	if o.Delay > 0 {
		time.AfterFunc(o.Delay, func() { m.push(t) })
	} else {
		m.push(t)
	}
	return id, nil
}

func (m *Memory) push(t *memTask) {
	select {
	case m.chans[t.opts.Queue] <- t:
	default:
		m.kill(t, errors.New("queue is full"))
		return
	}
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Memory) Depth(context.Context) map[string]int {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]int{}
	for q := range Priorities {
		out[q] = m.pending[q]
	}
	return out
}

// Dead returns the dead-letter list.
func (m *Memory) Dead() []DeadTask {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]DeadTask(nil), m.dead...)
}

// Run starts the workers and blocks until ctx is cancelled and in-flight tasks finish.
func (m *Memory) Run(ctx context.Context) error {
	if !m.started.CompareAndSwap(false, true) {
		return errors.New("queue: memory worker already running")
	}
	var wg sync.WaitGroup
	for i := 0; i < m.concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				t := m.next(ctx)
				if t == nil {
					return
				}
				m.process(ctx, t)
			}
		}()
	}
	wg.Wait()
	m.closed.Store(true)
	return nil
}

// next picks the highest-priority waiting task, blocking until one arrives.
func (m *Memory) next(ctx context.Context) *memTask {
	for {
		for _, q := range []string{Critical, Default, Low} {
			select {
			case t := <-m.chans[q]:
				return t
			default:
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case t := <-m.chans[Critical]:
			return t
		case t := <-m.chans[Default]:
			return t
		case t := <-m.chans[Low]:
			return t
		}
	}
}

func (m *Memory) process(parent context.Context, t *memTask) {
	m.inflight.Add(1)
	defer m.inflight.Add(-1)
	// Tasks finish even during shutdown; only the timeout bounds them.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), t.opts.Timeout)
	defer cancel()
	ctx = WithInfo(ctx, Info{ID: t.id, Type: t.task.Type, Queue: t.opts.Queue, Retry: t.retry, MaxRetry: t.opts.MaxRetry})

	err := m.reg.Dispatch(ctx, t.task.Type, t.task.Payload)
	if err == nil {
		m.done(t)
		return
	}
	if errors.Is(err, ErrSkipRetry) || t.retry >= t.opts.MaxRetry {
		m.kill(t, err)
		return
	}
	slog.Warn("task failed, will retry", "type", t.task.Type, "id", t.id, "retry", t.retry, "error", err.Error())
	next := &memTask{id: t.id, task: t.task, opts: t.opts, retry: t.retry + 1}
	time.AfterFunc(m.backoff(t.retry), func() { m.push(next) })
}

func (m *Memory) done(t *memTask) {
	m.mu.Lock()
	m.pending[t.opts.Queue]--
	m.mu.Unlock()
}

func (m *Memory) kill(t *memTask, err error) {
	slog.Error("task moved to dead-letter", "type", t.task.Type, "id", t.id, "error", err.Error())
	m.mu.Lock()
	m.pending[t.opts.Queue]--
	m.dead = append(m.dead, DeadTask{ID: t.id, Task: t.task, Error: err.Error()})
	if len(m.dead) > 1000 {
		m.dead = m.dead[len(m.dead)-1000:]
	}
	m.mu.Unlock()
}

// Idle reports whether nothing is queued or running (tests).
func (m *Memory) Idle() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, n := range m.pending {
		if n > 0 {
			return false
		}
	}
	return m.inflight.Load() == 0
}
