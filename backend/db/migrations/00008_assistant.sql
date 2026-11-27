-- +goose Up
-- Remove the retired MFC appeals case (its migration 00006 was deleted; on a
-- dev database already at version 7 these tables still exist and are dropped).
DROP TABLE IF EXISTS semantic_cache_stats, semantic_cache, appeals;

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
DROP TABLE alarms, list_items, google_oauth_states, google_accounts, telegram_state, telegram_link_codes, telegram_links;
