package middleware

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/platform/metrics"
	"boilerplate/internal/platform/ratelimit"
	"boilerplate/internal/shared/reqctx"
)

func cidrs(t *testing.T, list ...string) []*net.IPNet {
	var out []*net.IPNet
	for _, s := range list {
		_, n, err := net.ParseCIDR(s)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	return out
}

func TestClientIP(t *testing.T) {
	trusted := cidrs(t, "10.0.0.0/8", "173.245.48.0/20")
	cases := []struct {
		name, remote, xff, cf, want string
	}{
		{"direct client, spoofed header ignored", "198.51.100.9:1234", "1.2.3.4", "", "198.51.100.9"},
		{"behind trusted proxy", "10.0.0.2:1234", "203.0.113.5", "", "203.0.113.5"},
		{"client prepends fake hop", "10.0.0.2:1234", "6.6.6.6, 203.0.113.5", "", "203.0.113.5"},
		{"chain of trusted proxies", "10.0.0.2:1234", "203.0.113.5, 10.0.0.9", "", "203.0.113.5"},
		{"cloudflare header from trusted peer", "173.245.48.1:443", "9.9.9.9", "203.0.113.77", "203.0.113.77"},
		{"cloudflare header from untrusted peer", "198.51.100.9:1", "", "203.0.113.77", "198.51.100.9"},
		{"trusted proxy without headers", "10.0.0.2:1234", "", "", "10.0.0.2"},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if c.cf != "" {
			r.Header.Set("CF-Connecting-IP", c.cf)
		}
		if got := ClientIP(r, trusted); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

func ok(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }

func TestRequestMetaAndRecover(t *testing.T) {
	var meta reqctx.Meta
	h := RequestMeta(nil)(Recover(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		meta = reqctx.MetaFrom(r.Context())
		if r.URL.Path == "/panic" {
			panic("boom")
		}
	})))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Request-ID", "abc-123")
	h.ServeHTTP(rec, req)
	if meta.RequestID != "abc-123" || rec.Header().Get("X-Request-ID") != "abc-123" {
		t.Fatalf("request id not propagated: %+v", meta)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Request-ID", "bad id\"")
	h.ServeHTTP(rec, req)
	if _, err := uuid.Parse(rec.Header().Get("X-Request-ID")); err != nil {
		t.Fatal("invalid incoming id must be replaced with a UUID")
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/panic", nil))
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), `"code":"internal"`) {
		t.Fatalf("panic must become a JSON 500: %d %s", rec.Code, rec.Body.String())
	}
}

func TestCORS(t *testing.T) {
	h := CORS([]string{"https://app.example.com"})(http.HandlerFunc(ok))
	do := func(method, origin string, preflight bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if preflight {
			req.Header.Set("Access-Control-Request-Method", "POST")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	rec := do("GET", "https://app.example.com", false)
	if rec.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com" ||
		rec.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatal("allowed origin must get CORS headers")
	}
	if rec := do("GET", "https://evil.example.com", false); rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("unknown origin must not get CORS headers")
	}
	rec = do("OPTIONS", "https://app.example.com", true)
	if rec.Code != http.StatusNoContent || !strings.Contains(rec.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Fatalf("preflight: %d %v", rec.Code, rec.Header())
	}
	if rec := do("OPTIONS", "https://evil.example.com", true); rec.Header().Get("Access-Control-Allow-Methods") != "" {
		t.Fatal("preflight from unknown origin must not be approved")
	}
}

func TestSecurityHeadersAndBodyLimit(t *testing.T) {
	h := SecurityHeaders(true)(BodyLimit(10, 100)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 1000)
		n, _ := r.Body.Read(buf)
		w.Header().Set("X-Read", string(rune('0'+n/10)))
	})))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/", strings.NewReader("12345")))
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Strict-Transport-Security") == "" {
		t.Fatal("security headers missing")
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/", strings.NewReader(strings.Repeat("x", 50))))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized JSON body: %d", rec.Code)
	}
	req := httptest.NewRequest("POST", "/", strings.NewReader(strings.Repeat("x", 50)))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("multipart gets its own larger limit: %d", rec.Code)
	}
}

func TestTimeoutSetsDeadline(t *testing.T) {
	h := Timeout(20 * time.Millisecond)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			w.WriteHeader(http.StatusGatewayTimeout)
		case <-time.After(time.Second):
		}
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatal("handler context must be cancelled by the timeout")
	}
}

func TestLoadShedRejectsOverCapacity(t *testing.T) {
	m := metrics.New()
	release := make(chan struct{})
	entered := make(chan struct{}, 2)
	h := LoadShed(2, m)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-release
	}))
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
		}()
	}
	<-entered
	<-entered
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "1" ||
		!strings.Contains(rec.Body.String(), "overloaded") {
		t.Fatalf("expected fast 503: %d %s", rec.Code, rec.Body.String())
	}
	close(release)
	wg.Wait()
	rec = httptest.NewRecorder()
	go func() { <-entered }()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatal("capacity must be released after requests finish")
	}
}

func TestRateLimitHeadersAnd429(t *testing.T) {
	m := metrics.New()
	h := RequestMeta(nil)(RateLimit(ratelimit.NewMemory(), m, "test", 2, time.Minute, ByIP)(http.HandlerFunc(ok)))
	do := func(ip string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = ip + ":1"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := do("1.1.1.1"); rec.Code != 200 || rec.Header().Get("X-RateLimit-Limit") != "2" || rec.Header().Get("X-RateLimit-Remaining") != "1" {
		t.Fatalf("first: %d %v", rec.Code, rec.Header())
	}
	do("1.1.1.1")
	rec := do("1.1.1.1")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" ||
		!strings.Contains(rec.Body.String(), "rate_limited") {
		t.Fatalf("third: %d %v %s", rec.Code, rec.Header(), rec.Body.String())
	}
	if rec := do("2.2.2.2"); rec.Code != 200 {
		t.Fatal("limits are per key")
	}
}

type brokenLimiter struct{}

func (brokenLimiter) Allow(context.Context, string, int, time.Duration) (ratelimit.Result, error) {
	return ratelimit.Result{}, errors.New("down")
}

func TestRateLimitFailsOpen(t *testing.T) {
	h := RateLimit(brokenLimiter{}, nil, "x", 1, time.Minute, ByUser)(http.HandlerFunc(ok))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 200 {
		t.Fatal("a broken limiter must not block traffic")
	}
}

type verifier struct{ id uuid.UUID }

func (v verifier) VerifyAccess(tok string) (uuid.UUID, string, error) {
	if tok != "good" {
		return uuid.Nil, "", errors.New("bad token")
	}
	return v.id, "u@example.com", nil
}

type perms map[string]struct{}

func (p perms) Effective(context.Context, uuid.UUID) (map[string]struct{}, error) { return p, nil }

func TestAuthAndRequirePermission(t *testing.T) {
	id := uuid.New()
	var got *reqctx.Principal
	final := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = reqctx.PrincipalFrom(r.Context()) })
	h := Auth(verifier{id}, perms{"items:read": {}})(RequirePermission("items:read")(final))
	denied := Auth(verifier{id}, perms{})(RequirePermission("items:read")(final))

	do := func(h http.Handler, authz string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/", nil)
		if authz != "" {
			req.Header.Set("Authorization", authz)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := do(h, ""); rec.Code != 401 {
		t.Fatalf("no token: %d", rec.Code)
	}
	if rec := do(h, "Basic abc"); rec.Code != 401 {
		t.Fatalf("wrong scheme: %d", rec.Code)
	}
	if rec := do(h, "Bearer nope"); rec.Code != 401 || !strings.Contains(rec.Body.String(), "invalid_token") {
		t.Fatalf("bad token: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(h, "Bearer good"); rec.Code != 200 || got == nil || got.UserID != id || !got.Can("items:read") {
		t.Fatalf("good token: %d %+v", rec.Code, got)
	}
	rec := do(denied, "Bearer good")
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "items:read") {
		t.Fatalf("missing permission: %d %s", rec.Code, rec.Body.String())
	}
	// Guard without authentication in front of it.
	rec = httptest.NewRecorder()
	RequirePermission("x")(final).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 401 {
		t.Fatalf("guard without principal: %d", rec.Code)
	}
}

func TestObserveRecordsMetrics(t *testing.T) {
	m := metrics.New()
	h := Observe(m)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/x", nil))
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if !strings.Contains(rec.Body.String(), `http_requests_total{method="GET",route="unmatched",status="418"} 1`) {
		t.Fatalf("metric missing:\n%s", rec.Body.String())
	}
}
