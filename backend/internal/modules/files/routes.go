package files

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/platform/middleware"
)

// Routes expects an authenticated router. `uploadLimit` is the strict limiter for uploads.
func (h *Handler) Routes(r chi.Router, uploadLimit func(http.Handler) http.Handler) {
	r.Route("/files", func(r chi.Router) {
		r.Use(middleware.RequirePermission(PermUpload))
		r.Get("/", httpx.H(h.list))
		r.With(uploadLimit).Post("/", httpx.H(h.upload))
		r.Get("/{id}", httpx.H(h.get))
		r.Get("/{id}/content", httpx.H(h.content))
		r.Delete("/{id}", httpx.H(h.delete))
	})
}
