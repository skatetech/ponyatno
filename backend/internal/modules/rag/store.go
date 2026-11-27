package rag

import (
	"context"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"boilerplate/internal/platform/db"
)

// PgVectorStore keeps embeddings in Postgres (pgvector). Vectors are sent as
// text literals and cast with ::vector, so no driver type registration is
// needed. Search is exact cosine similarity over the owner's rows; see ADR
// 0011 for when to add an HNSW index.
type PgVectorStore struct{ pool *pgxpool.Pool }

func NewPgVectorStore(pool *pgxpool.Pool) *PgVectorStore { return &PgVectorStore{pool: pool} }

func vectorLiteral(v []float32) string {
	var b strings.Builder
	b.Grow(len(v) * 10)
	b.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(x), 'g', -1, 32))
	}
	b.WriteByte(']')
	return b.String()
}

// Replace atomically swaps all chunks of a document (idempotent re-ingestion).
func (s *PgVectorStore) Replace(ctx context.Context, doc Document, chunks []Chunk) error {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM rag_chunks WHERE document_id = $1`, doc.ID); err != nil {
			return err
		}
		batch := &pgx.Batch{}
		for _, c := range chunks {
			batch.Queue(`INSERT INTO rag_chunks (document_id, owner_id, collection, idx, content, embedding, dims)
				VALUES ($1, $2, $3, $4, $5, $6::vector, $7)`,
				doc.ID, doc.OwnerID, doc.Collection, c.Index, c.Content, vectorLiteral(c.Embedding), len(c.Embedding))
		}
		return tx.SendBatch(ctx, batch).Close()
	})
}

// SearchShared searches a reserved shared collection across all owners (the
// MFC regional corpus). The caller must restrict collection to the shared
// allowlist; private collections are never searched here.
func (s *PgVectorStore) SearchShared(ctx context.Context, q Query) ([]Hit, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT c.id, c.document_id, d.name, c.idx, c.content, 1 - (c.embedding <=> $1::vector) AS score
		FROM rag_chunks c
		JOIN rag_documents d ON d.id = c.document_id
		WHERE c.dims = $2 AND d.status = 'ready' AND c.collection = $3
		ORDER BY c.embedding <=> $1::vector
		LIMIT $4`,
		vectorLiteral(q.Embedding), len(q.Embedding), q.Collection, q.TopK)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Hit
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.ChunkID, &h.DocumentID, &h.DocumentName, &h.Index, &h.Content, &h.Score); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *PgVectorStore) Search(ctx context.Context, q Query) ([]Hit, error) {
	// dims filter: vectors from another embedding model are not comparable.
	rows, err := s.pool.Query(ctx, `
		SELECT c.id, c.document_id, d.name, c.idx, c.content, 1 - (c.embedding <=> $1::vector) AS score
		FROM rag_chunks c
		JOIN rag_documents d ON d.id = c.document_id
		WHERE c.owner_id = $2 AND c.dims = $3 AND d.status = 'ready'
		  AND ($4 = '' OR c.collection = $4)
		ORDER BY c.embedding <=> $1::vector
		LIMIT $5`,
		vectorLiteral(q.Embedding), q.OwnerID, len(q.Embedding), q.Collection, q.TopK)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Hit
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.ChunkID, &h.DocumentID, &h.DocumentName, &h.Index, &h.Content, &h.Score); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
