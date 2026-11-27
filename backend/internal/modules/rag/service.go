package rag

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"boilerplate/internal/modules/ai"
	"boilerplate/internal/modules/audit"
	"boilerplate/internal/modules/files"
	"boilerplate/internal/modules/jobs"
	"boilerplate/internal/platform/lock"
	"boilerplate/internal/platform/queue"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
	"boilerplate/internal/shared/reqctx"
)

type Repository interface {
	Create(ctx context.Context, owner uuid.UUID, collection string, fileID uuid.UUID, name string) (Document, error)
	Get(ctx context.Context, id uuid.UUID) (Document, error)
	List(ctx context.Context, owner *uuid.UUID, collection string, p pagination.Params) ([]Document, int64, error)
	SetStatus(ctx context.Context, id uuid.UUID, status, errMsg string, chunks int) (Document, error)
	SetJob(ctx context.Context, id, jobID uuid.UUID) error
	Delete(ctx context.Context, id uuid.UUID) error
}

// FileStore is what RAG needs from the files module.
type FileStore interface {
	Upload(ctx context.Context, p *reqctx.Principal, name string, r io.Reader, allowedExt ...string) (files.File, error)
	OpenInternal(ctx context.Context, id uuid.UUID) (files.File, io.ReadCloser, error)
	DeleteInternal(ctx context.Context, f files.File) error
}

// JobQueue is what RAG needs from the jobs module.
type JobQueue interface {
	Enqueue(ctx context.Context, owner *uuid.UUID, taskType string, payload any, opts ...queue.Option) (jobs.Job, error)
}

type Options struct {
	TopK       int
	MinScore   float64 // hits below this cosine similarity are dropped
	EmbedBatch int
	LockTTL    time.Duration
}

type Service struct {
	repo     Repository
	files    FileStore
	jobs     JobQueue
	chunker  Chunker
	embedder Embedder
	store    VectorStore
	locker   lock.Locker
	audit    audit.Recorder
	opt      Options
	// invalidateShared is called when a shared-corpus document changes, so
	// downstream caches (e.g. the appeal semantic cache) can be flushed.
	invalidateShared func(context.Context, string)
}

// SetSharedInvalidator registers a callback fired on shared-corpus changes.
func (s *Service) SetSharedInvalidator(f func(context.Context, string)) { s.invalidateShared = f }

func (s *Service) corpusChanged(ctx context.Context, collection string) {
	if SharedCollections[collection] && s.invalidateShared != nil {
		s.invalidateShared(ctx, collection)
	}
}

func NewService(repo Repository, fs FileStore, jq JobQueue, chunker Chunker, embedder Embedder, store VectorStore,
	locker lock.Locker, rec audit.Recorder, opt Options) *Service {
	if opt.TopK <= 0 {
		opt.TopK = 4
	}
	if opt.EmbedBatch <= 0 {
		opt.EmbedBatch = 32
	}
	if opt.LockTTL <= 0 {
		opt.LockTTL = 2 * time.Minute
	}
	return &Service{repo: repo, files: fs, jobs: jq, chunker: chunker, embedder: embedder, store: store,
		locker: locker, audit: rec, opt: opt}
}

type ingestPayload struct {
	DocumentID uuid.UUID `json:"document_id"`
}

// RegisterJobs wires ingestion into the queue.
func (s *Service) RegisterJobs(j *jobs.Service) {
	j.Register(TaskIngest, s.ingest, queue.MaxRetry(3), queue.Timeout(10*time.Minute))
}

// Upload stores the file, creates the document in `processing` state and
// enqueues ingestion. The HTTP request returns immediately.
func (s *Service) Upload(ctx context.Context, p *reqctx.Principal, name string, r io.Reader, collection string) (Document, error) {
	if collection == "" {
		collection = DefaultCollection
	}
	if !collectionRe.MatchString(collection) {
		return Document{}, apperr.Validation(map[string]string{"collection": "letters, digits, '-' and '_' only"})
	}
	// The shared MFC corpus is public reference data readable across owners;
	// only administrators may write to it, so a user cannot publish private
	// documents into it (or poison another user's pipeline).
	if SharedCollections[collection] && !p.Can(PermManageAny) {
		return Document{}, apperr.MissingPermission(PermManageAny)
	}
	f, err := s.files.Upload(ctx, p, name, r, Extensions...)
	if err != nil {
		return Document{}, err
	}
	doc, err := s.repo.Create(ctx, p.UserID, collection, f.ID, f.OriginalName)
	if err != nil {
		_ = s.files.DeleteInternal(ctx, f)
		return Document{}, err
	}
	job, err := s.jobs.Enqueue(ctx, &p.UserID, TaskIngest, ingestPayload{DocumentID: doc.ID})
	if err != nil {
		// No stub success: the document is visibly failed and the caller gets the error.
		_, _ = s.repo.SetStatus(context.WithoutCancel(ctx), doc.ID, StatusFailed, "could not enqueue indexing: "+apperr.From(err).Message, 0)
		return Document{}, err
	}
	if err := s.repo.SetJob(ctx, doc.ID, job.ID); err != nil {
		return Document{}, err
	}
	doc.JobID = &job.ID
	s.audit.Record(ctx, audit.Event{Action: "rag.upload", ResourceType: "document", ResourceID: doc.ID.String(),
		Metadata: map[string]any{"name": doc.Name, "collection": collection, "size": f.Size}})
	return doc, nil
}

// ingest is the queue handler: extract → chunk → embed → store.
func (s *Service) ingest(ctx context.Context, run *jobs.Run) (any, error) {
	var in ingestPayload
	if err := run.Decode(&in); err != nil {
		return nil, err
	}
	var chunks int
	// One worker per document, even with many worker replicas.
	err := lock.With(ctx, s.locker, "rag:doc:"+in.DocumentID.String(), s.opt.LockTTL, func(ctx context.Context) (err error) {
		chunks, err = s.process(ctx, in.DocumentID, run)
		return err
	})
	if errors.Is(err, lock.ErrNotAcquired) {
		return nil, errors.New("document is already being processed by another worker")
	}
	if err != nil {
		// Mark the document failed only when the queue will not retry.
		if queue.InfoFrom(ctx).Last() || errors.Is(err, queue.ErrSkipRetry) {
			msg := strings.TrimPrefix(err.Error(), queue.ErrSkipRetry.Error()+": ")
			_, _ = s.repo.SetStatus(context.WithoutCancel(ctx), in.DocumentID, StatusFailed, msg, 0)
		}
		return nil, err
	}
	return map[string]any{"document_id": in.DocumentID, "chunks": chunks}, nil
}

func (s *Service) process(ctx context.Context, id uuid.UUID, run *jobs.Run) (int, error) {
	doc, err := s.repo.Get(ctx, id)
	if err != nil {
		if apperr.Is(err, "not_found") {
			return 0, fmt.Errorf("%w: document was deleted", queue.ErrSkipRetry)
		}
		return 0, err
	}
	if doc.FileID == nil {
		return 0, fmt.Errorf("%w: source file is missing", queue.ErrSkipRetry)
	}
	run.Progress(5, "reading file")
	f, rc, err := s.files.OpenInternal(ctx, *doc.FileID)
	if err != nil {
		return 0, fmt.Errorf("%w: source file is missing", queue.ErrSkipRetry)
	}
	text, err := ExtractText(f.OriginalName, rc)
	_ = rc.Close()
	if err != nil {
		return 0, err
	}
	run.Progress(15, "splitting into fragments")
	parts := s.chunker.Split(text)
	if len(parts) == 0 {
		return 0, fmt.Errorf("%w: no text found in the document (scanned PDFs need OCR)", queue.ErrSkipRetry)
	}
	chunks := make([]Chunk, len(parts))
	for start := 0; start < len(parts); start += s.opt.EmbedBatch {
		end := min(start+s.opt.EmbedBatch, len(parts))
		vectors, err := s.embedder.Embed(ctx, parts[start:end])
		if err != nil {
			if apperr.Is(err, "ai_not_configured") {
				return 0, fmt.Errorf("%w: %s", queue.ErrSkipRetry, apperr.From(err).Message)
			}
			return 0, err
		}
		if len(vectors) != end-start {
			return 0, errors.New("embedding provider returned a wrong number of vectors")
		}
		for i, v := range vectors {
			chunks[start+i] = Chunk{Index: start + i, Content: parts[start+i], Embedding: v}
		}
		run.Progress(15+80*end/len(parts), fmt.Sprintf("embedded %d of %d fragments", end, len(parts)))
	}
	if err := s.store.Replace(ctx, doc, chunks); err != nil {
		return 0, err
	}
	if _, err := s.repo.SetStatus(ctx, id, StatusReady, "", len(chunks)); err != nil {
		return 0, err
	}
	s.corpusChanged(ctx, doc.Collection)
	return len(chunks), nil
}

func (s *Service) authorize(p *reqctx.Principal, doc Document) error {
	if doc.OwnerID != p.UserID && !p.Can(PermManageAny) {
		return apperr.NotFound("document")
	}
	return nil
}

func (s *Service) Get(ctx context.Context, p *reqctx.Principal, id uuid.UUID) (Document, error) {
	doc, err := s.repo.Get(ctx, id)
	if err != nil {
		return Document{}, err
	}
	return doc, s.authorize(p, doc)
}

func (s *Service) List(ctx context.Context, p *reqctx.Principal, collection string, all bool, pg pagination.Params) ([]Document, int64, error) {
	var owner *uuid.UUID
	if !all || !p.Can(PermManageAny) {
		owner = &p.UserID
	}
	return s.repo.List(ctx, owner, collection, pg)
}

func (s *Service) Delete(ctx context.Context, p *reqctx.Principal, id uuid.UUID) error {
	doc, err := s.Get(ctx, p, id)
	if err != nil {
		return err
	}
	if err := s.repo.Delete(ctx, id); err != nil { // chunks go with it (ON DELETE CASCADE)
		return err
	}
	s.corpusChanged(ctx, doc.Collection)
	if doc.FileID != nil {
		if f, rc, err := s.files.OpenInternal(ctx, *doc.FileID); err == nil {
			_ = rc.Close()
			_ = s.files.DeleteInternal(ctx, f)
		}
	}
	s.audit.Record(ctx, audit.Event{Action: "rag.delete", ResourceType: "document", ResourceID: id.String(),
		Metadata: map[string]any{"name": doc.Name}})
	return nil
}

func snippet(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= 280 {
		return s
	}
	return string([]rune(s)[:280]) + "…"
}

// Retrieve implements ai.Retriever: the principal only ever searches their own documents.
func (s *Service) Retrieve(ctx context.Context, p *reqctx.Principal, query, collection string, topK int) ([]ai.Citation, error) {
	if topK <= 0 {
		topK = s.opt.TopK
	}
	vectors, err := s.embedder.Embed(ctx, []string{query})
	if err != nil {
		return nil, err
	}
	if len(vectors) != 1 {
		return nil, errors.New("embedding provider returned no vector")
	}
	hits, err := s.store.Search(ctx, Query{OwnerID: p.UserID, Collection: collection, Embedding: vectors[0], TopK: topK})
	if err != nil {
		return nil, err
	}
	out := make([]ai.Citation, 0, len(hits))
	for _, h := range hits {
		if h.Score < s.opt.MinScore {
			continue
		}
		out = append(out, ai.Citation{DocumentID: h.DocumentID, DocumentName: h.DocumentName, ChunkID: h.ChunkID,
			ChunkIndex: h.Index, Snippet: snippet(h.Content), Score: h.Score, Content: h.Content})
	}
	return out, nil
}

// SharedCollections are the reserved MFC corpus collections searchable across
// all owners. Anything else stays private to its owner.
var SharedCollections = map[string]bool{"laws": true, "templates": true, "faq": true}

type sharedSearcher interface {
	SearchShared(ctx context.Context, q Query) ([]Hit, error)
}

// RetrieveShared searches the shared regional corpus (laws/templates/faq).
// It does not require rag:read on the caller because the corpus is public
// reference data, not user documents; the pipeline runs it on behalf of the
// appeal owner.
func (s *Service) RetrieveShared(ctx context.Context, query, collection string, topK int) ([]ai.Citation, error) {
	if !SharedCollections[collection] {
		return nil, apperr.Validation(map[string]string{"collection": "must be one of: laws, templates, faq"})
	}
	ss, ok := s.store.(sharedSearcher)
	if !ok {
		return nil, apperr.Unavailable("rag_shared_unavailable", "the vector store does not support shared search")
	}
	if topK <= 0 {
		topK = s.opt.TopK
	}
	vectors, err := s.embedder.Embed(ctx, []string{query})
	if err != nil {
		return nil, err
	}
	if len(vectors) != 1 {
		return nil, errors.New("embedding provider returned no vector")
	}
	hits, err := ss.SearchShared(ctx, Query{Collection: collection, Embedding: vectors[0], TopK: topK})
	if err != nil {
		return nil, err
	}
	out := make([]ai.Citation, 0, len(hits))
	for _, h := range hits {
		if h.Score < s.opt.MinScore {
			continue
		}
		out = append(out, ai.Citation{DocumentID: h.DocumentID, DocumentName: h.DocumentName, ChunkID: h.ChunkID,
			ChunkIndex: h.Index, Snippet: snippet(h.Content), Score: h.Score, Content: h.Content})
	}
	return out, nil
}
