-- name: CreateJob :one
INSERT INTO jobs (id, type, owner_id, payload) VALUES ($1, $2, $3, $4) RETURNING *;

-- name: GetJob :one
SELECT * FROM jobs WHERE id = $1;

-- name: ListJobs :many
SELECT * FROM jobs
WHERE (sqlc.narg('owner_id')::uuid IS NULL OR owner_id = sqlc.narg('owner_id'))
  AND (sqlc.arg('status')::text = '' OR status = sqlc.arg('status'))
  AND (sqlc.arg('type')::text = '' OR type = sqlc.arg('type'))
ORDER BY created_at DESC, id
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- name: CountJobs :one
SELECT count(*) FROM jobs
WHERE (sqlc.narg('owner_id')::uuid IS NULL OR owner_id = sqlc.narg('owner_id'))
  AND (sqlc.arg('status')::text = '' OR status = sqlc.arg('status'))
  AND (sqlc.arg('type')::text = '' OR type = sqlc.arg('type'));

-- name: MarkJobRunning :one
UPDATE jobs SET status = 'running', attempts = attempts + 1, error = '',
    started_at = COALESCE(started_at, now()), updated_at = now()
WHERE id = $1 AND status IN ('queued', 'retrying', 'running') RETURNING *;

-- name: UpdateJobProgress :one
UPDATE jobs SET progress = $2, message = $3, updated_at = now() WHERE id = $1 RETURNING *;

-- name: MarkJobSucceeded :one
UPDATE jobs SET status = 'succeeded', progress = 100, result = $2, error = '',
    finished_at = now(), updated_at = now()
WHERE id = $1 RETURNING *;

-- name: MarkJobFailed :one
UPDATE jobs SET status = $2, error = $3, updated_at = now(),
    finished_at = CASE WHEN $2 = 'failed' THEN now() ELSE NULL END
WHERE id = $1 RETURNING *;

-- name: DeleteOldJobs :execrows
DELETE FROM jobs WHERE finished_at IS NOT NULL AND finished_at < $1;
