-- +goose Up
CREATE EXTENSION IF NOT EXISTS citext;
CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE users (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    email         citext NOT NULL UNIQUE,
    password_hash text NOT NULL,
    name          text NOT NULL DEFAULT '',
    is_active     boolean NOT NULL DEFAULT true,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX users_created_at_idx ON users (created_at DESC);

CREATE TABLE refresh_tokens (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    family_id  uuid NOT NULL,
    token_hash text NOT NULL UNIQUE,
    expires_at timestamptz NOT NULL,
    used_at    timestamptz,
    revoked_at timestamptz,
    ip         text NOT NULL DEFAULT '',
    user_agent text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX refresh_tokens_user_idx ON refresh_tokens (user_id);
CREATE INDEX refresh_tokens_family_idx ON refresh_tokens (family_id);
CREATE INDEX refresh_tokens_expires_idx ON refresh_tokens (expires_at);

CREATE TABLE roles (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name        text NOT NULL UNIQUE,
    description text NOT NULL DEFAULT '',
    is_system   boolean NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE permissions (
    name        text PRIMARY KEY,
    description text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE role_permissions (
    role_id    uuid NOT NULL REFERENCES roles (id) ON DELETE CASCADE,
    permission text NOT NULL REFERENCES permissions (name) ON DELETE CASCADE,
    PRIMARY KEY (role_id, permission)
);

CREATE TABLE user_roles (
    user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role_id uuid NOT NULL REFERENCES roles (id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, role_id)
);
CREATE INDEX user_roles_role_idx ON user_roles (role_id);

CREATE TABLE audit_log (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    actor_id      uuid,
    actor_email   text NOT NULL DEFAULT '',
    action        text NOT NULL,
    resource_type text NOT NULL DEFAULT '',
    resource_id   text NOT NULL DEFAULT '',
    metadata      jsonb NOT NULL DEFAULT '{}',
    ip            text NOT NULL DEFAULT '',
    user_agent    text NOT NULL DEFAULT '',
    request_id    text NOT NULL DEFAULT '',
    result        text NOT NULL DEFAULT 'success' CHECK (result IN ('success', 'failure')),
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_log_created_idx ON audit_log (created_at DESC, id DESC);
CREATE INDEX audit_log_actor_idx ON audit_log (actor_id, created_at DESC);
CREATE INDEX audit_log_action_idx ON audit_log (action, created_at DESC);
CREATE INDEX audit_log_resource_idx ON audit_log (resource_type, resource_id);

CREATE TABLE items (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    title       text NOT NULL,
    description text NOT NULL DEFAULT '',
    status      text NOT NULL DEFAULT 'todo' CHECK (status IN ('todo', 'in_progress', 'done')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX items_owner_idx ON items (owner_id, created_at DESC);
CREATE INDEX items_created_idx ON items (created_at DESC);

CREATE TABLE files (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    storage_key   text NOT NULL UNIQUE,
    original_name text NOT NULL,
    mime          text NOT NULL,
    size          bigint NOT NULL,
    sha256        text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX files_owner_idx ON files (owner_id, created_at DESC);

CREATE TABLE jobs (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    type        text NOT NULL,
    owner_id    uuid REFERENCES users (id) ON DELETE CASCADE,
    status      text NOT NULL DEFAULT 'queued'
                CHECK (status IN ('queued', 'running', 'retrying', 'succeeded', 'failed')),
    progress    integer NOT NULL DEFAULT 0,
    message     text NOT NULL DEFAULT '',
    payload     jsonb NOT NULL DEFAULT '{}',
    result      jsonb,
    error       text NOT NULL DEFAULT '',
    attempts    integer NOT NULL DEFAULT 0,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    started_at  timestamptz,
    finished_at timestamptz
);
CREATE INDEX jobs_owner_idx ON jobs (owner_id, created_at DESC);
CREATE INDEX jobs_created_idx ON jobs (created_at DESC);
CREATE INDEX jobs_status_idx ON jobs (status, created_at DESC);

CREATE TABLE ai_usage (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id       uuid REFERENCES users (id) ON DELETE SET NULL,
    provider      text NOT NULL,
    model         text NOT NULL,
    kind          text NOT NULL,
    input_tokens  bigint NOT NULL DEFAULT 0,
    output_tokens bigint NOT NULL DEFAULT 0,
    cost_usd      double precision NOT NULL DEFAULT 0,
    request_id    text NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ai_usage_user_idx ON ai_usage (user_id, created_at DESC);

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

-- One result per tool call per execution. The runtime already avoids repeats
-- (persisted "started" flag + lease), the index removes the last window where
-- two writers could store the same result twice.
CREATE UNIQUE INDEX agent_messages_one_result_idx ON agent_messages (execution_id, tool_call_id)
    WHERE role = 'tool' AND execution_id IS NOT NULL AND tool_call_id <> '';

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
    updated_at          timestamptz NOT NULL DEFAULT now(),
    origin              text NOT NULL DEFAULT 'agent' CHECK (origin IN ('user', 'agent')),
    status              text NOT NULL DEFAULT 'active' CHECK (status IN ('pending', 'active', 'rejected')),
    reviewed_at         timestamptz,
    -- An agent update is a pending proposal: approving it replaces the old
    -- entry (the proposal row becomes the memory, the old row is deleted).
    replaces_id         uuid REFERENCES agent_memories (id) ON DELETE SET NULL
);
CREATE INDEX agent_memories_user_idx ON agent_memories (user_id, updated_at DESC);
CREATE INDEX agent_memories_search_idx ON agent_memories USING gin (search);
CREATE INDEX agent_memories_status_idx ON agent_memories (user_id, status, updated_at DESC);

-- Concurrent proposals of the same text must share one review item.
CREATE UNIQUE INDEX agent_memories_pending_content_idx ON agent_memories (user_id, lower(content))
    WHERE status = 'pending';

CREATE TABLE llm_traces (
    id            uuid PRIMARY KEY,
    trace_id      text NOT NULL,
    name          text NOT NULL,
    model         text NOT NULL DEFAULT '',
    kind          text NOT NULL,
    input_tokens  integer NOT NULL DEFAULT 0,
    output_tokens integer NOT NULL DEFAULT 0,
    cost_usd      double precision NOT NULL DEFAULT 0,
    latency_ms    bigint NOT NULL DEFAULT 0,
    input         text NOT NULL DEFAULT '',
    output        text NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX llm_traces_trace_idx ON llm_traces (trace_id, created_at);

CREATE TABLE telegram_links (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    telegram_user_id bigint NOT NULL UNIQUE,
    chat_id          bigint NOT NULL,
    user_id          uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    conversation_id  uuid REFERENCES agent_conversations (id) ON DELETE SET NULL,
    timezone         text NOT NULL DEFAULT 'Europe/Moscow',
    created_at       timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE telegram_link_codes (
    code             text PRIMARY KEY,
    telegram_user_id bigint NOT NULL,
    chat_id          bigint NOT NULL,
    expires_at       timestamptz NOT NULL
);

-- Single-row table holding the getUpdates offset so it survives restarts.
CREATE TABLE telegram_state (
    id             boolean PRIMARY KEY DEFAULT true CHECK (id),
    updates_offset bigint NOT NULL DEFAULT 0
);
INSERT INTO telegram_state (id, updates_offset) VALUES (true, 0);

CREATE TABLE google_accounts (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id           uuid NOT NULL UNIQUE REFERENCES users (id) ON DELETE CASCADE,
    email             text NOT NULL DEFAULT '',
    refresh_token_enc bytea NOT NULL,
    scopes            text NOT NULL DEFAULT '',
    work_calendar_id  text NOT NULL DEFAULT '',
    family_calendar_id text NOT NULL DEFAULT '',
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE google_oauth_states (
    state      text PRIMARY KEY,
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);

CREATE TABLE list_items (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id   uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    list       text NOT NULL CHECK (list IN ('shopping', 'todo')),
    title      text NOT NULL,
    done       boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX list_items_owner_idx ON list_items (owner_id, list, created_at DESC);

CREATE TABLE alarms (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    chat_id     bigint NOT NULL,
    kind        text NOT NULL CHECK (kind IN ('alarm', 'event_reminder')),
    fire_at     timestamptz NOT NULL,
    message     text NOT NULL,
    calendar_id text NOT NULL DEFAULT '',
    event_id    text NOT NULL DEFAULT '',
    status      text NOT NULL DEFAULT 'scheduled' CHECK (status IN ('scheduled', 'sent', 'cancelled', 'failed')),
    job_id      uuid,
    sent_at     timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX alarms_due_idx ON alarms (status, fire_at);
CREATE UNIQUE INDEX alarms_event_uniq ON alarms (owner_id, event_id)
    WHERE kind = 'event_reminder' AND status <> 'cancelled';

-- +goose Down
-- Leave shared extensions installed.
DROP TABLE
    alarms,
    list_items,
    google_oauth_states,
    google_accounts,
    telegram_state,
    telegram_link_codes,
    telegram_links,
    llm_traces,
    agent_memories,
    agent_approvals,
    agent_events,
    agent_messages,
    agent_executions,
    agent_conversations,
    rag_chunks,
    rag_documents,
    ai_usage,
    jobs,
    files,
    items,
    audit_log,
    user_roles,
    role_permissions,
    permissions,
    roles,
    refresh_tokens,
    users;
