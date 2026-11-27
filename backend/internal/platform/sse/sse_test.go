package sse

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"boilerplate/internal/platform/metrics"
)

func TestStreamFormatHeartbeatAndDisconnect(t *testing.T) {
	old := HeartbeatInterval
	HeartbeatInterval = 20 * time.Millisecond
	defer func() { HeartbeatInterval = old }()

	disconnected := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, err := Start(w, r)
		if err != nil {
			t.Error(err)
			return
		}
		defer s.Close()
		_ = s.Send("delta", map[string]string{"text": "hi\nthere"})
		<-s.Context().Done()
		close(disconnected)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content type %q", ct)
	}
	if resp.Header.Get("X-Accel-Buffering") != "no" || !strings.Contains(resp.Header.Get("Cache-Control"), "no-cache") {
		t.Fatalf("anti-buffering headers missing: %v", resp.Header)
	}
	sc := bufio.NewScanner(resp.Body)
	var lines []string
	for sc.Scan() {
		lines = append(lines, sc.Text())
		if sc.Text() == ": ping" {
			break
		}
	}
	got := strings.Join(lines, "\n")
	if !strings.HasPrefix(got, "event: delta\ndata: {\"text\":\"hi\\nthere\"}\n") {
		t.Fatalf("unexpected frame:\n%s", got)
	}
	if !strings.Contains(got, ": ping") {
		t.Fatal("no heartbeat")
	}
	_ = resp.Body.Close() // client goes away
	select {
	case <-disconnected:
	case <-time.After(2 * time.Second):
		t.Fatal("stream context must be cancelled on client disconnect")
	}
}

func TestLimiterPerUser(t *testing.T) {
	l := NewLimiter(2, metrics.New())
	r1, err := l.Acquire("u1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Acquire("u1"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Acquire("u1"); err == nil || !strings.Contains(err.Error(), "too_many_streams") {
		t.Fatalf("third stream must be rejected, got %v", err)
	}
	if _, err := l.Acquire("u2"); err != nil {
		t.Fatal("limit is per user")
	}
	r1()
	r1() // idempotent
	if _, err := l.Acquire("u1"); err != nil {
		t.Fatal("slot must be released")
	}
}
