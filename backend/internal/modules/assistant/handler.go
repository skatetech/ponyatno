package assistant

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/shared/apperr"
)

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) listItems(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	list := chi.URLParam(r, "list")
	items, err := h.svc.ListItems(r.Context(), p, list, r.URL.Query().Get("include_done") == "true")
	if err != nil {
		return err
	}
	if items == nil {
		items = []ListItem{}
	}
	httpx.JSON(w, http.StatusOK, items)
	return nil
}

func (h *Handler) createItem(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	var req CreateItemRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	if errs := req.Validate(); len(errs) > 0 {
		return apperr.Validation(errs)
	}
	it, err := h.svc.CreateItem(r.Context(), p, req)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusCreated, it)
	return nil
}

func (h *Handler) updateItem(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	var req UpdateItemRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	if errs := req.Validate(); len(errs) > 0 {
		return apperr.Validation(errs)
	}
	it, err := h.svc.UpdateItem(r.Context(), p, id, req)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, it)
	return nil
}

func (h *Handler) deleteItem(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	if err := h.svc.DeleteItem(r.Context(), p, id); err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}

func (h *Handler) link(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	var req LinkRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	if errs := req.Validate(); len(errs) > 0 {
		return apperr.Validation(errs)
	}
	if _, err := h.svc.LinkByCode(r.Context(), req.Code, p.UserID); err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, h.svc.Status(r.Context(), p))
	return nil
}

func (h *Handler) status(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, h.svc.Status(r.Context(), p))
	return nil
}

func (h *Handler) googleAuthURL(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	url, err := h.svc.GoogleAuthURL(r.Context(), p)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"url": url})
	return nil
}

// googleCallback is public (no bearer token): Google redirects here with code+state.
func (h *Handler) googleCallback(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	if err := h.svc.GoogleCallback(r.Context(), q.Get("code"), q.Get("state")); err != nil {
		http.Redirect(w, r, h.svc.WebURL()+"/assistant?error=google", http.StatusFound)
		return nil
	}
	http.Redirect(w, r, h.svc.WebURL()+"/assistant?connected=1", http.StatusFound)
	return nil
}
