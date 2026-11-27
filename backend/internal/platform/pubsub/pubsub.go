// Package pubsub fans events out to subscribers in this process and, through
// Redis, to other replicas. Without Redis delivery is in-process only.
package pubsub

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"boilerplate/internal/platform/redisx"
)

type PubSub interface {
	Publish(ctx context.Context, channel string, payload []byte)
	// Subscribe returns a buffered channel and an unsubscribe func.
	// Slow subscribers drop messages rather than block publishers.
	Subscribe(channel string) (<-chan []byte, func())
}

const redisPrefix = "ps:"

// Hub is the single implementation: local fan-out plus an optional Redis bridge.
type Hub struct {
	mu   sync.RWMutex
	subs map[string]map[chan []byte]struct{}
	rc   *redisx.Client // may be nil
}

func NewHub(rc *redisx.Client) *Hub {
	return &Hub{subs: map[string]map[chan []byte]struct{}{}, rc: rc}
}

func (h *Hub) Subscribe(channel string) (<-chan []byte, func()) {
	ch := make(chan []byte, 64)
	h.mu.Lock()
	if h.subs[channel] == nil {
		h.subs[channel] = map[chan []byte]struct{}{}
	}
	h.subs[channel][ch] = struct{}{}
	h.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.subs[channel], ch)
			if len(h.subs[channel]) == 0 {
				delete(h.subs, channel)
			}
			h.mu.Unlock()
		})
	}
}

func (h *Hub) deliver(channel string, payload []byte) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for ch := range h.subs[channel] {
		select {
		case ch <- payload:
		default: // subscriber is slow: drop
		}
	}
}

// Publish goes through Redis when it is up (the bridge delivers it back to
// local subscribers); otherwise it is delivered locally.
func (h *Hub) Publish(ctx context.Context, channel string, payload []byte) {
	if h.rc.Up() {
		if err := h.rc.RDB.Publish(ctx, redisPrefix+channel, payload).Err(); err == nil {
			return
		}
		h.rc.MarkDown()
	}
	h.deliver(channel, payload)
}

// Run bridges Redis pub/sub into the local hub until ctx is done. It keeps
// retrying so the bridge comes back after a Redis outage.
func (h *Hub) Run(ctx context.Context) {
	if !h.rc.Configured() {
		return
	}
	for ctx.Err() == nil {
		if !h.rc.Up() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			continue
		}
		ps := h.rc.RDB.PSubscribe(ctx, redisPrefix+"*")
		ch := ps.Channel()
	loop:
		for {
			select {
			case <-ctx.Done():
				_ = ps.Close()
				return
			case msg, ok := <-ch:
				if !ok {
					break loop
				}
				h.deliver(msg.Channel[len(redisPrefix):], []byte(msg.Payload))
			case <-time.After(5 * time.Second):
				if !h.rc.Up() {
					break loop
				}
			}
		}
		_ = ps.Close()
		slog.Warn("pubsub bridge disconnected, retrying")
	}
}
