package jobs

import (
	"net/http"

	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/platform/sse"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
)

type Handler struct {
	svc *Service
	sse *sse.Limiter
}

func NewHandler(svc *Service, limiter *sse.Limiter) *Handler { return &Handler{svc: svc, sse: limiter} }

func (h *Handler) list(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	f := Filter{Status: q.Get("status"), Type: q.Get("type")}
	switch f.Status {
	case "", StatusQueued, StatusRunning, StatusRetrying, StatusSucceeded, StatusFailed:
	default:
		return apperr.Validation(map[string]string{"status": "unknown status"})
	}
	pg := pagination.Parse(r)
	items, total, err := h.svc.List(r.Context(), p, f, q.Get("scope") == "all", pg)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, pagination.NewResponse(items, pg, total))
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
	job, err := h.svc.Get(r.Context(), p, id)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, job)
	return nil
}

func (h *Handler) startDemo(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	var req DemoRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	job, err := h.svc.StartDemo(r.Context(), p, req)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusAccepted, job)
	return nil
}

// events streams job state as SSE: `event: job` with the job JSON, then `event: done`.
func (h *Handler) events(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	if _, err := h.svc.Get(r.Context(), p, id); err != nil {
		return err
	}
	release, err := h.sse.Acquire(p.UserID.String())
	if err != nil {
		return err
	}
	defer release()
	stream, err := sse.Start(w, r)
	if err != nil {
		return err
	}
	defer stream.Close()
	if err := h.svc.Watch(stream.Context(), p, id, func(j Job) error { return stream.Send("job", j) }); err != nil {
		_ = stream.Send("error", map[string]string{"code": apperr.From(err).Code, "message": apperr.From(err).Message})
	}
	_ = stream.Send("done", map[string]string{})
	return nil
}
