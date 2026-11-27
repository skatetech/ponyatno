package users

import (
	"net/http"
	"strings"

	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/shared/pagination"
)

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) updateMe(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	var req UpdateProfileRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	u, err := h.svc.UpdateProfile(r.Context(), p, req)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, u)
	return nil
}

func (h *Handler) changePassword(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	var req ChangePasswordRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	if err := h.svc.ChangePassword(r.Context(), p, req); err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) error {
	p := pagination.Parse(r)
	items, total, err := h.svc.List(r.Context(), strings.TrimSpace(r.URL.Query().Get("q")), p)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, pagination.NewResponse(items, p, total))
	return nil
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	u, err := h.svc.Get(r.Context(), id)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, u)
	return nil
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	var req AdminUpdateRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	u, err := h.svc.AdminUpdate(r.Context(), p, id, req)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, u)
	return nil
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	if err := h.svc.Delete(r.Context(), p, id); err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}
