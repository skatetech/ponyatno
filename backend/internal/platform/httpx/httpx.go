// Package httpx holds JSON request/response helpers shared by all handlers.
package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
)

type errorBody struct {
	Error errorPayload `json:"error"`
}

type errorPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func NoContent(w http.ResponseWriter) { w.WriteHeader(http.StatusNoContent) }

// Error writes the unified error envelope. Unknown errors become 500 and are logged.
func Error(w http.ResponseWriter, r *http.Request, err error) {
	ae := apperr.From(err)
	if ae.Status >= 500 && ae.Status != http.StatusServiceUnavailable && ae.Status != http.StatusNotImplemented {
		slog.ErrorContext(r.Context(), "request failed",
			"error", err.Error(), "request_id", reqctx.MetaFrom(r.Context()).RequestID,
			"method", r.Method, "path", r.URL.Path)
	}
	if ae.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(ae.RetryAfter))
	}
	JSON(w, ae.Status, errorBody{Error: errorPayload{Code: ae.Code, Message: ae.Message, Details: ae.Details}})
}

// Validator is implemented by request DTOs. It returns field -> message.
type Validator interface {
	Validate() map[string]string
}

// Decode parses a JSON body into dst and runs Validate when implemented.
func Decode(r *http.Request, dst any) error {
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		switch {
		case errors.As(err, &maxErr):
			return apperr.New(http.StatusRequestEntityTooLarge, "body_too_large", "request body too large")
		case errors.Is(err, io.EOF):
			return apperr.BadRequest("request body is empty")
		default:
			return apperr.BadRequest("invalid JSON body")
		}
	}
	if v, ok := dst.(Validator); ok {
		if fields := v.Validate(); len(fields) > 0 {
			return apperr.Validation(fields)
		}
	}
	return nil
}

// UUIDParam reads a chi URL param as UUID.
func UUIDParam(r *http.Request, name string) (uuid.UUID, error) {
	id, err := uuid.Parse(chi.URLParam(r, name))
	if err != nil {
		return uuid.Nil, apperr.BadRequest("invalid " + name)
	}
	return id, nil
}

// Principal returns the authenticated principal or 401.
func Principal(r *http.Request) (*reqctx.Principal, error) {
	p := reqctx.PrincipalFrom(r.Context())
	if p == nil {
		return nil, apperr.Unauthorized("authentication required")
	}
	return p, nil
}

// HandlerFunc lets handlers return errors instead of writing them.
type HandlerFunc func(w http.ResponseWriter, r *http.Request) error

func H(fn HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := fn(w, r); err != nil {
			Error(w, r, err)
		}
	}
}
