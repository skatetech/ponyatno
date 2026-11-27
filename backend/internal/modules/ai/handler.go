package ai

import (
	"net/http"

	"boilerplate/internal/modules/jobs"
	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/platform/sse"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/tools"
)

type Handler struct {
	svc  *Service
	jobs *jobs.Service
	sse  *sse.Limiter
}

func NewHandler(svc *Service, j *jobs.Service, limiter *sse.Limiter) *Handler {
	return &Handler{svc: svc, jobs: j, sse: limiter}
}

func (h *Handler) chat(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	var req ChatRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	resp, err := h.svc.Chat(r.Context(), p, req)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, resp)
	return nil
}

// stream implements the SSE protocol of ADR 0009. Problems found before the
// stream opens (config, limits, validation) are normal HTTP errors; anything
// later is an `error` event followed by `done`.
func (h *Handler) stream(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	var req ChatRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	if len(req.ResponseSchema) > 0 {
		return apperr.Validation(map[string]string{"response_schema": "structured output is available on POST /ai/chat only"})
	}
	release, err := h.sse.Acquire(p.UserID.String())
	if err != nil {
		return err
	}
	defer release()
	pre, err := h.svc.Prepare(r.Context(), p, req)
	if err != nil {
		return err
	}
	stream, err := sse.Start(w, r)
	if err != nil {
		return err
	}
	defer stream.Close()

	// stream.Context() is cancelled when the client disconnects, which cancels
	// the provider request and any running tool.
	resp, err := h.svc.Run(stream.Context(), pre, true, func(e Event) { _ = stream.Send(e.Type, e.Data) })
	finish := "stop"
	switch {
	case stream.Context().Err() != nil:
		finish = "cancelled"
	case err != nil:
		ae := apperr.From(err)
		_ = stream.Send(EventError, map[string]string{"code": ae.Code, "message": ae.Message})
		finish = "error"
	case resp != nil:
		finish = resp.FinishReason
	}
	_ = stream.Send(EventDone, map[string]string{"finish_reason": finish})
	return nil
}

func (h *Handler) batch(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	var req BatchRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	job, err := h.svc.StartBatch(r.Context(), h.jobs, p, req)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusAccepted, job)
	return nil
}

func (h *Handler) usage(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	sum, err := h.svc.Usage(r.Context(), p)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, sum)
	return nil
}

func (h *Handler) tools(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	list := h.svc.Tools(p)
	if list == nil {
		list = []tools.Tool{}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": list})
	return nil
}
