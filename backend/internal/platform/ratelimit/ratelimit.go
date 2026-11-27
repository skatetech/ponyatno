// Package ratelimit implements a sliding-window counter limiter with a Redis
// backend and an in-memory fallback.
package ratelimit

import (
	"context"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"boilerplate/internal/platform/redisx"
)

type Result struct {
	Allowed    bool
	Limit      int
	Remaining  int
	RetryAfter time.Duration // set when not allowed
}

type Limiter interface {
	Allow(ctx context.Context, key string, limit int, window time.Duration) (Result, error)
}

// The sliding window counter weights the previous fixed window by how much of
// it still overlaps the sliding window: est = prev*(1-elapsed/window) + cur.
func estimate(prev, cur int64, elapsed, window time.Duration) float64 {
	return float64(prev)*float64(window-elapsed)/float64(window) + float64(cur)
}

func result(allowed bool, limit int, est float64, elapsed, window time.Duration) Result {
	rem := limit - int(math.Ceil(est))
	if rem < 0 {
		rem = 0
	}
	r := Result{Allowed: allowed, Limit: limit, Remaining: rem}
	if !allowed {
		r.RetryAfter = window - elapsed
		if r.RetryAfter < time.Second {
			r.RetryAfter = time.Second
		}
	}
	return r
}

// ---- Redis ----

var slidingScript = redis.NewScript(`
local limit = tonumber(ARGV[1])
local window = tonumber(ARGV[2])
local elapsed = tonumber(ARGV[3])
local cur = tonumber(redis.call('GET', KEYS[1]) or '0')
local prev = tonumber(redis.call('GET', KEYS[2]) or '0')
local est = prev * (window - elapsed) / window + cur
if est >= limit then
  return {0, tostring(est)}
end
cur = redis.call('INCR', KEYS[1])
if cur == 1 then redis.call('PEXPIRE', KEYS[1], window * 2) end
return {1, tostring(est + 1)}
`)

type Redis struct {
	c   *redisx.Client
	now func() time.Time
}

func NewRedis(c *redisx.Client) *Redis { return &Redis{c: c, now: time.Now} }

func (r *Redis) Allow(ctx context.Context, key string, limit int, window time.Duration) (Result, error) {
	if !r.c.Up() {
		return Result{}, redisx.ErrUnavailable
	}
	nowMs := r.now().UnixMilli()
	wMs := window.Milliseconds()
	idx := nowMs / wMs
	elapsed := nowMs % wMs
	// {key} hash tag keeps both windows on one cluster slot.
	base := "rl:{" + key + "}:"
	keys := []string{base + strconv.FormatInt(idx, 10), base + strconv.FormatInt(idx-1, 10)}
	res, err := slidingScript.Run(ctx, r.c.RDB, keys, limit, wMs, elapsed).Slice()
	if err != nil {
		r.c.MarkDown()
		return Result{}, err
	}
	allowed, _ := res[0].(int64)
	estStr, _ := res[1].(string)
	est, _ := strconv.ParseFloat(estStr, 64)
	return result(allowed == 1, limit, est, time.Duration(elapsed)*time.Millisecond, window), nil
}

// ---- Memory ----

type bucket struct {
	idx       int64
	cur, prev int64
}

type Memory struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	now     func() time.Time
	lastGC  time.Time
}

func NewMemory() *Memory {
	return &Memory{buckets: map[string]*bucket{}, now: time.Now}
}

// SetClock overrides the time source (tests).
func (m *Memory) SetClock(now func() time.Time) { m.now = now }

func (m *Memory) Allow(_ context.Context, key string, limit int, window time.Duration) (Result, error) {
	now := m.now()
	wMs := window.Milliseconds()
	idx := now.UnixMilli() / wMs
	elapsed := time.Duration(now.UnixMilli()%wMs) * time.Millisecond

	m.mu.Lock()
	defer m.mu.Unlock()
	m.gc(now)
	k := key + "|" + strconv.FormatInt(wMs, 10)
	b := m.buckets[k]
	if b == nil {
		b = &bucket{idx: idx}
		m.buckets[k] = b
	}
	switch {
	case idx == b.idx+1:
		b.prev, b.cur, b.idx = b.cur, 0, idx
	case idx > b.idx+1:
		b.prev, b.cur, b.idx = 0, 0, idx
	}
	est := estimate(b.prev, b.cur, elapsed, window)
	if est >= float64(limit) {
		return result(false, limit, est, elapsed, window), nil
	}
	b.cur++
	return result(true, limit, est+1, elapsed, window), nil
}

// gc drops everything once in a while; counters are short-lived so losing
// them only makes the limiter briefly more permissive.
func (m *Memory) gc(now time.Time) {
	if len(m.buckets) < 50000 && now.Sub(m.lastGC) < 10*time.Minute {
		return
	}
	if m.lastGC.IsZero() {
		m.lastGC = now
		return
	}
	m.buckets = map[string]*bucket{}
	m.lastGC = now
}

// ---- Fallback ----

// Fallback uses primary and transparently switches to secondary on error.
type Fallback struct {
	Primary   Limiter
	Secondary Limiter
}

func NewFallback(primary, secondary Limiter) *Fallback {
	return &Fallback{Primary: primary, Secondary: secondary}
}

func (f *Fallback) Allow(ctx context.Context, key string, limit int, window time.Duration) (Result, error) {
	if res, err := f.Primary.Allow(ctx, key, limit, window); err == nil {
		return res, nil
	}
	return f.Secondary.Allow(ctx, key, limit, window)
}
