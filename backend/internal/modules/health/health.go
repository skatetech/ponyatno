// Package health serves liveness and readiness probes.
package health

import (
	"context"
	"net/http"
	"sync"
	"time"

	"boilerplate/internal/platform/httpx"
)

const (
	StatusOK       = "ok"
	StatusDegraded = "degraded"
	StatusDown     = "down"
)

// CheckFunc returns a status, an optional human message and optional details.
type CheckFunc func(ctx context.Context) Result

type Result struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	Details any    `json:"details,omitempty"`
}

func OK() Result                 { return Result{Status: StatusOK} }
func Degraded(msg string) Result { return Result{Status: StatusDegraded, Message: msg} }
func Down(msg string) Result     { return Result{Status: StatusDown, Message: msg} }

type check struct {
	name     string
	critical bool
	fn       CheckFunc
}

type Handler struct {
	mu     sync.RWMutex
	checks []check
}

func New() *Handler { return &Handler{} }

// Add registers a readiness check. Only critical checks can make /readyz fail
// with 503; a failing non-critical check reports "degraded" with HTTP 200.
func (h *Handler) Add(name string, critical bool, fn CheckFunc) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.checks = append(h.checks, check{name, critical, fn})
}

type readyResponse struct {
	Status string            `json:"status"`
	Checks map[string]Result `json:"checks"`
}

func (h *Handler) Live(w http.ResponseWriter, _ *http.Request) {
	httpx.JSON(w, http.StatusOK, map[string]string{"status": StatusOK})
}

func (h *Handler) Ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	h.mu.RLock()
	checks := append([]check(nil), h.checks...)
	h.mu.RUnlock()

	results := make([]Result, len(checks))
	var wg sync.WaitGroup
	for i, c := range checks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = c.fn(ctx)
		}()
	}
	wg.Wait()

	resp := readyResponse{Status: StatusOK, Checks: map[string]Result{}}
	code := http.StatusOK
	for i, c := range checks {
		res := results[i]
		if res.Status != StatusOK {
			if c.critical && res.Status == StatusDown {
				resp.Status = StatusDown
				code = http.StatusServiceUnavailable
			} else {
				if res.Status == StatusDown {
					res.Status = StatusDegraded
				}
				if resp.Status == StatusOK {
					resp.Status = StatusDegraded
				}
			}
		}
		resp.Checks[c.name] = res
	}
	httpx.JSON(w, code, resp)
}
