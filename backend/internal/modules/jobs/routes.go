package jobs

import (
	"github.com/go-chi/chi/v5"

	"boilerplate/internal/platform/httpx"
)

// Routes expects an authenticated router.
func (h *Handler) Routes(r chi.Router) {
	r.Get("/jobs", httpx.H(h.list))
	r.Post("/jobs/demo", httpx.H(h.startDemo))
	r.Get("/jobs/{id}", httpx.H(h.get))
}

// StreamRoutes registers SSE endpoints (no request timeout).
func (h *Handler) StreamRoutes(r chi.Router) {
	r.Get("/jobs/{id}/events", httpx.H(h.events))
}
