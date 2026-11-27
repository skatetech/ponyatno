package health

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func ready(h *Handler) (int, readyResponse) {
	rec := httptest.NewRecorder()
	h.Ready(rec, httptest.NewRequest("GET", "/readyz", nil))
	var resp readyResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return rec.Code, resp
}

func TestLive(t *testing.T) {
	rec := httptest.NewRecorder()
	New().Live(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatal(rec.Code)
	}
}

func TestReadyAggregation(t *testing.T) {
	h := New()
	h.Add("postgres", true, func(context.Context) Result { return OK() })
	h.Add("redis", false, func(context.Context) Result { return OK() })
	if code, resp := ready(h); code != 200 || resp.Status != StatusOK || len(resp.Checks) != 2 {
		t.Fatalf("%d %+v", code, resp)
	}

	// A failing optional dependency degrades but stays ready.
	h.Add("mcp", false, func(context.Context) Result { return Down("server offline") })
	h.Add("queue", false, func(context.Context) Result { return Degraded("in-process queue") })
	code, resp := ready(h)
	if code != 200 || resp.Status != StatusDegraded {
		t.Fatalf("%d %+v", code, resp)
	}
	if resp.Checks["mcp"].Status != StatusDegraded || resp.Checks["mcp"].Message != "server offline" {
		t.Fatalf("non-critical down is reported as degraded: %+v", resp.Checks["mcp"])
	}

	// A failing critical dependency makes the instance not ready.
	h.Add("db2", true, func(context.Context) Result { return Down("connection refused") })
	if code, resp := ready(h); code != http.StatusServiceUnavailable || resp.Status != StatusDown {
		t.Fatalf("%d %+v", code, resp)
	}
}
