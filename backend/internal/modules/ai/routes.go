package ai

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/platform/middleware"
)

// Routes expects an authenticated router. `limit` is the strict limiter for
// expensive AI endpoints.
func (h *Handler) Routes(r chi.Router, limit func(http.Handler) http.Handler) {
	r.Route("/ai", func(r chi.Router) {
		r.Use(middleware.RequirePermission(PermUse))
		r.Get("/usage", httpx.H(h.usage))
		r.Get("/tools", httpx.H(h.tools))
		r.With(limit).Post("/chat", httpx.H(h.chat))
		r.With(limit).Post("/batch", httpx.H(h.batch))
	})
}

// StreamRoutes registers the SSE endpoint (no request timeout).
func (h *Handler) StreamRoutes(r chi.Router, limit func(http.Handler) http.Handler) {
	r.With(middleware.RequirePermission(PermUse), limit).Post("/ai/chat/stream", httpx.H(h.stream))
}
