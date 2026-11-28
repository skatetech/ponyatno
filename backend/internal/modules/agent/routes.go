package agent

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/platform/middleware"
)

// Routes registers the request/response endpoints (behind the regular
// timeout). Ownership of every resource is checked in the service.
func (h *Handler) Routes(r chi.Router) {
	r.Route("/agent", func(r chi.Router) {
		r.Use(middleware.RequirePermission(PermUse))
		r.Get("/config", httpx.H(h.config))
		r.Get("/conversations", httpx.H(h.listConversations))
		r.Post("/conversations", httpx.H(h.createConversation))
		r.Get("/conversations/{id}", httpx.H(h.getConversation))
		r.Delete("/conversations/{id}", httpx.H(h.deleteConversation))
		r.Get("/executions/{id}", httpx.H(h.getExecution))
		r.Post("/executions/{id}/cancel", httpx.H(h.cancelExecution))
		r.Get("/approvals", httpx.H(h.listApprovals))
		r.Post("/approvals/{id}/approve", httpx.H(h.decide(true)))
		r.Post("/approvals/{id}/reject", httpx.H(h.decide(false)))
		r.Delete("/memory", httpx.H(h.resetMemory))
		r.Get("/memory", httpx.H(h.listMemory))
		r.Post("/memory/{id}/approve", httpx.H(h.approveMemory))
		r.Post("/memory/{id}/reject", httpx.H(h.rejectMemory))
		r.Delete("/memory/{id}", httpx.H(h.deleteMemory))
	})
}

// StreamRoutes registers the long-running endpoints (no request timeout:
// they wait for the execution). `limit` is the strict AI limiter.
func (h *Handler) StreamRoutes(r chi.Router, limit func(http.Handler) http.Handler) {
	guard := middleware.RequirePermission(PermUse)
	r.With(guard, limit).Post("/agent/chat", httpx.H(h.chat))
	r.With(guard, limit).Post("/agent/chat/stream", httpx.H(h.chatStream))
	r.With(guard).Get("/agent/executions/{id}/events", httpx.H(h.events))
}
