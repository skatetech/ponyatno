package assistant

import (
	"github.com/go-chi/chi/v5"

	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/platform/middleware"
)

// PublicRoutes mounts endpoints that must bypass authentication (OAuth callback).
func (h *Handler) PublicRoutes(r chi.Router) {
	r.Get("/assistant/google/callback", httpx.H(h.googleCallback))
}

// Routes expects an authenticated router. Lists are managed here (and via the
// Telegram bot tools); ownership is enforced in the service.
func (h *Handler) Routes(r chi.Router) {
	r.Route("/assistant", func(r chi.Router) {
		r.With(middleware.RequirePermission(PermRead)).Get("/imap", httpx.H(h.imapAccount))
		r.With(middleware.RequirePermission(PermWrite)).Put("/imap", httpx.H(h.imapAccount))
		r.With(middleware.RequirePermission(PermWrite)).Delete("/imap", httpx.H(h.imapAccount))
		r.With(middleware.RequirePermission(PermRead)).Get("/status", httpx.H(h.status))
		r.With(middleware.RequirePermission(PermWrite)).Post("/link", httpx.H(h.link))
		r.With(middleware.RequirePermission(PermRead)).Get("/google/calendars", httpx.H(h.googleCalendars))
		r.With(middleware.RequirePermission(PermWrite)).Put("/google/calendars", httpx.H(h.googleCalendars))
		r.With(middleware.RequirePermission(PermWrite)).Get("/google/auth-url", httpx.H(h.googleAuthURL))
		r.With(middleware.RequirePermission(PermWrite)).Get("/google/telegram-auth-url", httpx.H(h.telegramGoogleStart))
		r.With(middleware.RequirePermission(PermReadAny)).Get("/admin/users", httpx.H(h.adminUsers))
		r.With(middleware.RequirePermission(PermReadAny)).Get("/admin/stats", httpx.H(h.adminStats))
		r.Route("/lists", func(r chi.Router) {
			r.With(middleware.RequirePermission(PermRead)).Get("/{list}", httpx.H(h.listItems))
			r.With(middleware.RequirePermission(PermWrite)).Post("/", httpx.H(h.createItem))
			r.With(middleware.RequirePermission(PermWrite)).Patch("/{id}", httpx.H(h.updateItem))
			r.With(middleware.RequirePermission(PermWrite)).Delete("/{id}", httpx.H(h.deleteItem))
		})
	})
}
