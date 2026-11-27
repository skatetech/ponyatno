package permissions

import (
	"github.com/go-chi/chi/v5"

	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/platform/middleware"
)

// Routes expects an authenticated router.
func (h *Handler) Routes(r chi.Router) {
	r.Get("/me/permissions", httpx.H(h.mine))
	r.Group(func(r chi.Router) {
		r.Use(middleware.RequirePermission(PermRolesManage))
		r.Get("/permissions", httpx.H(h.listPermissions))
		r.Get("/roles", httpx.H(h.listRoles))
		r.Post("/roles", httpx.H(h.createRole))
		r.Patch("/roles/{id}", httpx.H(h.updateRole))
		r.Delete("/roles/{id}", httpx.H(h.deleteRole))
		r.Put("/roles/{id}/permissions", httpx.H(h.setRolePermissions))
		r.Get("/users/{id}/roles", httpx.H(h.userRoles))
		r.Put("/users/{id}/roles", httpx.H(h.setUserRoles))
	})
}
