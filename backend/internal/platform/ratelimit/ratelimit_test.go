package ratelimit

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestMemorySlidingWindow(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	m := NewMemory()
	m.SetClock(func() time.Time { return now })
	ctx := context.Background()

	for i := 0; i < 5; i++ {
		res, _ := m.Allow(ctx, "k", 5, time.Minute)
		if !res.Allowed || res.Remaining != 4-i {
			t.Fatalf("request %d: allowed=%v remaining=%d", i, res.Allowed, res.Remaining)
		}
	}
	res, _ := m.Allow(ctx, "k", 5, time.Minute)
	if res.Allowed || res.RetryAfter < time.Second || res.Limit != 5 {
		t.Fatalf("6th request must be rejected with Retry-After, got %+v", res)
	}
	// Other keys are independent.
	if res, _ := m.Allow(ctx, "other", 5, time.Minute); !res.Allowed {
		t.Fatal("other key must be allowed")
	}
	// Next window: the previous one still weighs in (sliding, not fixed).
	now = now.Add(time.Minute - time.Duration(now.Unix()%60)*time.Second + 6*time.Second) // 6s into next window
	allowed := 0
	for i := 0; i < 5; i++ {
		if res, _ := m.Allow(ctx, "k", 5, time.Minute); res.Allowed {
			allowed++
		}
	}
	if allowed == 0 || allowed == 5 {
		t.Fatalf("sliding window should allow some but not all right after rollover, got %d", allowed)
	}
	// Two windows later everything is forgotten.
	now = now.Add(3 * time.Minute)
	if res, _ := m.Allow(ctx, "k", 5, time.Minute); !res.Allowed || res.Remaining != 4 {
		t.Fatalf("limit must reset, got %+v", res)
	}
}

type failing struct{}

func (failing) Allow(context.Context, string, int, time.Duration) (Result, error) {
	return Result{}, errors.New("redis down")
}

func TestFallbackUsesSecondaryOnError(t *testing.T) {
	f := NewFallback(failing{}, NewMemory())
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if res, err := f.Allow(ctx, "k", 2, time.Minute); err != nil || !res.Allowed {
			t.Fatalf("fallback must allow: %+v %v", res, err)
		}
	}
	if res, _ := f.Allow(ctx, "k", 2, time.Minute); res.Allowed {
		t.Fatal("fallback limiter must still enforce the limit")
	}
}
