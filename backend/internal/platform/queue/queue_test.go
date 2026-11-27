package queue

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"boilerplate/internal/platform/lock"
)

func startMemory(t *testing.T, reg *Registry, concurrency int) *Memory {
	t.Helper()
	m := NewMemory(reg, concurrency, WithBackoff(func(int) time.Duration { return time.Millisecond }))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = m.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return m
}

func waitIdle(t *testing.T, m *Memory) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if m.Idle() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("queue did not drain")
}

func TestMemoryRetryThenSuccess(t *testing.T) {
	reg := NewRegistry()
	var calls atomic.Int32
	var lastInfo atomic.Value
	reg.Register("flaky", func(ctx context.Context, _ []byte) error {
		lastInfo.Store(InfoFrom(ctx))
		if calls.Add(1) < 3 {
			return errors.New("try again")
		}
		return nil
	})
	m := startMemory(t, reg, 2)
	if _, err := m.Enqueue(context.Background(), Task{Type: "flaky"}, MaxRetry(5)); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, m)
	if calls.Load() != 3 {
		t.Fatalf("calls = %d, want 3", calls.Load())
	}
	info := lastInfo.Load().(Info)
	if info.Retry != 2 || info.MaxRetry != 5 || info.Type != "flaky" {
		t.Fatalf("info = %+v", info)
	}
	if len(m.Dead()) != 0 {
		t.Fatal("no dead tasks expected")
	}
}

func TestMemoryDeadLetterAfterMaxRetry(t *testing.T) {
	reg := NewRegistry()
	var calls atomic.Int32
	reg.Register("bad", func(context.Context, []byte) error { calls.Add(1); return errors.New("always") })
	reg.Register("fatal", func(context.Context, []byte) error { calls.Add(1); return ErrSkipRetry })
	reg.Register("panics", func(context.Context, []byte) error { panic("boom") })
	m := startMemory(t, reg, 2)
	ctx := context.Background()
	_, _ = m.Enqueue(ctx, Task{Type: "bad", Payload: []byte("p")}, MaxRetry(2))
	waitIdle(t, m)
	if calls.Load() != 3 { // 1 + 2 retries
		t.Fatalf("calls = %d, want 3", calls.Load())
	}
	calls.Store(0)
	_, _ = m.Enqueue(ctx, Task{Type: "fatal"}, MaxRetry(5))
	_, _ = m.Enqueue(ctx, Task{Type: "unknown"}, MaxRetry(5))
	_, _ = m.Enqueue(ctx, Task{Type: "panics"}, MaxRetry(0))
	waitIdle(t, m)
	if calls.Load() != 1 {
		t.Fatalf("ErrSkipRetry must not be retried, calls = %d", calls.Load())
	}
	dead := m.Dead()
	if len(dead) != 4 || string(dead[0].Task.Payload) != "p" {
		t.Fatalf("dead = %+v", dead)
	}
}

func TestMemoryIdempotencyKey(t *testing.T) {
	reg := NewRegistry()
	var calls atomic.Int32
	reg.Register("once", func(context.Context, []byte) error { calls.Add(1); return nil })
	m := startMemory(t, reg, 2)
	ctx := context.Background()
	id, err := m.Enqueue(ctx, Task{Type: "once"}, Key("k1"))
	if err != nil || id != "k1" {
		t.Fatalf("id=%q err=%v", id, err)
	}
	if _, err := m.Enqueue(ctx, Task{Type: "once"}, Key("k1")); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("want ErrDuplicate, got %v", err)
	}
	waitIdle(t, m)
	// The key stays reserved after completion.
	if _, err := m.Enqueue(ctx, Task{Type: "once"}, Key("k1")); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("late duplicate must be rejected, got %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestMemoryDelayTimeoutAndPriority(t *testing.T) {
	reg := NewRegistry()
	var mu sync.Mutex
	var order []string
	gate := make(chan struct{})
	reg.Register("block", func(context.Context, []byte) error { <-gate; return nil })
	reg.Register("rec", func(_ context.Context, p []byte) error {
		mu.Lock()
		order = append(order, string(p))
		mu.Unlock()
		return nil
	})
	var timedOut atomic.Bool
	reg.Register("slow", func(ctx context.Context, _ []byte) error {
		<-ctx.Done()
		timedOut.Store(true)
		return ctx.Err()
	})
	m := startMemory(t, reg, 1)
	ctx := context.Background()
	_, _ = m.Enqueue(ctx, Task{Type: "block"})
	time.Sleep(10 * time.Millisecond) // the single worker is now busy
	_, _ = m.Enqueue(ctx, Task{Type: "rec", Payload: []byte("low")}, InQueue(Low))
	_, _ = m.Enqueue(ctx, Task{Type: "rec", Payload: []byte("default")})
	_, _ = m.Enqueue(ctx, Task{Type: "rec", Payload: []byte("critical")}, InQueue(Critical))
	if d := m.Depth(ctx); d[Low] != 1 || d[Critical] != 1 || d[Default] != 2 {
		t.Fatalf("depth = %v", d)
	}
	close(gate)
	waitIdle(t, m)
	if len(order) != 3 || order[0] != "critical" || order[1] != "default" || order[2] != "low" {
		t.Fatalf("order = %v", order)
	}

	start := time.Now()
	_, _ = m.Enqueue(ctx, Task{Type: "rec", Payload: []byte("delayed")}, Delay(60*time.Millisecond))
	waitIdle(t, m)
	if time.Since(start) < 50*time.Millisecond {
		t.Fatal("delayed task ran too early")
	}
	_, _ = m.Enqueue(ctx, Task{Type: "slow"}, Timeout(20*time.Millisecond), MaxRetry(0))
	waitIdle(t, m)
	if !timedOut.Load() {
		t.Fatal("task timeout was not enforced")
	}
}

type downQueue struct{}

func (downQueue) Enqueue(context.Context, Task, ...Option) (string, error) {
	return "", errors.New("redis down")
}
func (downQueue) Depth(context.Context) map[string]int { return nil }

func TestFallbackQueue(t *testing.T) {
	reg := NewRegistry()
	var ran atomic.Bool
	reg.Register("t", func(context.Context, []byte) error { ran.Store(true); return nil })
	local := startMemory(t, reg, 1)
	ctx := context.Background()

	var warned atomic.Bool
	f := &Fallback{Primary: downQueue{}, Local: local, OnFallback: func(error) { warned.Store(true) }}
	if _, err := f.Enqueue(ctx, Task{Type: "t"}); err != nil {
		t.Fatalf("local mode must fall back: %v", err)
	}
	waitIdle(t, local)
	if !ran.Load() || !warned.Load() {
		t.Fatal("task must run in-process and a warning must be raised")
	}
	prod := &Fallback{Primary: downQueue{}}
	if _, err := prod.Enqueue(ctx, Task{Type: "t"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("production must return ErrUnavailable, got %v", err)
	}
	none := &Fallback{}
	if _, err := none.Enqueue(ctx, Task{Type: "t"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("no backend must return ErrUnavailable, got %v", err)
	}
	if d := f.Depth(ctx); d[Default] != 0 {
		t.Fatalf("depth = %v", d)
	}
}

func TestSchedulerEnqueuesOncePerTickAcrossReplicas(t *testing.T) {
	reg := NewRegistry()
	var runs atomic.Int32
	reg.Register("tick", func(context.Context, []byte) error { runs.Add(1); return nil })
	m := startMemory(t, reg, 2)
	locker := lock.NewMemory() // shared between "replicas"
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		s := NewScheduler(m, locker)
		s.Add(Periodic{Name: "tick", Interval: 50 * time.Millisecond, Task: Task{Type: "tick"}})
		wg.Add(1)
		go func() { defer wg.Done(); s.Run(ctx) }()
	}
	time.Sleep(180 * time.Millisecond)
	cancel()
	wg.Wait()
	waitIdle(t, m)
	if n := runs.Load(); n < 2 || n > 4 {
		t.Fatalf("3 replicas over ~3 ticks must run the task ~3 times, got %d", n)
	}
}

func TestBackoffIsCapped(t *testing.T) {
	if Backoff(0) != 2*time.Second || Backoff(1) != 4*time.Second {
		t.Fatalf("unexpected backoff: %v %v", Backoff(0), Backoff(1))
	}
	if Backoff(50) > 5*time.Minute {
		t.Fatal("backoff must be capped")
	}
}

func TestRegistryRejectsDuplicateHandlers(t *testing.T) {
	reg := NewRegistry()
	reg.Register("a", func(context.Context, []byte) error { return nil })
	defer func() {
		if recover() == nil {
			t.Fatal("duplicate registration must panic")
		}
	}()
	reg.Register("a", func(context.Context, []byte) error { return nil })
}
