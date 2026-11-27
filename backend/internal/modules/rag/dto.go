// Package rag is a minimal retrieval pipeline: upload → queue → extract →
// chunk → embed → pgvector, plus cosine search with citations. Every stage is
// an interface (Chunker, Embedder, VectorStore, Retriever) so rerank or hybrid
// search can be added without touching the rest.
package rag

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/shared/perm"
)

const (
	PermRead      = "rag:read"
	PermIngest    = "rag:ingest"
	PermManageAny = "rag:manage:any"

	StatusProcessing = "processing"
	StatusReady      = "ready"
	StatusFailed     = "failed"

	TaskIngest = "rag.ingest"

	DefaultCollection = "default"
)

var Permissions = []perm.Def{
	{Name: PermRead, Description: "Search own documents and use them in chat", DefaultRoles: perm.ForUser},
	{Name: PermIngest, Description: "Upload documents for indexing", DefaultRoles: perm.ForUser},
	{Name: PermManageAny, Description: "View and delete documents of all users"},
}

// Extensions accepted for indexing.
var Extensions = []string{".txt", ".md", ".pdf"}

type Document struct {
	ID         uuid.UUID  `json:"id"`
	OwnerID    uuid.UUID  `json:"owner_id"`
	Collection string     `json:"collection"`
	Name       string     `json:"name"`
	Status     string     `json:"status"`
	Error      string     `json:"error"`
	ChunkCount int        `json:"chunk_count"`
	JobID      *uuid.UUID `json:"job_id"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	FileID     *uuid.UUID `json:"-"`
}

type SearchRequest struct {
	Query      string `json:"query"`
	Collection string `json:"collection"`
	TopK       int    `json:"top_k"`
}

var collectionRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func (r *SearchRequest) Validate() map[string]string {
	errs := map[string]string{}
	r.Query = strings.TrimSpace(r.Query)
	if r.Query == "" || len(r.Query) > 4000 {
		errs["query"] = "must be 1-4000 characters"
	}
	if r.Collection != "" && !collectionRe.MatchString(r.Collection) {
		errs["collection"] = "letters, digits, '-' and '_' only"
	}
	if r.TopK < 0 || r.TopK > 20 {
		errs["top_k"] = "must be between 1 and 20"
	}
	return errs
}

// Chunk is a fragment ready to be stored.
type Chunk struct {
	Index     int
	Content   string
	Embedding []float32
}

// Hit is a search result.
type Hit struct {
	ChunkID      uuid.UUID
	DocumentID   uuid.UUID
	DocumentName string
	Index        int
	Content      string
	Score        float64 // cosine similarity
}

type Query struct {
	OwnerID    uuid.UUID
	Collection string // empty = all collections of the owner
	Embedding  []float32
	TopK       int
}

// Chunker splits text into overlapping fragments.
type Chunker interface {
	Split(text string) []string
}

// Embedder turns texts into vectors (implemented by ai.Service).
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// VectorStore persists and searches embeddings (pgvector implementation below).
type VectorStore interface {
	Replace(ctx context.Context, doc Document, chunks []Chunk) error
	Search(ctx context.Context, q Query) ([]Hit, error)
}
