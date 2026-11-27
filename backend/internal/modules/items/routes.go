package items

import (
	"github.com/go-chi/chi/v5"

	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/platform/middleware"
)

// Routes expects an authenticated router. The route guard checks the base
// permission; the service checks ownership (own vs :any).
func (h *Handler) Routes(r chi.Router) {
	r.Route("/items", func(r chi.Router) {
		r.With(middleware.RequirePermission(PermRead)).Get("/", httpx.H(h.list))
		r.With(middleware.RequirePermission(PermRead)).Get("/{id}", httpx.H(h.get))
		r.With(middleware.RequirePermission(PermWrite)).Post("/", httpx.H(h.create))
		r.With(middleware.RequirePermission(PermWrite)).Patch("/{id}", httpx.H(h.update))
		r.With(middleware.RequirePermission(PermWrite)).Delete("/{id}", httpx.H(h.delete))
	})
}
