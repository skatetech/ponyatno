-- +goose Up
-- One result per tool call per execution. The runtime already avoids repeats
-- (persisted "started" flag + lease), the index removes the last window where
-- two writers could store the same result twice.
DELETE FROM agent_messages
WHERE id IN (
    SELECT id FROM (
        SELECT id, row_number() OVER (PARTITION BY execution_id, tool_call_id ORDER BY seq) AS rn
        FROM agent_messages
        WHERE role = 'tool' AND execution_id IS NOT NULL AND tool_call_id <> ''
    ) dupes
    WHERE rn > 1
);
CREATE UNIQUE INDEX agent_messages_one_result_idx ON agent_messages (execution_id, tool_call_id)
    WHERE role = 'tool' AND execution_id IS NOT NULL AND tool_call_id <> '';

-- Provenance and review state of long-term memory. Content produced by the
-- model is untrusted: it is staged as pending and only active entries are
-- replayed into prompts.
-- Existing rows predate provenance tracking and were written by the model,
-- so the 'agent' default is accurate for them; they stay active, so nothing
-- that was already trusted suddenly disappears from prompts.
ALTER TABLE agent_memories
    ADD COLUMN origin text NOT NULL DEFAULT 'agent' CHECK (origin IN ('user', 'agent')),
    ADD COLUMN status text NOT NULL DEFAULT 'active' CHECK (status IN ('pending', 'active', 'rejected')),
    ADD COLUMN reviewed_at timestamptz,
    -- An agent update is a pending proposal: approving it replaces the old
    -- entry (the proposal row becomes the memory, the old row is deleted).
    ADD COLUMN replaces_id uuid REFERENCES agent_memories (id) ON DELETE SET NULL;
CREATE INDEX agent_memories_status_idx ON agent_memories (user_id, status, updated_at DESC);

-- Concurrent proposals of the same text must collapse into one review item.
-- The cleanup before the index makes the migration safe on a database where
-- two writers already raced; the newest row survives.
DELETE FROM agent_memories a
USING agent_memories b
WHERE a.status = 'pending' AND b.status = 'pending'
  AND a.user_id = b.user_id AND lower(a.content) = lower(b.content)
  AND (a.updated_at, a.id) < (b.updated_at, b.id);
CREATE UNIQUE INDEX agent_memories_pending_content_idx ON agent_memories (user_id, lower(content))
    WHERE status = 'pending';

-- +goose Down
-- Pending and rejected rows have no meaning without the status column: after
-- the downgrade they would become ordinary trusted memories, so the rejected
-- content would reach prompts. Dropping them is lossy by design.
DELETE FROM agent_memories WHERE status <> 'active';
DROP INDEX agent_memories_pending_content_idx;
DROP INDEX agent_memories_status_idx;
ALTER TABLE agent_memories
    DROP COLUMN replaces_id,
    DROP COLUMN reviewed_at,
    DROP COLUMN status,
    DROP COLUMN origin;
DROP INDEX agent_messages_one_result_idx;
