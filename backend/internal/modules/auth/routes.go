package auth

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"boilerplate/internal/platform/httpx"
)

// PublicRoutes registers endpoints that work without an access token.
// `limit` is the strict per-IP limiter for credential endpoints.
func (h *Handler) PublicRoutes(r chi.Router, limit func(http.Handler) http.Handler) {
	r.Route("/auth", func(r chi.Router) {
		r.With(limit).Post("/register", httpx.H(h.register))
		r.With(limit).Post("/login", httpx.H(h.login))
		r.With(limit).Post("/telegram", httpx.H(h.telegramLogin))
		r.With(limit).Post("/telegram/mini-app", httpx.H(h.telegramMiniAppLogin))
		r.Post("/telegram/mini-app/refresh", httpx.H(h.refreshMiniApp))
		r.Post("/telegram/mini-app/logout", httpx.H(h.logoutMiniApp))
		r.Get("/telegram/config", httpx.H(h.telegramConfig))
		r.Post("/refresh", httpx.H(h.refresh))
		r.Post("/logout", httpx.H(h.logout))
	})
}

// Routes expects an authenticated router.
func (h *Handler) Routes(r chi.Router) {
	r.Post("/auth/logout-all", httpx.H(h.logoutAll))
	r.Get("/me", httpx.H(h.me))
}
