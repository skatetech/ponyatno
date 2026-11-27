package assistant

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"boilerplate/internal/platform/db"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/apperr"
)

type PgRepository struct{ q *sqlcgen.Queries }

func NewRepository(pool *pgxpool.Pool) *PgRepository { return &PgRepository{q: sqlcgen.New(pool)} }

func toItem(i sqlcgen.ListItem, err error) (ListItem, error) {
	if db.IsNoRows(err) {
		return ListItem{}, apperr.NotFound("list item")
	}
	if err != nil {
		return ListItem{}, err
	}
	return ListItem{ID: i.ID, OwnerID: i.OwnerID, List: i.List, Title: i.Title, Done: i.Done,
		CreatedAt: i.CreatedAt, UpdatedAt: i.UpdatedAt}, nil
}

func (r *PgRepository) CreateItem(ctx context.Context, owner uuid.UUID, list, title string) (ListItem, error) {
	return toItem(r.q.CreateListItem(ctx, sqlcgen.CreateListItemParams{OwnerID: owner, List: list, Title: title}))
}

func (r *PgRepository) GetItem(ctx context.Context, id uuid.UUID) (ListItem, error) {
	return toItem(r.q.GetListItem(ctx, id))
}

func (r *PgRepository) ListItems(ctx context.Context, owner uuid.UUID, list string, includeDone bool) ([]ListItem, error) {
	rows, err := r.q.ListItemsByOwner(ctx, sqlcgen.ListItemsByOwnerParams{OwnerID: owner, List: list, IncludeDone: includeDone})
	if err != nil {
		return nil, err
	}
	out := make([]ListItem, len(rows))
	for i, row := range rows {
		out[i], _ = toItem(row, nil)
	}
	return out, nil
}

func (r *PgRepository) UpdateItem(ctx context.Context, it ListItem) (ListItem, error) {
	return toItem(r.q.UpdateListItem(ctx, sqlcgen.UpdateListItemParams{ID: it.ID, Title: it.Title, Done: it.Done}))
}

func (r *PgRepository) DeleteItem(ctx context.Context, id uuid.UUID) error {
	n, err := r.q.DeleteListItem(ctx, id)
	if err != nil {
		return err
	}
	if n == 0 {
		return apperr.NotFound("list item")
	}
	return nil
}

// ---- telegram links / codes / offset ----

func (r *PgRepository) GetLink(ctx context.Context, telegramUserID int64) (sqlcgen.TelegramLink, error) {
	l, err := r.q.GetTelegramLink(ctx, telegramUserID)
	if db.IsNoRows(err) {
		return sqlcgen.TelegramLink{}, apperr.NotFound("telegram link")
	}
	return l, err
}

func (r *PgRepository) GetLinkByUser(ctx context.Context, userID uuid.UUID) (sqlcgen.TelegramLink, error) {
	l, err := r.q.GetTelegramLinkByUser(ctx, userID)
	if db.IsNoRows(err) {
		return sqlcgen.TelegramLink{}, apperr.NotFound("telegram link")
	}
	return l, err
}

func (r *PgRepository) CreateLink(ctx context.Context, telegramUserID, chatID int64, userID uuid.UUID, tz string) (sqlcgen.TelegramLink, error) {
	return r.q.CreateTelegramLink(ctx, sqlcgen.CreateTelegramLinkParams{TelegramUserID: telegramUserID, ChatID: chatID, UserID: userID, Timezone: tz})
}

func (r *PgRepository) SetConversation(ctx context.Context, telegramUserID int64, conv uuid.UUID) error {
	return r.q.SetTelegramConversation(ctx, sqlcgen.SetTelegramConversationParams{TelegramUserID: telegramUserID, ConversationID: &conv})
}

func (r *PgRepository) DeleteLink(ctx context.Context, telegramUserID int64) error {
	_, err := r.q.DeleteTelegramLink(ctx, telegramUserID)
	return err
}

func (r *PgRepository) DeleteLinkByUser(ctx context.Context, userID uuid.UUID) error {
	return r.q.DeleteTelegramLinkByUser(ctx, userID)
}

func (r *PgRepository) CreateCode(ctx context.Context, code string, telegramUserID, chatID int64, expires time.Time) (sqlcgen.TelegramLinkCode, error) {
	return r.q.CreateLinkCode(ctx, sqlcgen.CreateLinkCodeParams{Code: code, TelegramUserID: telegramUserID, ChatID: chatID, ExpiresAt: expires})
}

func (r *PgRepository) ConsumeCode(ctx context.Context, code string) (sqlcgen.TelegramLinkCode, error) {
	c, err := r.q.ConsumeLinkCode(ctx, code)
	if db.IsNoRows(err) {
		return sqlcgen.TelegramLinkCode{}, apperr.NotFound("link code")
	}
	return c, err
}

func (r *PgRepository) GetOffset(ctx context.Context) (int64, error) {
	return r.q.GetUpdatesOffset(ctx)
}
func (r *PgRepository) SetOffset(ctx context.Context, offset int64) error {
	return r.q.SetUpdatesOffset(ctx, offset)
}

// ---- google accounts / oauth states ----

func (r *PgRepository) UpsertAccount(ctx context.Context, userID uuid.UUID, email string, refreshEnc []byte, scopes, work, family string) (sqlcgen.GoogleAccount, error) {
	return r.q.UpsertGoogleAccount(ctx, sqlcgen.UpsertGoogleAccountParams{
		UserID: userID, Email: email, RefreshTokenEnc: refreshEnc, Scopes: scopes, WorkCalendarID: work, FamilyCalendarID: family})
}

func (r *PgRepository) GetAccount(ctx context.Context, userID uuid.UUID) (sqlcgen.GoogleAccount, error) {
	a, err := r.q.GetGoogleAccount(ctx, userID)
	if db.IsNoRows(err) {
		return sqlcgen.GoogleAccount{}, apperr.NotFound("google account")
	}
	return a, err
}

func (r *PgRepository) ListAccounts(ctx context.Context) ([]sqlcgen.GoogleAccount, error) {
	return r.q.ListGoogleAccounts(ctx)
}

func (r *PgRepository) DeleteAccount(ctx context.Context, userID uuid.UUID) error {
	_, err := r.q.DeleteGoogleAccount(ctx, userID)
	return err
}

func (r *PgRepository) CreateState(ctx context.Context, state string, userID uuid.UUID, expires time.Time) (sqlcgen.GoogleOauthState, error) {
	return r.q.CreateOAuthState(ctx, sqlcgen.CreateOAuthStateParams{State: state, UserID: userID, ExpiresAt: expires})
}

func (r *PgRepository) ConsumeState(ctx context.Context, state string) (sqlcgen.GoogleOauthState, error) {
	s, err := r.q.ConsumeOAuthState(ctx, state)
	if db.IsNoRows(err) {
		return sqlcgen.GoogleOauthState{}, apperr.NotFound("oauth state")
	}
	return s, err
}

// ---- alarms ----

func (r *PgRepository) CreateAlarm(ctx context.Context, owner uuid.UUID, chatID int64, kind string, fireAt time.Time, message, calendarID, eventID string) (sqlcgen.Alarm, error) {
	return r.q.CreateAlarm(ctx, sqlcgen.CreateAlarmParams{
		OwnerID: owner, ChatID: chatID, Kind: kind, FireAt: fireAt, Message: message, CalendarID: calendarID, EventID: eventID})
}

func (r *PgRepository) GetAlarm(ctx context.Context, id uuid.UUID) (sqlcgen.Alarm, error) {
	a, err := r.q.GetAlarm(ctx, id)
	if db.IsNoRows(err) {
		return sqlcgen.Alarm{}, apperr.NotFound("alarm")
	}
	return a, err
}

func (r *PgRepository) SetAlarmJob(ctx context.Context, id, jobID uuid.UUID) error {
	return r.q.SetAlarmJob(ctx, sqlcgen.SetAlarmJobParams{ID: id, JobID: &jobID})
}

func (r *PgRepository) MarkAlarmSent(ctx context.Context, id uuid.UUID) (int64, error) {
	return r.q.MarkAlarmSent(ctx, id)
}

func (r *PgRepository) RevertAlarm(ctx context.Context, id uuid.UUID) error {
	return r.q.RevertAlarm(ctx, id)
}

func (r *PgRepository) MarkAlarmFailed(ctx context.Context, id uuid.UUID) error {
	return r.q.MarkAlarmFailed(ctx, id)
}

func (r *PgRepository) CancelAlarm(ctx context.Context, id, owner uuid.UUID) (int64, error) {
	return r.q.CancelAlarm(ctx, sqlcgen.CancelAlarmParams{ID: id, OwnerID: owner})
}

func (r *PgRepository) ListDueAlarms(ctx context.Context, limit int32) ([]sqlcgen.Alarm, error) {
	return r.q.ListDueAlarms(ctx, limit)
}

func (r *PgRepository) ListAlarmsByOwner(ctx context.Context, owner uuid.UUID) ([]sqlcgen.Alarm, error) {
	return r.q.ListAlarmsByOwner(ctx, owner)
}

func (r *PgRepository) CreateEventReminder(ctx context.Context, owner uuid.UUID, chatID int64, fireAt time.Time, message, calendarID, eventID string) (int64, error) {
	return r.q.CreateEventReminder(ctx, sqlcgen.CreateEventReminderParams{
		OwnerID: owner, ChatID: chatID, FireAt: fireAt, Message: message, CalendarID: calendarID, EventID: eventID})
}

func (r *PgRepository) AdminUsers(ctx context.Context) ([]sqlcgen.AdminAssistantUsersRow, error) {
	return r.q.AdminAssistantUsers(ctx)
}

func (r *PgRepository) AdminStats(ctx context.Context) (sqlcgen.AdminAssistantStatsRow, error) {
	return r.q.AdminAssistantStats(ctx)
}
