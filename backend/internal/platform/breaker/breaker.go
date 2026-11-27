// Package breaker is a small circuit breaker for external services.
package breaker

import (
	"errors"
	"sync"
	"time"
)

var ErrOpen = errors.New("circuit breaker is open")

type State string

const (
	Closed   State = "closed"
	Open     State = "open"
	HalfOpen State = "half_open"
)

type Breaker struct {
	mu        sync.Mutex
	threshold int
	cooldown  time.Duration
	failures  int
	openedAt  time.Time
	state     State
	probing   bool
	now       func() time.Time
	// IsFailure decides which errors count (e.g. client errors should not trip it).
	IsFailure func(error) bool
}

// New opens after `threshold` consecutive failures and probes again after cooldown.
func New(threshold int, cooldown time.Duration) *Breaker {
	return &Breaker{threshold: threshold, cooldown: cooldown, state: Closed, now: time.Now,
		IsFailure: func(err error) bool { return err != nil }}
}

func (b *Breaker) SetClock(now func() time.Time) { b.now = now }

func (b *Breaker) State() State {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.state == Open && b.now().Sub(b.openedAt) >= b.cooldown {
		return HalfOpen
	}
	return b.state
}

// Allow reserves a call slot; callers must report the outcome with Done.
func (b *Breaker) Allow() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch b.state {
	case Open:
		if b.now().Sub(b.openedAt) < b.cooldown {
			return ErrOpen
		}
		b.state = HalfOpen
		b.probing = true
		return nil
	case HalfOpen:
		if b.probing {
			return ErrOpen // one probe at a time
		}
		b.probing = true
	}
	return nil
}

func (b *Breaker) Done(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.IsFailure(err) {
		b.failures = 0
		b.state = Closed
		b.probing = false
		return
	}
	b.failures++
	if b.state == HalfOpen || b.failures >= b.threshold {
		b.state = Open
		b.openedAt = b.now()
	}
	b.probing = false
}

// Do runs fn through the breaker.
func (b *Breaker) Do(fn func() error) error {
	if err := b.Allow(); err != nil {
		return err
	}
	err := fn()
	b.Done(err)
	return err
}
