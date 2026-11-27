package mcp

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"

	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/platform/middleware"
)

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

type callRequest struct {
	Arguments json.RawMessage `json:"arguments"`
}

func (h *Handler) servers(w http.ResponseWriter, _ *http.Request) error {
	httpx.JSON(w, http.StatusOK, map[string]any{"items": h.svc.Servers()})
	return nil
}

func (h *Handler) tools(w http.ResponseWriter, _ *http.Request) error {
	httpx.JSON(w, http.StatusOK, map[string]any{"items": h.svc.Tools()})
	return nil
}

func (h *Handler) call(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	var req callRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	res, err := h.svc.Call(r.Context(), p, chi.URLParam(r, "name"), req.Arguments)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

// Routes expects an authenticated router.
func (h *Handler) Routes(r chi.Router) {
	r.Route("/mcp", func(r chi.Router) {
		r.With(middleware.RequirePermission(PermRead)).Get("/servers", httpx.H(h.servers))
		r.With(middleware.RequirePermission(PermRead)).Get("/tools", httpx.H(h.tools))
		r.With(middleware.RequirePermission(PermExecute)).Post("/tools/{name}/call", httpx.H(h.call))
	})
}
