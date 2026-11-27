// Package lock provides distributed locks (Redis SET NX + owner token) with an
// in-process implementation for tests and local mode.
package lock

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"boilerplate/internal/platform/redisx"
)

var (
	ErrNotAcquired = errors.New("lock: not acquired")
	ErrNotHeld     = errors.New("lock: not held")
)

type Lock interface {
	// Release frees the lock only if we still own it.
	Release(ctx context.Context) error
	// Extend prolongs the TTL for long operations.
	Extend(ctx context.Context, ttl time.Duration) error
}

type Locker interface {
	// Acquire tries once and returns ErrNotAcquired when someone else holds the lock.
	Acquire(ctx context.Context, key string, ttl time.Duration) (Lock, error)
}

func token() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// With runs fn under the lock and keeps extending it until fn returns.
// The context passed to fn is cancelled if the lock is lost.
func With(ctx context.Context, l Locker, key string, ttl time.Duration, fn func(ctx context.Context) error) error {
	lk, err := l.Acquire(ctx, key, ttl)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(ttl / 3)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := lk.Extend(ctx, ttl); err != nil && ctx.Err() == nil {
					cancel() // lost the lock: stop the work
					return
				}
			}
		}
	}()
	err = fn(ctx)
	cancel()
	<-done
	rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer rcancel()
	_ = lk.Release(rctx)
	return err
}

// ---- Redis ----

var (
	releaseScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('DEL', KEYS[1]) end
return 0`)
	extendScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('PEXPIRE', KEYS[1], ARGV[2]) end
return 0`)
)

type Redis struct{ c *redisx.Client }

func NewRedis(c *redisx.Client) *Redis { return &Redis{c: c} }

type redisLock struct {
	c     *redisx.Client
	key   string
	token string
}

func (r *Redis) Acquire(ctx context.Context, key string, ttl time.Duration) (Lock, error) {
	if !r.c.Up() {
		return nil, redisx.ErrUnavailable
	}
	l := &redisLock{c: r.c, key: "lock:" + key, token: token()}
	err := r.c.RDB.SetArgs(ctx, l.key, l.token, redis.SetArgs{Mode: "NX", TTL: ttl}).Err()
	if errors.Is(err, redis.Nil) {
		return nil, ErrNotAcquired
	}
	if err != nil {
		r.c.MarkDown()
		return nil, err
	}
	return l, nil
}

func (l *redisLock) Release(ctx context.Context) error {
	n, err := releaseScript.Run(ctx, l.c.RDB, []string{l.key}, l.token).Int()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotHeld
	}
	return nil
}

func (l *redisLock) Extend(ctx context.Context, ttl time.Duration) error {
	n, err := extendScript.Run(ctx, l.c.RDB, []string{l.key}, l.token, ttl.Milliseconds()).Int()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotHeld
	}
	return nil
}

// ---- Memory ----

type Memory struct {
	mu    sync.Mutex
	held  map[string]memEntry
	clock func() time.Time
}

type memEntry struct {
	token string
	exp   time.Time
}

func NewMemory() *Memory { return &Memory{held: map[string]memEntry{}, clock: time.Now} }

type memLock struct {
	m     *Memory
	key   string
	token string
}

func (m *Memory) Acquire(_ context.Context, key string, ttl time.Duration) (Lock, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.held[key]; ok && m.clock().Before(e.exp) {
		return nil, ErrNotAcquired
	}
	l := &memLock{m: m, key: key, token: token()}
	m.held[key] = memEntry{token: l.token, exp: m.clock().Add(ttl)}
	return l, nil
}

func (l *memLock) Release(context.Context) error {
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	if e, ok := l.m.held[l.key]; !ok || e.token != l.token {
		return ErrNotHeld
	}
	delete(l.m.held, l.key)
	return nil
}

func (l *memLock) Extend(_ context.Context, ttl time.Duration) error {
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	e, ok := l.m.held[l.key]
	if !ok || e.token != l.token || l.m.clock().After(e.exp) {
		return ErrNotHeld
	}
	e.exp = l.m.clock().Add(ttl)
	l.m.held[l.key] = e
	return nil
}

// ---- Fallback ----

// Fallback uses Redis locks and, only when Local is set (local mode with a
// single process), falls back to in-process locks if Redis is unavailable.
// In production a Redis outage surfaces as an error: an in-process lock would
// silently stop excluding other replicas.
type Fallback struct {
	Primary Locker
	Local   Locker // nil in production
}

func (f *Fallback) Acquire(ctx context.Context, key string, ttl time.Duration) (Lock, error) {
	l, err := f.Primary.Acquire(ctx, key, ttl)
	if err == nil || errors.Is(err, ErrNotAcquired) {
		return l, err
	}
	if f.Local != nil {
		return f.Local.Acquire(ctx, key, ttl)
	}
	return nil, err
}
