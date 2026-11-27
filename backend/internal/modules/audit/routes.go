package audit

import (
	"github.com/go-chi/chi/v5"

	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/platform/middleware"
)

// Routes expects an authenticated router.
func (h *Handler) Routes(r chi.Router) {
	r.With(middleware.RequirePermission(PermRead)).Get("/audit", httpx.H(h.list))
	r.Get("/me/audit", httpx.H(h.listMine))
}
