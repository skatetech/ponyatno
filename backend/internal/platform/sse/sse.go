// Package sse writes Server-Sent Events with heartbeats and a per-user limit.
package sse

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"boilerplate/internal/platform/metrics"
	"boilerplate/internal/shared/apperr"
)

// HeartbeatInterval keeps proxies from closing idle streams.
var HeartbeatInterval = 15 * time.Second

type Stream struct {
	w       http.ResponseWriter
	rc      *http.ResponseController
	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	stopped chan struct{}
	closed  bool
}

// Start switches the response to an event stream. After Start the status is
// 200 and errors must be delivered as events.
func Start(w http.ResponseWriter, r *http.Request) (*Stream, error) {
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no") // nginx and friends: do not buffer
	w.WriteHeader(http.StatusOK)
	if err := rc.Flush(); err != nil {
		return nil, apperr.New(http.StatusInternalServerError, "streaming_unsupported", "streaming is not supported")
	}
	// Streams outlive the server WriteTimeout by design.
	_ = rc.SetWriteDeadline(time.Time{})
	ctx, cancel := context.WithCancel(r.Context())
	s := &Stream{w: w, rc: rc, ctx: ctx, cancel: cancel, stopped: make(chan struct{})}
	go s.heartbeat()
	return s, nil
}

// Context is cancelled when the client disconnects or a write fails.
func (s *Stream) Context() context.Context { return s.ctx }

func (s *Stream) heartbeat() {
	defer close(s.stopped)
	t := time.NewTicker(HeartbeatInterval)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			_ = s.write([]byte(": ping\n\n"))
		}
	}
}

func (s *Stream) write(b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return context.Canceled
	}
	if _, err := s.w.Write(b); err != nil {
		s.cancel()
		return err
	}
	if err := s.rc.Flush(); err != nil {
		s.cancel()
		return err
	}
	return nil
}

// Send writes one event with a JSON payload.
func (s *Stream) Send(event string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return s.write([]byte(fmt.Sprintf("event: %s\ndata: %s\n\n", event, b)))
}

// Close stops the heartbeat; call it before the handler returns.
func (s *Stream) Close() {
	s.cancel()
	<-s.stopped
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
}

// Limiter caps concurrent streams per user (per replica).
type Limiter struct {
	mu      sync.Mutex
	max     int
	active  map[string]int
	metrics *metrics.Metrics
}

func NewLimiter(max int, m *metrics.Metrics) *Limiter {
	return &Limiter{max: max, active: map[string]int{}, metrics: m}
}

// Acquire reserves a stream slot; the returned func releases it.
func (l *Limiter) Acquire(key string) (func(), error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.max > 0 && l.active[key] >= l.max {
		return nil, apperr.New(http.StatusTooManyRequests, "too_many_streams",
			fmt.Sprintf("at most %d concurrent streams per user", l.max)).WithRetryAfter(5)
	}
	l.active[key]++
	if l.metrics != nil {
		l.metrics.SSEActive.Inc()
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			if l.active[key]--; l.active[key] <= 0 {
				delete(l.active, key)
			}
			if l.metrics != nil {
				l.metrics.SSEActive.Dec()
			}
		})
	}, nil
}
