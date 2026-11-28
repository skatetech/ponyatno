-- ---- conversations ----

-- name: CreateAgentConversation :one
INSERT INTO agent_conversations (user_id, title) VALUES ($1, $2) RETURNING *;

-- name: GetAgentConversation :one
SELECT * FROM agent_conversations WHERE id = $1;

-- name: ListAgentConversations :many
SELECT * FROM agent_conversations WHERE user_id = $1
ORDER BY updated_at DESC, id
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- name: CountAgentConversations :one
SELECT count(*) FROM agent_conversations WHERE user_id = $1;

-- name: TouchAgentConversation :exec
UPDATE agent_conversations SET updated_at = now() WHERE id = $1;

-- name: UpdateAgentConversationSummary :exec
UPDATE agent_conversations SET summary = $2, summary_upto = $3, updated_at = now() WHERE id = $1;

-- name: DeleteAgentConversation :execrows
DELETE FROM agent_conversations WHERE id = $1;

-- ---- messages ----

-- name: InsertAgentMessage :one
INSERT INTO agent_messages (conversation_id, execution_id, role, content, tool_calls, tool_call_id, tool_name,
                            tool_error, provider_data, citations)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING *;

-- Messages written by the loop: only while the writer holds the lease, so a
-- process that lost its execution cannot add a second result for a call.
-- name: InsertAgentMessageLeased :one
INSERT INTO agent_messages (conversation_id, execution_id, role, content, tool_calls, tool_call_id, tool_name,
                            tool_error, provider_data, citations)
SELECT sqlc.arg('conversation_id'), sqlc.arg('execution_id'), sqlc.arg('role'), sqlc.arg('content'),
       sqlc.arg('tool_calls'), sqlc.arg('tool_call_id'), sqlc.arg('tool_name'), sqlc.arg('tool_error'),
       sqlc.narg('provider_data'), sqlc.arg('citations')
WHERE EXISTS (SELECT 1 FROM agent_executions e
              WHERE e.id = sqlc.arg('execution_id') AND e.lease_owner = sqlc.arg('owner'))
RETURNING *;

-- name: GetAgentToolResult :one
SELECT * FROM agent_messages
WHERE execution_id = $1 AND role = 'tool' AND tool_call_id = $2
LIMIT 1;

-- name: ListAgentMessages :many
SELECT * FROM agent_messages WHERE conversation_id = $1
ORDER BY seq DESC LIMIT sqlc.arg('lim');

-- Context for the model: finished turns of completed executions plus every
-- message of the current execution. Failed or cancelled turns stay visible in
-- the UI but are not replayed to the model.
-- name: ListAgentContextMessages :many
SELECT m.* FROM agent_messages m
JOIN agent_executions e ON e.id = m.execution_id
WHERE m.conversation_id = sqlc.arg('conversation_id')
  AND m.seq > sqlc.arg('after_seq')
  AND (e.status = 'COMPLETED' OR e.id = sqlc.arg('execution_id'))
ORDER BY m.seq;

-- name: ListAgentExecutionMessages :many
SELECT * FROM agent_messages WHERE execution_id = $1 ORDER BY seq;

-- ---- executions ----

-- name: CreateAgentExecution :one
INSERT INTO agent_executions (conversation_id, user_id, mode, input, options, request_id)
VALUES ($1, $2, $3, $4, $5, $6) RETURNING *;

-- name: GetAgentExecution :one
SELECT * FROM agent_executions WHERE id = $1;

-- name: ListAgentExecutionsByConversation :many
SELECT * FROM agent_executions WHERE conversation_id = $1
ORDER BY created_at DESC LIMIT sqlc.arg('lim');

-- name: CountActiveAgentExecutions :one
SELECT count(*) FROM agent_executions
WHERE user_id = $1 AND status IN ('PENDING', 'RUNNING', 'WAITING_FOR_TOOL');

-- Takes (or renews) the lease of an execution that is ready to run. Fails
-- when another live process holds it or the execution is no longer active.
-- name: AcquireAgentExecutionLease :one
UPDATE agent_executions
SET lease_owner = sqlc.arg('owner'),
    lease_until = now() + make_interval(secs => sqlc.arg('ttl_seconds')::double precision),
    status = CASE WHEN status = 'PENDING' THEN 'RUNNING' ELSE status END,
    started_at = COALESCE(started_at, now()),
    attempts = attempts + 1,
    updated_at = now()
WHERE id = sqlc.arg('id')
  AND status IN ('PENDING', 'RUNNING', 'WAITING_FOR_TOOL')
  AND cancel_requested = false
  AND (lease_until IS NULL OR lease_until < now())
RETURNING *;

-- name: RenewAgentExecutionLease :one
UPDATE agent_executions
SET lease_until = now() + make_interval(secs => sqlc.arg('ttl_seconds')::double precision)
WHERE id = sqlc.arg('id') AND lease_owner = sqlc.arg('owner')
  AND status IN ('RUNNING', 'WAITING_FOR_TOOL')
RETURNING cancel_requested;

-- Writes the mutable state of an execution. Only the lease holder may write,
-- so a process that lost its lease cannot overwrite a recovered execution.
-- name: SaveAgentExecution :execrows
UPDATE agent_executions
SET status = sqlc.arg('status'), mode = sqlc.arg('mode'), current_step = sqlc.arg('current_step'),
    plan = sqlc.arg('plan'), checkpoint = sqlc.arg('checkpoint'), finish_reason = sqlc.arg('finish_reason'),
    input_tokens = sqlc.arg('input_tokens'), output_tokens = sqlc.arg('output_tokens'),
    cost_usd = sqlc.arg('cost_usd'), model = sqlc.arg('model'),
    error_code = sqlc.arg('error_code'), error = sqlc.arg('error'),
    duration_ms = sqlc.arg('duration_ms'), completed_at = sqlc.narg('completed_at'),
    lease_owner = CASE WHEN sqlc.arg('release')::boolean THEN '' ELSE lease_owner END,
    lease_until = CASE WHEN sqlc.arg('release')::boolean THEN NULL ELSE lease_until END,
    updated_at = now()
WHERE id = sqlc.arg('id') AND lease_owner = sqlc.arg('owner');

-- name: RequestAgentExecutionCancel :one
UPDATE agent_executions SET cancel_requested = true, updated_at = now()
WHERE id = $1 AND status IN ('PENDING', 'RUNNING', 'WAITING_FOR_TOOL', 'WAITING_FOR_APPROVAL')
RETURNING *;

-- Cancels an execution nobody is running: parked for approval, not started
-- yet, or with an expired lease.
-- name: CancelIdleAgentExecution :one
UPDATE agent_executions
SET status = 'CANCELLED', finish_reason = 'cancelled', current_step = '', cancel_requested = true,
    completed_at = now(), lease_owner = '', lease_until = NULL, updated_at = now()
WHERE id = $1
  AND (status = 'WAITING_FOR_APPROVAL'
       OR (status IN ('PENDING', 'RUNNING', 'WAITING_FOR_TOOL') AND (lease_until IS NULL OR lease_until < now())))
RETURNING *;

-- name: ResumeParkedAgentExecution :one
UPDATE agent_executions
SET status = 'RUNNING', current_step = 'resuming', lease_owner = '', lease_until = NULL, updated_at = now()
WHERE id = $1 AND status = 'WAITING_FOR_APPROVAL' AND cancel_requested = false
RETURNING *;

-- name: ListStaleAgentExecutions :many
SELECT * FROM agent_executions
WHERE status IN ('PENDING', 'RUNNING', 'WAITING_FOR_TOOL')
  AND ((lease_until IS NOT NULL AND lease_until < now())
       OR (lease_until IS NULL AND updated_at < now() - make_interval(secs => sqlc.arg('grace_seconds')::double precision)))
ORDER BY updated_at
LIMIT sqlc.arg('lim');

-- Marks an abandoned execution as failed (recovery limit reached).
-- name: FailAbandonedAgentExecution :one
UPDATE agent_executions
SET status = 'FAILED', error_code = sqlc.arg('error_code'), error = sqlc.arg('error'), finish_reason = 'error',
    current_step = '', completed_at = now(), lease_owner = '', lease_until = NULL, updated_at = now()
WHERE id = sqlc.arg('id') AND status IN ('PENDING', 'RUNNING', 'WAITING_FOR_TOOL')
  AND (lease_until IS NULL OR lease_until < now())
RETURNING *;

-- ---- events ----

-- name: InsertAgentEvent :one
INSERT INTO agent_events (execution_id, type, data) VALUES ($1, $2, $3) RETURNING *;

-- name: ListAgentEvents :many
SELECT * FROM agent_events WHERE execution_id = $1 AND id > sqlc.arg('after_id')
ORDER BY id LIMIT sqlc.arg('lim');

-- ---- approvals ----

-- name: CreateAgentApproval :one
INSERT INTO agent_approvals (execution_id, user_id, tool_call_id, tool_name, arguments, args_hash, reason, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING *;

-- name: GetAgentApproval :one
SELECT * FROM agent_approvals WHERE id = $1;

-- name: ListAgentApprovals :many
SELECT * FROM agent_approvals
WHERE user_id = $1 AND (sqlc.arg('status')::text = '' OR status = sqlc.arg('status'))
ORDER BY created_at DESC, id
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- name: CountAgentApprovals :one
SELECT count(*) FROM agent_approvals
WHERE user_id = $1 AND (sqlc.arg('status')::text = '' OR status = sqlc.arg('status'));

-- name: ListAgentApprovalsByExecution :many
SELECT * FROM agent_approvals WHERE execution_id = $1 ORDER BY created_at;

-- name: DecideAgentApproval :one
UPDATE agent_approvals SET status = sqlc.arg('status'), comment = sqlc.arg('comment'), decided_at = now()
WHERE id = sqlc.arg('id') AND status = 'pending'
RETURNING *;

-- name: ExpireAgentApprovals :many
UPDATE agent_approvals SET status = 'expired', decided_at = now()
WHERE id IN (SELECT a.id FROM agent_approvals a WHERE a.status = 'pending' AND a.expires_at < now()
             ORDER BY a.expires_at LIMIT sqlc.arg('lim') FOR UPDATE SKIP LOCKED)
RETURNING *;

-- name: RejectPendingAgentApprovals :exec
UPDATE agent_approvals SET status = 'rejected', comment = $2, decided_at = now()
WHERE execution_id = $1 AND status = 'pending';

-- ---- long-term memory ----

-- Agent writes are proposals: they stay pending until the user reviews
-- them, so text that came from a model or a document never reaches a prompt
-- unreviewed. status/origin of rows written by the user are set by the caller.
-- name: CreateAgentMemory :one
INSERT INTO agent_memories (user_id, kind, content, source_execution_id, expires_at, origin, status, replaces_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING *;

-- name: GetAgentMemory :one
SELECT * FROM agent_memories WHERE id = $1;

-- Only active entries count for deduplication: a pending proposal must not
-- hide or revive a rejected entry.
-- name: FindAgentMemoryByContent :one
SELECT * FROM agent_memories WHERE user_id = $1 AND lower(content) = lower(sqlc.arg('content')::text)
  AND status = 'active' AND (expires_at IS NULL OR expires_at > now())
LIMIT 1;

-- Repeated proposals of the same text collapse into one review item.
-- name: FindPendingAgentMemoryByContent :one
SELECT * FROM agent_memories WHERE user_id = $1 AND lower(content) = lower(sqlc.arg('content')::text)
  AND status = 'pending' AND (expires_at IS NULL OR expires_at > now())
LIMIT 1;

-- Repeated updates of the same entry collapse into one proposal, so a
-- recovered or looping execution cannot flood the review queue.
-- name: FindPendingAgentMemoryByTarget :one
SELECT * FROM agent_memories WHERE user_id = $1 AND replaces_id = $2 AND status = 'pending'
ORDER BY created_at DESC
LIMIT 1;

-- Rewrites an active entry (used by the approval of an update proposal too).
-- name: UpdateAgentMemory :one
UPDATE agent_memories SET kind = $2, content = $3, expires_at = $4, updated_at = now()
WHERE id = $1
RETURNING *;

-- Rewrites a proposal that is still pending. The status guard keeps a
-- concurrent approval from turning the agent's next edit into an unreviewed
-- change of an active entry.
-- name: UpdatePendingAgentMemory :one
UPDATE agent_memories SET kind = $2, content = $3, expires_at = $4, updated_at = now()
WHERE id = $1 AND status = 'pending'
RETURNING *;

-- name: ApproveAgentMemory :one
WITH target AS (
    UPDATE agent_memories AS m
    SET status = 'active', reviewed_at = now(), updated_at = now()
    WHERE m.id = $1 AND m.user_id = $2 AND m.status = 'pending'
    RETURNING m.*
), removed AS (
    DELETE FROM agent_memories AS d USING target AS t WHERE d.id = t.replaces_id
), siblings AS (
    -- Two proposals for the same entry must not both become active: approving
    -- one supersedes the other. Data-modifying CTEs run even when unreferenced.
    UPDATE agent_memories AS s
    SET status = 'rejected', reviewed_at = now(), updated_at = now()
    FROM target AS t
    WHERE t.replaces_id IS NOT NULL AND s.replaces_id = t.replaces_id
      AND s.id <> t.id AND s.status = 'pending'
)
-- The final SELECT reads the snapshot taken before the CTEs ran, so the
-- repository clears replaces_id on the returned value: the FK nulls it when
-- the superseded entry is deleted.
SELECT * FROM target;

-- name: RejectAgentMemory :one
UPDATE agent_memories SET status = 'rejected', reviewed_at = now(), updated_at = now()
WHERE id = $1 AND user_id = $2 AND status = 'pending'
RETURNING *;

-- A rewrite that is still pending must die with the entry it targets:
-- otherwise approving it after the delete would recreate the forgotten text.
-- name: DeleteAgentMemory :execrows
DELETE FROM agent_memories WHERE user_id = $1 AND (id = $2 OR replaces_id = $2);

-- Lists every live entry, including pending and rejected ones, so the user
-- can review what the assistant tried to remember.
-- name: ListAgentMemories :many
SELECT * FROM agent_memories
WHERE user_id = $1 AND (expires_at IS NULL OR expires_at > now())
  AND (sqlc.arg('q')::text = '' OR content ILIKE '%' || sqlc.arg('q')::text || '%')
ORDER BY updated_at DESC, id
LIMIT sqlc.arg('lim') OFFSET sqlc.arg('off');

-- Pagination total for the review list: every row ListAgentMemories returns.
-- name: CountLiveAgentMemories :one
SELECT count(*) FROM agent_memories
WHERE user_id = $1 AND (expires_at IS NULL OR expires_at > now())
  AND (sqlc.arg('q')::text = '' OR content ILIKE '%' || sqlc.arg('q')::text || '%');

-- Counts active entries only: pending proposals do not consume the quota.
-- name: CountActiveAgentMemories :one
SELECT count(*) FROM agent_memories
WHERE user_id = $1 AND status = 'active' AND (expires_at IS NULL OR expires_at > now())
  AND (sqlc.arg('q')::text = '' OR content ILIKE '%' || sqlc.arg('q')::text || '%');

-- Bounds the review queue so an agent that proposes endlessly cannot grow the
-- table without limit.
-- name: CountPendingAgentMemories :one
SELECT count(*) FROM agent_memories
WHERE user_id = $1 AND status = 'pending' AND (expires_at IS NULL OR expires_at > now());

-- Relevance search: full-text match over any of the query words, ranked,
-- then the most recent memories. `tsq` is built from sanitized words.
-- Only active entries are ever replayed into a prompt.
-- name: SearchAgentMemories :many
SELECT * FROM agent_memories
WHERE user_id = $1 AND status = 'active' AND (expires_at IS NULL OR expires_at > now())
  AND (sqlc.arg('tsq')::text = '' OR search @@ to_tsquery('simple', sqlc.arg('tsq')::text))
ORDER BY CASE WHEN sqlc.arg('tsq')::text = '' THEN 0
              ELSE ts_rank(search, to_tsquery('simple', sqlc.arg('tsq')::text)) END DESC,
         updated_at DESC
LIMIT sqlc.arg('lim');

-- name: DeleteExpiredAgentMemories :execrows
DELETE FROM agent_memories WHERE expires_at IS NOT NULL AND expires_at < now();

-- name: ResetMemory :exec
DELETE FROM agent_memories WHERE user_id=$1;
