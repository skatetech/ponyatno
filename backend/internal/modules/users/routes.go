package users

import (
	"github.com/go-chi/chi/v5"

	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/platform/middleware"
)

// Routes expects an authenticated router.
func (h *Handler) Routes(r chi.Router) {
	r.Patch("/me", httpx.H(h.updateMe))
	r.Post("/me/password", httpx.H(h.changePassword))
	r.With(middleware.RequirePermission(PermRead)).Get("/users", httpx.H(h.list))
	r.With(middleware.RequirePermission(PermRead)).Get("/users/{id}", httpx.H(h.get))
	r.With(middleware.RequirePermission(PermManage)).Patch("/users/{id}", httpx.H(h.update))
	r.With(middleware.RequirePermission(PermManage)).Delete("/users/{id}", httpx.H(h.delete))
}
