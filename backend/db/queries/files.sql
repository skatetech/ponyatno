-- name: CreateFile :one
INSERT INTO files (id, owner_id, storage_key, original_name, mime, size, sha256)
VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING *;

-- name: GetFile :one
SELECT * FROM files WHERE id = $1;

-- name: DeleteFile :execrows
DELETE FROM files WHERE id = $1;

-- name: ListFiles :many
SELECT * FROM files
WHERE (sqlc.narg('owner_id')::uuid IS NULL OR owner_id = sqlc.narg('owner_id'))
ORDER BY created_at DESC, id
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- name: CountFiles :one
SELECT count(*) FROM files
WHERE (sqlc.narg('owner_id')::uuid IS NULL OR owner_id = sqlc.narg('owner_id'));
