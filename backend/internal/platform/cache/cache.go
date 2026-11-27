// Package cache is a fail-open cache: when Redis is down every Get is a miss.
package cache

import (
	"context"
	"sync"
	"time"

	"boilerplate/internal/platform/redisx"
)

type Cache interface {
	Get(ctx context.Context, key string) ([]byte, bool)
	Set(ctx context.Context, key string, val []byte, ttl time.Duration)
	Delete(ctx context.Context, keys ...string)
}

// Redis implements Cache. Errors are swallowed on purpose: a cache must never
// fail a request, and the availability flag makes the degraded path instant.
type Redis struct{ c *redisx.Client }

func NewRedis(c *redisx.Client) *Redis { return &Redis{c: c} }

func (r *Redis) Get(ctx context.Context, key string) ([]byte, bool) {
	if !r.c.Up() {
		return nil, false
	}
	b, err := r.c.RDB.Get(ctx, key).Bytes()
	if err != nil {
		return nil, false
	}
	return b, true
}

func (r *Redis) Set(ctx context.Context, key string, val []byte, ttl time.Duration) {
	if r.c.Up() {
		_ = r.c.RDB.Set(ctx, key, val, ttl).Err()
	}
}

func (r *Redis) Delete(ctx context.Context, keys ...string) {
	if r.c.Up() && len(keys) > 0 {
		_ = r.c.RDB.Del(ctx, keys...).Err()
	}
}

// Memory is an in-process cache for tests and tiny per-replica caches.
type Memory struct {
	mu   sync.Mutex
	data map[string]entry
	now  func() time.Time
}

type entry struct {
	val []byte
	exp time.Time
}

func NewMemory() *Memory { return &Memory{data: map[string]entry{}, now: time.Now} }

func (m *Memory) Get(_ context.Context, key string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.data[key]
	if !ok {
		return nil, false
	}
	if !e.exp.IsZero() && m.now().After(e.exp) {
		delete(m.data, key)
		return nil, false
	}
	return e.val, true
}

func (m *Memory) Set(_ context.Context, key string, val []byte, ttl time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.data) > 10000 { // crude bound; good enough for a per-replica cache
		m.data = map[string]entry{}
	}
	e := entry{val: val}
	if ttl > 0 {
		e.exp = m.now().Add(ttl)
	}
	m.data[key] = e
}

func (m *Memory) Delete(_ context.Context, keys ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range keys {
		delete(m.data, k)
	}
}

// Clear drops every entry.
func (m *Memory) Clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data = map[string]entry{}
}

// Fallback uses Redis while it is up and an in-process cache otherwise. Use it
// for state that must keep working without Redis (e.g. login throttling).
type Fallback struct {
	Up      func() bool
	Primary Cache
	Local   Cache
}

func (f *Fallback) pick() Cache {
	if f.Up() {
		return f.Primary
	}
	return f.Local
}

func (f *Fallback) Get(ctx context.Context, key string) ([]byte, bool) {
	return f.pick().Get(ctx, key)
}

func (f *Fallback) Set(ctx context.Context, key string, val []byte, ttl time.Duration) {
	f.pick().Set(ctx, key, val, ttl)
}

func (f *Fallback) Delete(ctx context.Context, keys ...string) {
	f.Primary.Delete(ctx, keys...)
	f.Local.Delete(ctx, keys...)
}
