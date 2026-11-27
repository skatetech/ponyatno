-- name: CreateListItem :one
INSERT INTO list_items (owner_id, list, title) VALUES ($1, $2, $3) RETURNING *;

-- name: GetListItem :one
SELECT * FROM list_items WHERE id = $1;

-- name: ListItemsByOwner :many
SELECT * FROM list_items
WHERE owner_id = $1 AND list = $2
  AND (sqlc.arg('include_done')::boolean OR done = false)
ORDER BY created_at DESC, id;

-- name: UpdateListItem :one
UPDATE list_items SET title = $2, done = $3, updated_at = now() WHERE id = $1 RETURNING *;

-- name: DeleteListItem :execrows
DELETE FROM list_items WHERE id = $1;

-- name: GetTelegramLink :one
SELECT * FROM telegram_links WHERE telegram_user_id = $1;

-- name: GetTelegramLinkByUser :one
SELECT * FROM telegram_links WHERE user_id = $1;

-- name: CreateTelegramLink :one
INSERT INTO telegram_links (telegram_user_id, chat_id, user_id, timezone)
VALUES ($1, $2, $3, $4) RETURNING *;

-- name: SetTelegramConversation :exec
UPDATE telegram_links SET conversation_id = $2 WHERE telegram_user_id = $1;

-- name: DeleteTelegramLink :execrows
DELETE FROM telegram_links WHERE telegram_user_id = $1;

-- name: DeleteTelegramLinkByUser :exec
DELETE FROM telegram_links WHERE user_id = $1;

-- name: CreateLinkCode :one
INSERT INTO telegram_link_codes (code, telegram_user_id, chat_id, expires_at)
VALUES ($1, $2, $3, $4) RETURNING *;

-- name: ConsumeLinkCode :one
DELETE FROM telegram_link_codes WHERE code = $1 AND expires_at > now() RETURNING *;

-- name: GetUpdatesOffset :one
SELECT updates_offset FROM telegram_state WHERE id;

-- name: SetUpdatesOffset :exec
UPDATE telegram_state SET updates_offset = $1 WHERE id;

-- name: UpsertGoogleAccount :one
INSERT INTO google_accounts (user_id, email, refresh_token_enc, scopes, work_calendar_id, family_calendar_id)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (user_id) DO UPDATE SET
    email = EXCLUDED.email, refresh_token_enc = EXCLUDED.refresh_token_enc, scopes = EXCLUDED.scopes,
    work_calendar_id = EXCLUDED.work_calendar_id, family_calendar_id = EXCLUDED.family_calendar_id, updated_at = now()
RETURNING *;

-- name: GetGoogleAccount :one
SELECT * FROM google_accounts WHERE user_id = $1;

-- name: ListGoogleAccounts :many
SELECT * FROM google_accounts;

-- name: DeleteGoogleAccount :execrows
DELETE FROM google_accounts WHERE user_id = $1;

-- name: CreateOAuthState :one
INSERT INTO google_oauth_states (state, user_id, expires_at) VALUES ($1, $2, $3) RETURNING *;

-- name: ConsumeOAuthState :one
DELETE FROM google_oauth_states WHERE state = $1 AND expires_at > now() RETURNING *;

-- name: CreateAlarm :one
INSERT INTO alarms (owner_id, chat_id, kind, fire_at, message, calendar_id, event_id)
VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING *;

-- name: GetAlarm :one
SELECT * FROM alarms WHERE id = $1;

-- name: SetAlarmJob :exec
UPDATE alarms SET job_id = $2 WHERE id = $1;

-- name: MarkAlarmSent :execrows
UPDATE alarms SET status = 'sent', sent_at = now() WHERE id = $1 AND status = 'scheduled';

-- name: RevertAlarm :exec
UPDATE alarms SET status = 'scheduled', sent_at = NULL WHERE id = $1;

-- name: MarkAlarmFailed :exec
UPDATE alarms SET status = 'failed' WHERE id = $1;

-- name: CancelAlarm :execrows
UPDATE alarms SET status = 'cancelled' WHERE id = $1 AND owner_id = $2 AND status = 'scheduled';

-- name: ListDueAlarms :many
SELECT * FROM alarms WHERE status = 'scheduled' AND fire_at <= now() ORDER BY fire_at LIMIT $1;

-- name: ListAlarmsByOwner :many
SELECT * FROM alarms WHERE owner_id = $1 AND status = 'scheduled' ORDER BY fire_at LIMIT 20;

-- name: CreateEventReminder :execrows
INSERT INTO alarms (owner_id, chat_id, kind, fire_at, message, calendar_id, event_id)
VALUES ($1, $2, 'event_reminder', $3, $4, $5, $6)
ON CONFLICT DO NOTHING;

-- name: AdminAssistantUsers :many
SELECT u.id, u.email, u.name, u.created_at,
    tl.telegram_user_id, tl.chat_id,
    (SELECT count(*) FROM list_items li WHERE li.owner_id = u.id) AS list_count,
    (SELECT count(*) FROM alarms a WHERE a.owner_id = u.id AND a.status = 'scheduled') AS alarm_count
FROM users u
LEFT JOIN telegram_links tl ON tl.user_id = u.id
ORDER BY u.created_at DESC
LIMIT 200;

-- name: AdminAssistantStats :one
SELECT
    (SELECT count(*) FROM users) AS users_total,
    (SELECT count(*) FROM telegram_links) AS telegram_linked,
    (SELECT count(*) FROM list_items) AS lists_total,
    (SELECT count(*) FROM alarms WHERE status = 'scheduled') AS alarms_scheduled,
    (SELECT count(*) FROM llm_traces) AS traces_total,
    (SELECT COALESCE(sum(cost_usd), 0) FROM llm_traces)::double precision AS cost_usd_total;
