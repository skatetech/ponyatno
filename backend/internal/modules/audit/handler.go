package audit

import (
	"net/http"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
)

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func parseFilter(r *http.Request) (Filter, error) {
	q := r.URL.Query()
	f := Filter{Action: q.Get("action"), ResourceType: q.Get("resource_type"),
		ResourceID: q.Get("resource_id"), Result: q.Get("result")}
	if f.Result != "" && f.Result != Success && f.Result != Failure {
		return f, apperr.Validation(map[string]string{"result": "must be success or failure"})
	}
	if v := q.Get("actor_id"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			return f, apperr.Validation(map[string]string{"actor_id": "must be a UUID"})
		}
		f.ActorID = &id
	}
	for name, dst := range map[string]**time.Time{"from": &f.From, "to": &f.To} {
		if v := q.Get(name); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return f, apperr.Validation(map[string]string{name: "must be RFC3339, e.g. 2026-01-02T15:04:05Z"})
			}
			*dst = &t
		}
	}
	return f, nil
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) error {
	f, err := parseFilter(r)
	if err != nil {
		return err
	}
	p := pagination.Parse(r)
	items, total, err := h.svc.List(r.Context(), f, p)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, pagination.NewResponse(items, p, total))
	return nil
}

// listMine shows the caller's own actions; no extra permission needed.
func (h *Handler) listMine(w http.ResponseWriter, r *http.Request) error {
	pr, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	f, err := parseFilter(r)
	if err != nil {
		return err
	}
	f.ActorID = &pr.UserID
	p := pagination.Parse(r)
	items, total, err := h.svc.List(r.Context(), f, p)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, pagination.NewResponse(items, p, total))
	return nil
}
