-- +goose Up
-- Some deployments recorded versions 2, 3 and 9 as applied while their tables
-- are absent, so goose skips the original files and the worker fails with
-- "relation ... does not exist" on every telegram update. Recreate whatever is
-- missing; IF NOT EXISTS keeps receipts and credentials on healthy installs.
CREATE TABLE IF NOT EXISTS telegram_widget_messages (
    chat_id bigint NOT NULL,
    message_id bigint NOT NULL,
    link_id uuid NOT NULL REFERENCES telegram_links(id) ON DELETE CASCADE,
    kind text NOT NULL,
    PRIMARY KEY (chat_id, message_id)
);

CREATE TABLE IF NOT EXISTS telegram_google_pending (
    user_id uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    confirmation_id uuid NOT NULL DEFAULT gen_random_uuid(),
    email text NOT NULL,
    refresh_token_enc bytea NOT NULL,
    expires_at timestamptz NOT NULL
);

CREATE TABLE IF NOT EXISTS telegram_update_receipts (
    update_id bigint PRIMARY KEY,
    started_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS imap_accounts (
    user_id uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    provider text NOT NULL CHECK (provider IN ('google','yandex')),
    email text NOT NULL,
    password_enc bytea NOT NULL
);

-- +goose Down
-- Versions 2, 3 and 9 own these tables; rolling back the repair must preserve their data.
SELECT 1;
