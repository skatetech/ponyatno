package breaker

import (
	"errors"
	"testing"
	"time"
)

func TestBreakerLifecycle(t *testing.T) {
	now := time.Now()
	b := New(3, 10*time.Second)
	b.SetClock(func() time.Time { return now })
	boom := errors.New("boom")

	for i := 0; i < 3; i++ {
		if err := b.Do(func() error { return boom }); !errors.Is(err, boom) {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	if b.State() != Open {
		t.Fatalf("state = %s, want open", b.State())
	}
	called := false
	if err := b.Do(func() error { called = true; return nil }); !errors.Is(err, ErrOpen) || called {
		t.Fatal("open breaker must reject without calling")
	}
	now = now.Add(11 * time.Second)
	if b.State() != HalfOpen {
		t.Fatalf("state = %s, want half_open", b.State())
	}
	// Failed probe re-opens immediately.
	_ = b.Do(func() error { return boom })
	if b.State() != Open {
		t.Fatal("failed probe must re-open")
	}
	now = now.Add(11 * time.Second)
	if err := b.Do(func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if b.State() != Closed {
		t.Fatal("successful probe must close")
	}
}

func TestBreakerIgnoresNonFailures(t *testing.T) {
	b := New(1, time.Minute)
	clientErr := errors.New("bad request")
	b.IsFailure = func(err error) bool { return err != nil && !errors.Is(err, clientErr) }
	_ = b.Do(func() error { return clientErr })
	if b.State() != Closed {
		t.Fatal("client errors must not trip the breaker")
	}
}

func TestHalfOpenAllowsSingleProbe(t *testing.T) {
	now := time.Now()
	b := New(1, time.Second)
	b.SetClock(func() time.Time { return now })
	_ = b.Do(func() error { return errors.New("x") })
	now = now.Add(2 * time.Second)
	if err := b.Allow(); err != nil {
		t.Fatal(err)
	}
	if err := b.Allow(); !errors.Is(err, ErrOpen) {
		t.Fatal("second concurrent probe must be rejected")
	}
	b.Done(nil)
	if err := b.Allow(); err != nil {
		t.Fatal("closed breaker must allow")
	}
}
