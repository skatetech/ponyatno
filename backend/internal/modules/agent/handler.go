package agent

import (
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/platform/sse"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
)

// Handler is the agent controller: HTTP in, service calls, JSON/SSE out.
type Handler struct {
	svc *Service
	sse *sse.Limiter
}

func NewHandler(svc *Service, limiter *sse.Limiter) *Handler { return &Handler{svc: svc, sse: limiter} }

// chat starts an execution and waits for its result (or for an approval
// request). The execution keeps running if the client goes away.
func (h *Handler) chat(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	var req ChatRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	ex, err := h.svc.Chat(r.Context(), p, req)
	if err != nil {
		return err
	}
	resp, err := h.svc.Wait(r.Context(), p, ex.ID)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, resp)
	return nil
}

// chatStream starts an execution and streams its events (SSE, ADR 0019).
// Problems found before the stream opens are normal HTTP errors. The
// stream ends with `done` or `paused`; a client that disconnects can
// reattach with GET /agent/executions/{id}/events?after=<last id>.
func (h *Handler) chatStream(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	var req ChatRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	release, err := h.sse.Acquire(p.UserID.String())
	if err != nil {
		return err
	}
	defer release()
	ex, err := h.svc.Chat(r.Context(), p, req)
	if err != nil {
		return err
	}
	return h.stream(w, r, ex.ID, 0)
}

func (h *Handler) events(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	if _, err := h.svc.Execution(r.Context(), p, id); err != nil {
		return err
	}
	var after int64
	if v := r.URL.Query().Get("after"); v != "" {
		if after, err = strconv.ParseInt(v, 10, 64); err != nil || after < 0 {
			return apperr.Validation(map[string]string{"after": "must be a non-negative event id"})
		}
	} else if v := r.Header.Get("Last-Event-ID"); v != "" {
		after, _ = strconv.ParseInt(v, 10, 64)
	}
	release, err := h.sse.Acquire(p.UserID.String())
	if err != nil {
		return err
	}
	defer release()
	return h.stream(w, r, id, after)
}

func (h *Handler) stream(w http.ResponseWriter, r *http.Request, id uuid.UUID, after int64) error {
	stream, err := sse.Start(w, r)
	if err != nil {
		return err
	}
	defer stream.Close()
	if err := h.svc.Tail(stream.Context(), id, after, func(ev Event) error {
		return stream.Send(ev.Type, ev)
	}); err != nil && stream.Context().Err() == nil {
		ae := apperr.From(err)
		_ = stream.Send(EventError, map[string]string{"code": ae.Code, "message": ae.Message})
	}
	return nil
}

func (h *Handler) listConversations(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	pg := pagination.Parse(r)
	list, total, err := h.svc.ListConversations(r.Context(), p, pg)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, pagination.NewResponse(list, pg, total))
	return nil
}

func (h *Handler) createConversation(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	var req CreateConversationRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	c, err := h.svc.CreateConversation(r.Context(), p, req)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusCreated, c)
	return nil
}

func (h *Handler) getConversation(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	d, err := h.svc.GetConversation(r.Context(), p, id)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, d)
	return nil
}

func (h *Handler) deleteConversation(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	if err := h.svc.DeleteConversation(r.Context(), p, id); err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}

func (h *Handler) getExecution(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	res, err := h.svc.Result(r.Context(), p, id)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, res)
	return nil
}

func (h *Handler) cancelExecution(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	ex, err := h.svc.Cancel(r.Context(), p, id)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, ex)
	return nil
}

func (h *Handler) listApprovals(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	pg := pagination.Parse(r)
	status := r.URL.Query().Get("status")
	if _, set := r.URL.Query()["status"]; !set {
		status = ApprovalPending
	}
	if status == "all" {
		status = ""
	}
	list, total, err := h.svc.ListApprovals(r.Context(), p, status, pg)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, pagination.NewResponse(list, pg, total))
	return nil
}

func (h *Handler) decide(approve bool) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		p, err := httpx.Principal(r)
		if err != nil {
			return err
		}
		id, err := httpx.UUIDParam(r, "id")
		if err != nil {
			return err
		}
		var req DecisionRequest
		if err := httpx.Decode(r, &req); err != nil {
			return err
		}
		a, err := h.svc.Decide(r.Context(), p, id, approve, req)
		if err != nil {
			return err
		}
		httpx.JSON(w, http.StatusOK, a)
		return nil
	}
}

func (h *Handler) listMemory(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	pg := pagination.Parse(r)
	q := r.URL.Query().Get("q")
	if len(q) > 200 {
		return apperr.Validation(map[string]string{"q": "must be at most 200 characters"})
	}
	list, total, err := h.svc.ListMemory(r.Context(), p, q, pg)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, pagination.NewResponse(list, pg, total))
	return nil
}

func (h *Handler) approveMemory(w http.ResponseWriter, r *http.Request) error {
	return h.reviewMemory(w, r, true)
}

func (h *Handler) rejectMemory(w http.ResponseWriter, r *http.Request) error {
	return h.reviewMemory(w, r, false)
}

func (h *Handler) reviewMemory(w http.ResponseWriter, r *http.Request, approve bool) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	var mem Memory
	if approve {
		mem, err = h.svc.ApproveMemory(r.Context(), p, id)
	} else {
		mem, err = h.svc.RejectMemory(r.Context(), p, id)
	}
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, mem)
	return nil
}

func (h *Handler) deleteMemory(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	if err := h.svc.DeleteMemory(r.Context(), p, id); err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}

func (h *Handler) config(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, h.svc.ConfigView(p))
	return nil
}

func (h *Handler) resetMemory(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	if err := h.svc.ResetMemory(r.Context(), p); err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}
