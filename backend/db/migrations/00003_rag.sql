-- +goose Up
CREATE TABLE rag_documents (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    collection  text NOT NULL DEFAULT 'default',
    file_id     uuid REFERENCES files (id) ON DELETE SET NULL,
    name        text NOT NULL,
    status      text NOT NULL DEFAULT 'processing' CHECK (status IN ('processing', 'ready', 'failed')),
    error       text NOT NULL DEFAULT '',
    chunk_count integer NOT NULL DEFAULT 0,
    job_id      uuid,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX rag_documents_owner_idx ON rag_documents (owner_id, created_at DESC);

-- embedding has no fixed dimension so any embedding model works without a
-- migration (see ADR 0011). Search is exact and filtered by owner + dims.
CREATE TABLE rag_chunks (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    document_id uuid NOT NULL REFERENCES rag_documents (id) ON DELETE CASCADE,
    owner_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    collection  text NOT NULL DEFAULT 'default',
    idx         integer NOT NULL,
    content     text NOT NULL,
    embedding   vector NOT NULL,
    dims        integer NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX rag_chunks_owner_idx ON rag_chunks (owner_id, collection, dims);
CREATE INDEX rag_chunks_document_idx ON rag_chunks (document_id);

-- +goose Down
DROP TABLE rag_chunks, rag_documents;
