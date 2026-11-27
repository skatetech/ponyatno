package lock

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMemoryLockExclusion(t *testing.T) {
	m := NewMemory()
	ctx := context.Background()
	l1, err := m.Acquire(ctx, "a", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Acquire(ctx, "a", time.Minute); !errors.Is(err, ErrNotAcquired) {
		t.Fatalf("second acquire must fail, got %v", err)
	}
	if err := l1.Extend(ctx, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := l1.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if err := l1.Release(ctx); !errors.Is(err, ErrNotHeld) {
		t.Fatalf("double release must report ErrNotHeld, got %v", err)
	}
	if _, err := m.Acquire(ctx, "a", time.Minute); err != nil {
		t.Fatalf("lock must be free after release: %v", err)
	}
}

func TestMemoryLockExpiresAndOwnerToken(t *testing.T) {
	now := time.Now()
	m := NewMemory()
	m.clock = func() time.Time { return now }
	ctx := context.Background()
	old, _ := m.Acquire(ctx, "a", time.Second)
	now = now.Add(2 * time.Second)
	fresh, err := m.Acquire(ctx, "a", time.Minute)
	if err != nil {
		t.Fatalf("expired lock must be acquirable: %v", err)
	}
	// The previous owner must not be able to release or extend the new owner's lock.
	if err := old.Release(ctx); !errors.Is(err, ErrNotHeld) {
		t.Fatalf("stale owner released a foreign lock: %v", err)
	}
	if err := old.Extend(ctx, time.Minute); !errors.Is(err, ErrNotHeld) {
		t.Fatalf("stale owner extended a foreign lock: %v", err)
	}
	if err := fresh.Release(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestWithRunsExclusivelyUnderContention(t *testing.T) {
	m := NewMemory()
	var inside, maxInside, ran atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				err := With(context.Background(), m, "job", time.Second, func(context.Context) error {
					n := inside.Add(1)
					if n > maxInside.Load() {
						maxInside.Store(n)
					}
					time.Sleep(time.Millisecond)
					inside.Add(-1)
					ran.Add(1)
					return nil
				})
				if err == nil {
					return
				}
				time.Sleep(time.Millisecond)
			}
		}()
	}
	wg.Wait()
	if ran.Load() != 20 || maxInside.Load() != 1 {
		t.Fatalf("ran=%d max concurrent=%d", ran.Load(), maxInside.Load())
	}
}

type broken struct{}

func (broken) Acquire(context.Context, string, time.Duration) (Lock, error) {
	return nil, errors.New("redis down")
}

func TestFallback(t *testing.T) {
	ctx := context.Background()
	local := &Fallback{Primary: broken{}, Local: NewMemory()}
	if _, err := local.Acquire(ctx, "a", time.Minute); err != nil {
		t.Fatalf("local mode must fall back to in-process locks: %v", err)
	}
	prod := &Fallback{Primary: broken{}}
	if _, err := prod.Acquire(ctx, "a", time.Minute); err == nil {
		t.Fatal("production must surface the lock failure instead of pretending")
	}
	// ErrNotAcquired from the primary is a real answer, not a failure.
	held := NewMemory()
	_, _ = held.Acquire(ctx, "a", time.Minute)
	f := &Fallback{Primary: held, Local: NewMemory()}
	if _, err := f.Acquire(ctx, "a", time.Minute); !errors.Is(err, ErrNotAcquired) {
		t.Fatalf("must not fall back when the lock is simply held: %v", err)
	}
}
