// Package middleware contains the HTTP middleware chain.
package middleware

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/platform/metrics"
	"boilerplate/internal/platform/ratelimit"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
)

// RequestMeta assigns a request id and resolves the client IP. Forwarding
// headers are honoured only when the direct peer is a trusted proxy.
func RequestMeta(trusted []*net.IPNet) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := r.Header.Get("X-Request-ID")
			if id == "" || len(id) > 64 || strings.ContainsAny(id, " \r\n\"") {
				id = uuid.NewString()
			}
			w.Header().Set("X-Request-ID", id)
			ua := r.UserAgent()
			if len(ua) > 300 {
				ua = ua[:300]
			}
			ctx := reqctx.WithMeta(r.Context(), reqctx.Meta{RequestID: id, IP: ClientIP(r, trusted), UserAgent: ua})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func isTrusted(ip net.IP, trusted []*net.IPNet) bool {
	for _, n := range trusted {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// ClientIP returns the real client address. With trusted proxies it walks
// X-Forwarded-For from the right and returns the first untrusted hop, so a
// client cannot spoof its address by prepending values.
func ClientIP(r *http.Request, trusted []*net.IPNet) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer := net.ParseIP(host)
	if peer == nil || !isTrusted(peer, trusted) {
		return host
	}
	if cf := net.ParseIP(strings.TrimSpace(r.Header.Get("CF-Connecting-IP"))); cf != nil {
		return cf.String()
	}
	parts := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(parts) - 1; i >= 0; i-- {
		ip := net.ParseIP(strings.TrimSpace(parts[i]))
		if ip == nil {
			continue
		}
		if !isTrusted(ip, trusted) {
			return ip.String()
		}
	}
	return host
}

// Recover turns panics into 500 responses.
func Recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				if err, ok := rec.(error); ok && errors.Is(err, http.ErrAbortHandler) {
					panic(rec)
				}
				slog.ErrorContext(r.Context(), "panic recovered", "panic", fmt.Sprint(rec),
					"stack", string(debug.Stack()), "request_id", reqctx.MetaFrom(r.Context()).RequestID)
				httpx.Error(w, r, apperr.New(http.StatusInternalServerError, "internal", "internal server error"))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// Observe logs every request and records metrics.
func Observe(m *metrics.Metrics) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ww := chimw.NewWrapResponseWriter(w, r.ProtoMajor)
			if m != nil {
				m.HTTPInFlight.Inc()
				defer m.HTTPInFlight.Dec()
			}
			next.ServeHTTP(ww, r)
			status := ww.Status()
			if status == 0 {
				status = http.StatusOK
			}
			route := "unmatched"
			if rc := chi.RouteContext(r.Context()); rc != nil && rc.RoutePattern() != "" {
				route = rc.RoutePattern()
			}
			dur := time.Since(start)
			if m != nil {
				m.HTTPRequests.WithLabelValues(r.Method, route, strconv.Itoa(status)).Inc()
				m.HTTPDuration.WithLabelValues(r.Method, route).Observe(dur.Seconds())
			}
			meta := reqctx.MetaFrom(r.Context())
			lvl := slog.LevelInfo
			if status >= 500 {
				lvl = slog.LevelError
			} else if status == http.StatusTooManyRequests {
				lvl = slog.LevelDebug // floods must not flood the log
			}
			attrs := []any{"method", r.Method, "path", r.URL.Path, "route", route, "status", status,
				"duration_ms", dur.Milliseconds(), "bytes", ww.BytesWritten(), "ip", meta.IP, "request_id", meta.RequestID}
			if p := reqctx.PrincipalFrom(r.Context()); p != nil {
				attrs = append(attrs, "user_id", p.UserID.String())
			}
			slog.Log(r.Context(), lvl, "http request", attrs...)
		})
	}
}

// CORS allows only the configured origins (credentials are enabled).
func CORS(origins []string) func(http.Handler) http.Handler {
	allowed := map[string]struct{}{}
	for _, o := range origins {
		allowed[strings.TrimRight(o, "/")] = struct{}{}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			w.Header().Add("Vary", "Origin")
			_, ok := allowed[origin]
			if ok {
				h := w.Header()
				h.Set("Access-Control-Allow-Origin", origin)
				h.Set("Access-Control-Allow-Credentials", "true")
				h.Set("Access-Control-Expose-Headers", "X-Request-ID, Retry-After, X-RateLimit-Limit, X-RateLimit-Remaining, X-RateLimit-Reset")
			}
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				if ok {
					h := w.Header()
					h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
					h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Request-ID")
					h.Set("Access-Control-Max-Age", "600")
				}
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// SecurityHeaders sets conservative headers for a JSON API.
func SecurityHeaders(hsts bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
			h.Set("Cross-Origin-Resource-Policy", "same-site")
			if hsts {
				h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
			}
			next.ServeHTTP(w, r)
		})
	}
}

// BodyLimit caps request bodies. Multipart uploads get their own, larger cap.
func BodyLimit(jsonLimit, multipartLimit int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			limit := jsonLimit
			if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
				limit = multipartLimit
			}
			if r.ContentLength > limit {
				httpx.Error(w, r, apperr.New(http.StatusRequestEntityTooLarge, "body_too_large",
					fmt.Sprintf("request body exceeds %d bytes", limit)))
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			next.ServeHTTP(w, r)
		})
	}
}

// Timeout bounds request handling through the context. Do not use on SSE routes.
func Timeout(d time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// LoadShed rejects requests beyond the in-flight cap with a fast 503 so that
// accepted requests keep their latency instead of everyone degrading.
func LoadShed(max int, m *metrics.Metrics) func(http.Handler) http.Handler {
	var inflight atomic.Int64
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if max > 0 && inflight.Add(1) > int64(max) {
				inflight.Add(-1)
				if m != nil {
					m.Shed.Inc()
				}
				httpx.Error(w, r, apperr.Unavailable("overloaded", "server is overloaded, retry shortly").WithRetryAfter(1))
				return
			}
			if max > 0 {
				defer inflight.Add(-1)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// KeyFunc builds the limiter key for a request.
type KeyFunc func(r *http.Request) string

func ByIP(r *http.Request) string { return "ip:" + reqctx.MetaFrom(r.Context()).IP }

// ByUser keys by authenticated user and falls back to IP.
func ByUser(r *http.Request) string {
	if p := reqctx.PrincipalFrom(r.Context()); p != nil {
		return "user:" + p.UserID.String()
	}
	return ByIP(r)
}

// RateLimit applies a sliding-window limit and reports it in X-RateLimit-* headers.
func RateLimit(l ratelimit.Limiter, m *metrics.Metrics, scope string, limit int, window time.Duration, key KeyFunc) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if limit <= 0 {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			res, err := l.Allow(r.Context(), scope+":"+key(r), limit, window)
			if err != nil { // limiter itself failed: fail open, never block traffic on it
				next.ServeHTTP(w, r)
				return
			}
			h := w.Header()
			h.Set("X-RateLimit-Limit", strconv.Itoa(res.Limit))
			h.Set("X-RateLimit-Remaining", strconv.Itoa(res.Remaining))
			if !res.Allowed {
				sec := int(res.RetryAfter.Seconds() + 0.999)
				h.Set("X-RateLimit-Reset", strconv.Itoa(sec))
				if m != nil {
					m.RateLimited.WithLabelValues(scope).Inc()
				}
				httpx.Error(w, r, apperr.TooMany("too many requests, slow down", sec))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// TokenVerifier validates an access token.
type TokenVerifier interface {
	VerifyAccess(token string) (userID uuid.UUID, email string, err error)
}

// PermissionLoader returns the effective permissions of a user.
type PermissionLoader interface {
	Effective(ctx context.Context, userID uuid.UUID) (map[string]struct{}, error)
}

// Auth requires a valid Bearer token and loads the principal with permissions.
func Auth(v TokenVerifier, perms PermissionLoader) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw := r.Header.Get("Authorization")
			token, ok := strings.CutPrefix(raw, "Bearer ")
			if !ok || token == "" {
				httpx.Error(w, r, apperr.Unauthorized("missing bearer token"))
				return
			}
			uid, email, err := v.VerifyAccess(token)
			if err != nil {
				httpx.Error(w, r, apperr.New(http.StatusUnauthorized, "invalid_token", "access token is invalid or expired"))
				return
			}
			set, err := perms.Effective(r.Context(), uid)
			if err != nil {
				httpx.Error(w, r, err)
				return
			}
			p := &reqctx.Principal{UserID: uid, Email: email, Perms: set}
			next.ServeHTTP(w, r.WithContext(reqctx.WithPrincipal(r.Context(), p)))
		})
	}
}

// RequirePermission is the route-level permission guard.
func RequirePermission(perm string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p := reqctx.PrincipalFrom(r.Context())
			if p == nil {
				httpx.Error(w, r, apperr.Unauthorized("authentication required"))
				return
			}
			if !p.Can(perm) {
				httpx.Error(w, r, apperr.MissingPermission(perm))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
