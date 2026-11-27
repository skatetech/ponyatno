package files

import (
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"

	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
)

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// FormFile streams the first "file" part of a multipart request without
// buffering it in memory or on disk. Text fields seen before it are returned.
func FormFile(r *http.Request) (part *multipart.Part, fields map[string]string, err error) {
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, nil, apperr.BadRequest("expected multipart/form-data with a 'file' field")
	}
	fields = map[string]string{}
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return nil, nil, apperr.Validation(map[string]string{"file": "is required"})
		}
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				return nil, nil, apperr.New(http.StatusRequestEntityTooLarge, "file_too_large", "upload is too large")
			}
			return nil, nil, apperr.BadRequest("malformed multipart body")
		}
		if p.FormName() == "file" {
			return p, fields, nil
		}
		b, _ := io.ReadAll(io.LimitReader(p, 1024))
		fields[p.FormName()] = string(b)
	}
}

func (h *Handler) upload(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	part, _, err := FormFile(r)
	if err != nil {
		return err
	}
	defer func() { _ = part.Close() }()
	f, err := h.svc.Upload(r.Context(), p, part.FileName(), part)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusCreated, f)
	return nil
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	pg := pagination.Parse(r)
	items, total, err := h.svc.List(r.Context(), p, r.URL.Query().Get("scope") == "all", pg)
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
	f, err := h.svc.Get(r.Context(), p, id)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, f)
	return nil
}

func (h *Handler) content(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	id, err := httpx.UUIDParam(r, "id")
	if err != nil {
		return err
	}
	f, rc, err := h.svc.Open(r.Context(), p, id)
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()
	// Always download: never let the browser render user content on our origin.
	w.Header().Set("Content-Type", f.Mime)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.OriginalName}))
	w.Header().Set("Content-Length", strconv.FormatInt(f.Size, 10))
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = io.Copy(w, rc)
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
