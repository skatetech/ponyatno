-- name: CreateItem :one
INSERT INTO items (owner_id, title, description, status) VALUES ($1, $2, $3, $4) RETURNING *;

-- name: GetItem :one
SELECT * FROM items WHERE id = $1;

-- name: ListItems :many
SELECT * FROM items
WHERE (sqlc.narg('owner_id')::uuid IS NULL OR owner_id = sqlc.narg('owner_id'))
  AND (sqlc.arg('status')::text = '' OR status = sqlc.arg('status'))
  AND (sqlc.arg('q')::text = '' OR title ILIKE '%' || sqlc.arg('q') || '%')
ORDER BY created_at DESC, id
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- name: CountItems :one
SELECT count(*) FROM items
WHERE (sqlc.narg('owner_id')::uuid IS NULL OR owner_id = sqlc.narg('owner_id'))
  AND (sqlc.arg('status')::text = '' OR status = sqlc.arg('status'))
  AND (sqlc.arg('q')::text = '' OR title ILIKE '%' || sqlc.arg('q') || '%');

-- name: UpdateItem :one
UPDATE items SET title = $2, description = $3, status = $4, updated_at = now() WHERE id = $1 RETURNING *;

-- name: DeleteItem :execrows
DELETE FROM items WHERE id = $1;
