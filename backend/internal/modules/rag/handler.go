package rag

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"boilerplate/internal/modules/ai"
	"boilerplate/internal/modules/files"
	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/platform/middleware"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
)

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) upload(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	// The form is streamed: "collection" must come before "file".
	part, fields, err := files.FormFile(r)
	if err != nil {
		return err
	}
	defer func() { _ = part.Close() }()
	doc, err := h.svc.Upload(r.Context(), p, part.FileName(), part, fields["collection"])
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusAccepted, doc)
	return nil
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	pg := pagination.Parse(r)
	docs, total, err := h.svc.List(r.Context(), p, q.Get("collection"), q.Get("scope") == "all", pg)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, pagination.NewResponse(docs, pg, total))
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
	doc, err := h.svc.Get(r.Context(), p, id)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, doc)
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

func (h *Handler) search(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	var req SearchRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	hits, err := h.svc.Retrieve(r.Context(), p, req.Query, req.Collection, req.TopK)
	if err != nil {
		return err
	}
	if hits == nil {
		hits = []ai.Citation{}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": hits})
	return nil
}

// Routes expects an authenticated router. `uploadLimit` and `searchLimit` are
// the strict limiters for the expensive endpoints.
func (h *Handler) Routes(r chi.Router, uploadLimit, searchLimit func(http.Handler) http.Handler) {
	r.Route("/rag", func(r chi.Router) {
		r.With(middleware.RequirePermission(PermRead)).Get("/documents", httpx.H(h.list))
		r.With(middleware.RequirePermission(PermRead)).Get("/documents/{id}", httpx.H(h.get))
		r.With(middleware.RequirePermission(PermRead), searchLimit).Post("/search", httpx.H(h.search))
		r.With(middleware.RequirePermission(PermIngest), uploadLimit).Post("/documents", httpx.H(h.upload))
		r.With(middleware.RequirePermission(PermIngest)).Delete("/documents/{id}", httpx.H(h.delete))
	})
}

// DisabledRoutes answers every RAG endpoint with an explicit error when
// RAG_ENABLED=false, instead of pretending the feature works.
func DisabledRoutes(r chi.Router) {
	disabled := httpx.H(func(http.ResponseWriter, *http.Request) error {
		return apperr.Unavailable("rag_disabled", "RAG is disabled; set RAG_ENABLED=true")
	})
	r.Route("/rag", func(r chi.Router) {
		r.HandleFunc("/*", disabled)
	})
}
