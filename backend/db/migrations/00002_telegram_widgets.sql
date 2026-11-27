-- +goose Up
CREATE TABLE telegram_widget_messages (
    chat_id bigint NOT NULL,
    message_id bigint NOT NULL,
    link_id uuid NOT NULL REFERENCES telegram_links(id) ON DELETE CASCADE,
    kind text NOT NULL,
    PRIMARY KEY (chat_id, message_id)
);

CREATE TABLE telegram_google_pending (
    user_id uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    confirmation_id uuid NOT NULL DEFAULT gen_random_uuid(),
    email text NOT NULL,
    refresh_token_enc bytea NOT NULL,
    expires_at timestamptz NOT NULL
);

CREATE TABLE telegram_update_receipts (
    update_id bigint PRIMARY KEY,
    started_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE telegram_update_receipts, telegram_google_pending, telegram_widget_messages;
