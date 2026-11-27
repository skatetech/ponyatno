-- name: CreateRagDocument :one
INSERT INTO rag_documents (owner_id, collection, file_id, name) VALUES ($1, $2, $3, $4) RETURNING *;

-- name: GetRagDocument :one
SELECT * FROM rag_documents WHERE id = $1;

-- name: ListRagDocuments :many
SELECT * FROM rag_documents
WHERE (sqlc.narg('owner_id')::uuid IS NULL OR owner_id = sqlc.narg('owner_id'))
  AND (sqlc.arg('collection')::text = '' OR collection = sqlc.arg('collection'))
ORDER BY created_at DESC, id
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- name: CountRagDocuments :one
SELECT count(*) FROM rag_documents
WHERE (sqlc.narg('owner_id')::uuid IS NULL OR owner_id = sqlc.narg('owner_id'))
  AND (sqlc.arg('collection')::text = '' OR collection = sqlc.arg('collection'));

-- name: SetRagDocumentStatus :one
UPDATE rag_documents SET status = $2, error = $3, chunk_count = $4, updated_at = now()
WHERE id = $1 RETURNING *;

-- name: SetRagDocumentJob :exec
UPDATE rag_documents SET job_id = $2 WHERE id = $1;

-- name: DeleteRagDocument :execrows
DELETE FROM rag_documents WHERE id = $1;
