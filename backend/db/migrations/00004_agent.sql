-- +goose Up
CREATE TABLE agent_conversations (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    title        text NOT NULL DEFAULT '',
    -- summary covers every message with seq <= summary_upto; the context
    -- manager sends the summary instead of those messages.
    summary      text NOT NULL DEFAULT '',
    summary_upto bigint NOT NULL DEFAULT 0,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX agent_conversations_user_idx ON agent_conversations (user_id, updated_at DESC);

CREATE TABLE agent_executions (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    conversation_id  uuid NOT NULL REFERENCES agent_conversations (id) ON DELETE CASCADE,
    user_id          uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    status           text NOT NULL DEFAULT 'PENDING'
                     CHECK (status IN ('PENDING', 'RUNNING', 'WAITING_FOR_TOOL', 'WAITING_FOR_APPROVAL',
                                       'COMPLETED', 'FAILED', 'CANCELLED', 'TIMEOUT')),
    mode             text NOT NULL DEFAULT 'direct' CHECK (mode IN ('direct', 'planning')),
    input            text NOT NULL,
    options          jsonb NOT NULL DEFAULT '{}',
    current_step     text NOT NULL DEFAULT '',
    plan             jsonb,
    -- checkpoint is the working memory of the loop (iteration, counters,
    -- pending tool calls); messages themselves live in agent_messages.
    checkpoint       jsonb NOT NULL DEFAULT '{}',
    finish_reason    text NOT NULL DEFAULT '',
    input_tokens     bigint NOT NULL DEFAULT 0,
    output_tokens    bigint NOT NULL DEFAULT 0,
    cost_usd         double precision NOT NULL DEFAULT 0,
    model            text NOT NULL DEFAULT '',
    error_code       text NOT NULL DEFAULT '',
    error            text NOT NULL DEFAULT '',
    attempts         integer NOT NULL DEFAULT 0,
    cancel_requested boolean NOT NULL DEFAULT false,
    -- lease: the process running the loop renews it; an expired lease on an
    -- active execution means its process died and it can be recovered.
    lease_owner      text NOT NULL DEFAULT '',
    lease_until      timestamptz,
    request_id       text NOT NULL DEFAULT '',
    duration_ms      bigint NOT NULL DEFAULT 0,
    started_at       timestamptz,
    completed_at     timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX agent_executions_conversation_idx ON agent_executions (conversation_id, created_at DESC);
CREATE INDEX agent_executions_user_idx ON agent_executions (user_id, created_at DESC);
CREATE INDEX agent_executions_active_idx ON agent_executions (status, lease_until)
    WHERE status IN ('PENDING', 'RUNNING', 'WAITING_FOR_TOOL');
-- One active execution per conversation: concurrent loops would interleave
-- messages and break the tool_call -> tool_result pairing.
CREATE UNIQUE INDEX agent_executions_one_active_idx ON agent_executions (conversation_id)
    WHERE status IN ('PENDING', 'RUNNING', 'WAITING_FOR_TOOL', 'WAITING_FOR_APPROVAL');

CREATE TABLE agent_messages (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    seq             bigint NOT NULL GENERATED ALWAYS AS IDENTITY,
    conversation_id uuid NOT NULL REFERENCES agent_conversations (id) ON DELETE CASCADE,
    execution_id    uuid REFERENCES agent_executions (id) ON DELETE SET NULL,
    role            text NOT NULL CHECK (role IN ('user', 'assistant', 'tool')),
    content         text NOT NULL DEFAULT '',
    tool_calls      jsonb NOT NULL DEFAULT '[]',
    tool_call_id    text NOT NULL DEFAULT '',
    tool_name       text NOT NULL DEFAULT '',
    tool_error      boolean NOT NULL DEFAULT false,
    provider_data   jsonb,
    citations       jsonb NOT NULL DEFAULT '[]',
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX agent_messages_conversation_idx ON agent_messages (conversation_id, seq);
CREATE INDEX agent_messages_execution_idx ON agent_messages (execution_id, seq);

CREATE TABLE agent_events (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    execution_id uuid NOT NULL REFERENCES agent_executions (id) ON DELETE CASCADE,
    type         text NOT NULL,
    data         jsonb NOT NULL DEFAULT '{}',
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX agent_events_execution_idx ON agent_events (execution_id, id);

CREATE TABLE agent_approvals (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    execution_id uuid NOT NULL REFERENCES agent_executions (id) ON DELETE CASCADE,
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    tool_call_id text NOT NULL,
    tool_name    text NOT NULL,
    arguments    jsonb NOT NULL DEFAULT '{}',
    -- args_hash pins the exact arguments shown to the user; approval of
    -- anything else is rejected.
    args_hash    text NOT NULL,
    reason       text NOT NULL DEFAULT '',
    status       text NOT NULL DEFAULT 'pending'
                 CHECK (status IN ('pending', 'approved', 'rejected', 'expired')),
    comment      text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    decided_at   timestamptz,
    expires_at   timestamptz NOT NULL
);
CREATE INDEX agent_approvals_user_idx ON agent_approvals (user_id, status, created_at DESC);
CREATE INDEX agent_approvals_execution_idx ON agent_approvals (execution_id);
CREATE INDEX agent_approvals_pending_idx ON agent_approvals (expires_at) WHERE status = 'pending';

CREATE TABLE agent_memories (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id             uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind                text NOT NULL DEFAULT 'fact' CHECK (kind IN ('fact', 'preference', 'context')),
    content             text NOT NULL,
    source_execution_id uuid REFERENCES agent_executions (id) ON DELETE SET NULL,
    -- 'simple' config: no language-specific stemming, works for any language.
    search              tsvector GENERATED ALWAYS AS (to_tsvector('simple', content)) STORED,
    expires_at          timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX agent_memories_user_idx ON agent_memories (user_id, updated_at DESC);
CREATE INDEX agent_memories_search_idx ON agent_memories USING gin (search);

-- +goose Down
DROP TABLE agent_memories, agent_approvals, agent_events, agent_messages, agent_executions, agent_conversations;
