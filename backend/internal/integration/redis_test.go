//go:build integration

package integration

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	"boilerplate/internal/platform/cache"
	"boilerplate/internal/platform/lock"
	"boilerplate/internal/platform/pubsub"
	"boilerplate/internal/platform/queue"
	"boilerplate/internal/platform/ratelimit"
	"boilerplate/internal/platform/redisx"
)

func fastBackoff(int) time.Duration { return 20 * time.Millisecond }

// startWorker runs an asynq worker on the shared Redis and stops it with the test.
func startWorker(t *testing.T, rc *redisx.Client, reg *queue.Registry) {
	t.Helper()
	w := queue.NewAsynqWorker(rc, reg, 4)
	w.SetBackoff(fastBackoff)
	w.SetScheduleInterval(200 * time.Millisecond)
	wctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { _ = w.Run(wctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func TestAsynqRetryThenSuccess(t *testing.T) {
	rc := newRedis(t)
	reg := queue.NewRegistry()
	typ := uniq("retry")
	var calls atomic.Int32
	var lastRetry atomic.Int32
	reg.Register(typ, func(ctx context.Context, _ []byte) error {
		info := queue.InfoFrom(ctx)
		lastRetry.Store(int32(info.Retry))
		if calls.Add(1) < 3 {
			return errors.New("transient")
		}
		return nil
	})
	startWorker(t, rc, reg)
	q := queue.NewAsynq(rc)
	if _, err := q.Enqueue(ctx, queue.Task{Type: typ}, queue.MaxRetry(5), queue.InQueue(queue.Critical)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "task to succeed after retries", func() bool { return calls.Load() == 3 })
	if lastRetry.Load() != 2 {
		t.Fatalf("handler must see its retry count: %d", lastRetry.Load())
	}
}

func TestAsynqDeadLetterAfterMaxRetry(t *testing.T) {
	rc := newRedis(t)
	reg := queue.NewRegistry()
	typ := uniq("dead")
	var calls atomic.Int32
	reg.Register(typ, func(context.Context, []byte) error { calls.Add(1); return errors.New("always fails") })
	startWorker(t, rc, reg)
	q := queue.NewAsynq(rc)
	before := q.DeadCount(queue.Low)
	if _, err := q.Enqueue(ctx, queue.Task{Type: typ}, queue.MaxRetry(2), queue.InQueue(queue.Low)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "task to reach dead-letter", func() bool { return q.DeadCount(queue.Low) == before+1 })
	if calls.Load() != 3 {
		t.Fatalf("1 attempt + 2 retries, got %d", calls.Load())
	}
}

func TestAsynqSkipRetryAndPanics(t *testing.T) {
	rc := newRedis(t)
	reg := queue.NewRegistry()
	fatal, boom := uniq("fatal"), uniq("panic")
	var fatalCalls, boomCalls atomic.Int32
	reg.Register(fatal, func(context.Context, []byte) error { fatalCalls.Add(1); return queue.ErrSkipRetry })
	reg.Register(boom, func(context.Context, []byte) error { boomCalls.Add(1); panic("kaboom") })
	startWorker(t, rc, reg)
	q := queue.NewAsynq(rc)
	before := q.DeadCount(queue.Default)
	_, _ = q.Enqueue(ctx, queue.Task{Type: fatal}, queue.MaxRetry(5))
	_, _ = q.Enqueue(ctx, queue.Task{Type: boom}, queue.MaxRetry(1))
	eventually(t, "both tasks in dead-letter", func() bool { return q.DeadCount(queue.Default) >= before+2 })
	if fatalCalls.Load() != 1 {
		t.Fatalf("ErrSkipRetry must not be retried: %d", fatalCalls.Load())
	}
	if boomCalls.Load() != 2 {
		t.Fatalf("a panic is a failure that is retried: %d", boomCalls.Load())
	}
}

func TestAsynqIdempotencyDelayAndPriorities(t *testing.T) {
	rc := newRedis(t)
	reg := queue.NewRegistry()
	typ := uniq("idem")
	var calls atomic.Int32
	reg.Register(typ, func(context.Context, []byte) error { calls.Add(1); return nil })
	q := queue.NewAsynq(rc)

	key := uniq("key")
	if _, err := q.Enqueue(ctx, queue.Task{Type: typ}, queue.Key(key)); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Enqueue(ctx, queue.Task{Type: typ}, queue.Key(key)); !errors.Is(err, queue.ErrDuplicate) {
		t.Fatalf("pending duplicate: %v", err)
	}
	startWorker(t, rc, reg)
	eventually(t, "first run", func() bool { return calls.Load() == 1 })
	time.Sleep(200 * time.Millisecond)
	if _, err := q.Enqueue(ctx, queue.Task{Type: typ}, queue.Key(key)); !errors.Is(err, queue.ErrDuplicate) {
		t.Fatalf("the key must stay reserved after completion (retention): %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d", calls.Load())
	}

	start := time.Now()
	if _, err := q.Enqueue(ctx, queue.Task{Type: typ}, queue.Delay(1500*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "delayed run", func() bool { return calls.Load() == 2 })
	// asynq stores the run time with one-second resolution, so a delay can fire up to ~1s early.
	if time.Since(start) < 400*time.Millisecond {
		t.Fatalf("delayed task ran too early, after %s", time.Since(start))
	}
}

func TestSchedulerRunsOncePerTickAcrossReplicas(t *testing.T) {
	rc := newRedis(t)
	reg := queue.NewRegistry()
	typ := uniq("periodic")
	var runs atomic.Int32
	reg.Register(typ, func(context.Context, []byte) error { runs.Add(1); return nil })
	startWorker(t, rc, reg)
	q := queue.NewAsynq(rc)
	locker := lock.NewRedis(rc)
	sctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ { // three API replicas, each with its own scheduler
		s := queue.NewScheduler(q, locker)
		s.Add(queue.Periodic{Name: typ, Interval: time.Second, Task: queue.Task{Type: typ}})
		wg.Add(1)
		go func() { defer wg.Done(); s.Run(sctx) }()
	}
	time.Sleep(3500 * time.Millisecond)
	cancel()
	wg.Wait()
	time.Sleep(300 * time.Millisecond)
	if n := runs.Load(); n < 2 || n > 4 {
		t.Fatalf("3 replicas over 3 ticks must run the task ~3 times, got %d", n)
	}
}

func TestRedisLocks(t *testing.T) {
	rc := newRedis(t)
	locker := lock.NewRedis(rc)
	key := uniq("lock")
	l1, err := locker.Acquire(ctx, key, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := locker.Acquire(ctx, key, time.Minute); !errors.Is(err, lock.ErrNotAcquired) {
		t.Fatalf("%v", err)
	}
	if err := l1.Extend(ctx, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := l1.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if err := l1.Release(ctx); !errors.Is(err, lock.ErrNotHeld) {
		t.Fatalf("release is owner-checked: %v", err)
	}

	// Expiry: a stale owner cannot release or extend the new owner's lock.
	short := uniq("short")
	old, err := locker.Acquire(ctx, short, 150*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	// Expiry is measured by Redis' own clock, which can lag the host's inside a busy VM: wait, do not guess.
	var fresh lock.Lock
	eventually(t, "the expired lock to become free", func() bool {
		fresh, err = locker.Acquire(ctx, short, time.Minute)
		return err == nil
	})
	if err := old.Release(ctx); !errors.Is(err, lock.ErrNotHeld) {
		t.Fatalf("stale owner released a foreign lock: %v", err)
	}
	if err := old.Extend(ctx, time.Minute); !errors.Is(err, lock.ErrNotHeld) {
		t.Fatalf("stale owner extended a foreign lock: %v", err)
	}
	_ = fresh.Release(ctx)

	// Contention across independent clients (separate "replicas").
	rc2, _ := redisx.New(redisURL)
	defer rc2.Close()
	lockers := []lock.Locker{lock.NewRedis(rc), lock.NewRedis(rc2)}
	shared := uniq("crit")
	var inside, maxInside, done atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				err := lock.With(ctx, lockers[i%2], shared, 2*time.Second, func(context.Context) error {
					n := inside.Add(1)
					for {
						m := maxInside.Load()
						if n <= m || maxInside.CompareAndSwap(m, n) {
							break
						}
					}
					time.Sleep(5 * time.Millisecond)
					inside.Add(-1)
					done.Add(1)
					return nil
				})
				if err == nil {
					return
				}
				time.Sleep(2 * time.Millisecond)
			}
		}()
	}
	wg.Wait()
	if done.Load() != 16 || maxInside.Load() != 1 {
		t.Fatalf("done=%d max concurrent=%d", done.Load(), maxInside.Load())
	}
}

func TestRedisRateLimiterAndCache(t *testing.T) {
	rc := newRedis(t)
	rl := ratelimit.NewRedis(rc)
	key := uniq("rl")
	for i := 0; i < 5; i++ {
		res, err := rl.Allow(ctx, key, 5, time.Minute)
		if err != nil || !res.Allowed || res.Remaining != 4-i {
			t.Fatalf("request %d: %+v %v", i, res, err)
		}
	}
	res, _ := rl.Allow(ctx, key, 5, time.Minute)
	if res.Allowed || res.RetryAfter < time.Second {
		t.Fatalf("%+v", res)
	}
	// The limit is shared by every replica using the same Redis.
	rc2, _ := redisx.New(redisURL)
	defer rc2.Close()
	if res, _ := ratelimit.NewRedis(rc2).Allow(ctx, key, 5, time.Minute); res.Allowed {
		t.Fatal("limit must be shared across replicas")
	}
	// Concurrent callers never exceed the limit.
	cKey := uniq("race")
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r, err := rl.Allow(ctx, cKey, 10, time.Minute); err == nil && r.Allowed {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if allowed.Load() != 10 {
		t.Fatalf("%d of 50 concurrent requests allowed, want exactly 10", allowed.Load())
	}

	c := cache.NewRedis(rc)
	c.Set(ctx, "k:"+key, []byte("v"), time.Minute)
	if v, ok := c.Get(ctx, "k:"+key); !ok || string(v) != "v" {
		t.Fatal("cache roundtrip")
	}
	c.Delete(ctx, "k:"+key)
	if _, ok := c.Get(ctx, "k:"+key); ok {
		t.Fatal("cache delete")
	}
}

func TestPubSubAcrossReplicas(t *testing.T) {
	rc := newRedis(t)
	rc2, _ := redisx.New(redisURL)
	defer rc2.Close()
	h1, h2 := pubsub.NewHub(rc), pubsub.NewHub(rc2)
	bctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go h1.Run(bctx)
	go h2.Run(bctx)
	ch := uniq("chan")
	sub, unsub := h2.Subscribe(ch)
	defer unsub()
	time.Sleep(300 * time.Millisecond) // bridge subscription is established
	h1.Publish(ctx, ch, []byte("hello from replica 1"))
	select {
	case msg := <-sub:
		if string(msg) != "hello from replica 1" {
			t.Fatalf("%s", msg)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("event did not cross replicas")
	}
}

// ---- degraded mode: Redis is stopped ----

func TestRedisOutageDegradesInsteadOfFailing(t *testing.T) {
	container, err := tcredis.Run(ctx, "redis:7-alpine")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(container) })
	url, _ := container.ConnectionString(ctx)
	rc, err := redisx.New(url)
	if err != nil || !rc.Up() {
		t.Fatalf("redis must start up: %v", err)
	}
	defer rc.Close()

	limiter := ratelimit.NewFallback(ratelimit.NewRedis(rc), ratelimit.NewMemory())
	redisCache := cache.NewRedis(rc)
	prodLocks := &lock.Fallback{Primary: lock.NewRedis(rc)}
	localLocks := &lock.Fallback{Primary: lock.NewRedis(rc), Local: lock.NewMemory()}
	reg := queue.NewRegistry()
	var ran atomic.Int32
	reg.Register("t", func(context.Context, []byte) error { ran.Add(1); return nil })
	mem := queue.NewMemory(reg, 1)
	mctx, mcancel := context.WithCancel(ctx)
	go func() { _ = mem.Run(mctx) }()
	defer mcancel()
	prodQueue := &queue.Fallback{Primary: queue.NewAsynq(rc)}
	localQueue := &queue.Fallback{Primary: queue.NewAsynq(rc), Local: mem}

	redisCache.Set(ctx, "k", []byte("v"), time.Minute)
	if _, ok := redisCache.Get(ctx, "k"); !ok {
		t.Fatal("precondition: cache works while Redis is up")
	}

	if err := container.Stop(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Rate limiter keeps enforcing, in memory.
	for i := 0; i < 3; i++ {
		if res, err := limiter.Allow(ctx, "k", 3, time.Minute); err != nil || !res.Allowed {
			t.Fatalf("limiter must fall back to memory: %+v %v", res, err)
		}
	}
	if res, _ := limiter.Allow(ctx, "k", 3, time.Minute); res.Allowed {
		t.Fatal("the in-memory fallback must still enforce the limit")
	}
	if rc.Up() {
		t.Fatal("the first failure must flip the availability flag so later calls do not wait for timeouts")
	}
	// Cache misses instead of erroring.
	if _, ok := redisCache.Get(ctx, "k"); ok {
		t.Fatal("cache must miss while Redis is down")
	}
	redisCache.Set(ctx, "k2", []byte("v"), time.Minute) // must not panic or block

	// Locks: local mode degrades to in-process, production reports the outage.
	if l, err := localLocks.Acquire(ctx, "x", time.Minute); err != nil {
		t.Fatalf("local mode: %v", err)
	} else {
		_ = l.Release(ctx)
	}
	if _, err := prodLocks.Acquire(ctx, "x", time.Minute); err == nil || errors.Is(err, lock.ErrNotAcquired) {
		t.Fatalf("production must surface the outage instead of faking a lock: %v", err)
	}

	// Queue: local mode runs the task in-process, production answers ErrUnavailable (→ 503 queue_unavailable).
	if _, err := localQueue.Enqueue(ctx, queue.Task{Type: "t"}); err != nil {
		t.Fatalf("local queue: %v", err)
	}
	eventually(t, "in-process task", func() bool { return ran.Load() == 1 })
	if _, err := prodQueue.Enqueue(ctx, queue.Task{Type: "t"}); !errors.Is(err, queue.ErrUnavailable) {
		t.Fatalf("production queue: %v", err)
	}
}
