-- name: InsertAudit :exec
INSERT INTO audit_log (actor_id, actor_email, action, resource_type, resource_id, metadata, ip, user_agent, request_id, result, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11);

-- name: ListAudit :many
SELECT * FROM audit_log
WHERE (sqlc.narg('actor_id')::uuid IS NULL OR actor_id = sqlc.narg('actor_id'))
  AND (sqlc.arg('action')::text = '' OR action LIKE sqlc.arg('action') || '%')
  AND (sqlc.arg('resource_type')::text = '' OR resource_type = sqlc.arg('resource_type'))
  AND (sqlc.arg('resource_id')::text = '' OR resource_id = sqlc.arg('resource_id'))
  AND (sqlc.arg('result')::text = '' OR result = sqlc.arg('result'))
  AND (sqlc.narg('from_time')::timestamptz IS NULL OR created_at >= sqlc.narg('from_time'))
  AND (sqlc.narg('to_time')::timestamptz IS NULL OR created_at <= sqlc.narg('to_time'))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- name: CountAudit :one
SELECT count(*) FROM audit_log
WHERE (sqlc.narg('actor_id')::uuid IS NULL OR actor_id = sqlc.narg('actor_id'))
  AND (sqlc.arg('action')::text = '' OR action LIKE sqlc.arg('action') || '%')
  AND (sqlc.arg('resource_type')::text = '' OR resource_type = sqlc.arg('resource_type'))
  AND (sqlc.arg('resource_id')::text = '' OR resource_id = sqlc.arg('resource_id'))
  AND (sqlc.arg('result')::text = '' OR result = sqlc.arg('result'))
  AND (sqlc.narg('from_time')::timestamptz IS NULL OR created_at >= sqlc.narg('from_time'))
  AND (sqlc.narg('to_time')::timestamptz IS NULL OR created_at <= sqlc.narg('to_time'));
