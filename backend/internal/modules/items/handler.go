package items

import (
	"net/http"
	"strings"

	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
)

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) list(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	f := Filter{Status: q.Get("status"), Query: strings.TrimSpace(q.Get("q"))}
	if f.Status != "" && !statuses[f.Status] {
		return apperr.Validation(map[string]string{"status": "must be one of: todo, in_progress, done"})
	}
	pg := pagination.Parse(r)
	items, total, err := h.svc.List(r.Context(), p, f, q.Get("scope") == "all", pg)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, pagination.NewResponse(items, pg, total))
	return nil
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	var req CreateRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	it, err := h.svc.Create(r.Context(), p, req)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusCreated, it)
	return nil
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	it, err := h.svc.Get(r.Context(), p, id)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, it)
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
	var req UpdateRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	it, err := h.svc.Update(r.Context(), p, id, req)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, it)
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
