// Package redisx wraps the Redis client with a cheap availability flag so that
// callers can fall back immediately instead of waiting for a dial timeout.
package redisx

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

var ErrUnavailable = errors.New("redis unavailable")

type Client struct {
	RDB *redis.Client // nil when REDIS_URL is not set
	up  atomic.Bool
}

// New never fails on connectivity: an unreachable Redis is a degraded mode, not a crash.
func New(url string) (*Client, error) {
	c := &Client{}
	if url == "" {
		return c, nil
	}
	opt, err := redis.ParseURL(url)
	if err != nil {
		return nil, err
	}
	opt.DialTimeout = 500 * time.Millisecond
	opt.ReadTimeout = 2 * time.Second
	opt.WriteTimeout = 2 * time.Second
	opt.MaxRetries = 1
	opt.PoolSize = 50
	c.RDB = redis.NewClient(opt)
	c.check(context.Background())
	return c, nil
}

func (c *Client) Configured() bool { return c != nil && c.RDB != nil }

// Up reports the last observed availability.
func (c *Client) Up() bool { return c != nil && c.RDB != nil && c.up.Load() }

// MarkDown lets callers flip the flag as soon as a command fails.
func (c *Client) MarkDown() { c.up.Store(false) }

func (c *Client) Ping(ctx context.Context) error {
	if !c.Configured() {
		return ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return c.RDB.Ping(ctx).Err()
}

func (c *Client) check(ctx context.Context) {
	if !c.Configured() {
		return
	}
	ok := c.Ping(ctx) == nil
	if prev := c.up.Swap(ok); prev != ok {
		if ok {
			slog.Info("redis is available")
		} else {
			slog.Warn("redis is unavailable, running in degraded mode")
		}
	} else if !ok && !prev {
		slog.Debug("redis still unavailable")
	}
}

// Run keeps the availability flag fresh until ctx is done.
func (c *Client) Run(ctx context.Context) {
	if !c.Configured() {
		return
	}
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.check(ctx)
		}
	}
}

func (c *Client) Close() error {
	if c.Configured() {
		return c.RDB.Close()
	}
	return nil
}
