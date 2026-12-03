package assistant

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/platform/config"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
)

// Repository is declared by the consumer so tests can swap it for a fake.
type Repository interface {
	SaveIMAP(context.Context, sqlcgen.SaveIMAPParams) error
	GetIMAP(context.Context, uuid.UUID) (sqlcgen.ImapAccount, error)
	DeleteIMAP(context.Context, uuid.UUID) error
	CreateItem(ctx context.Context, owner uuid.UUID, list, title string) (ListItem, error)
	CreateItemForTelegramUpdate(ctx context.Context, updateID int64, owner uuid.UUID, list, title string) (ListItem, bool, error)
	GetItem(ctx context.Context, id uuid.UUID) (ListItem, error)
	ListItems(ctx context.Context, owner uuid.UUID, list string, includeDone bool) ([]ListItem, error)
	UpdateItem(ctx context.Context, it ListItem) (ListItem, error)
	DeleteItem(ctx context.Context, id uuid.UUID) error

	GetLink(ctx context.Context, telegramUserID int64) (sqlcgen.TelegramLink, error)
	GetLinkByUser(ctx context.Context, userID uuid.UUID) (sqlcgen.TelegramLink, error)
	CreateLink(ctx context.Context, telegramUserID, chatID int64, userID uuid.UUID, tz string) (sqlcgen.TelegramLink, error)
	SetConversation(ctx context.Context, telegramUserID int64, conv uuid.UUID) error
	DeleteLink(ctx context.Context, telegramUserID int64) error
	BindTelegramByCode(ctx context.Context, code string, userID uuid.UUID, tz string) (sqlcgen.TelegramLink, error)
	CreateCode(ctx context.Context, code string, telegramUserID, chatID int64, expires time.Time) (sqlcgen.TelegramLinkCode, error)
	ConsumeCode(ctx context.Context, code string) (sqlcgen.TelegramLinkCode, error)
	SaveWidgetMessage(ctx context.Context, chatID, messageID int64, linkID uuid.UUID, kind string) error
	WidgetKind(ctx context.Context, chatID, messageID int64, linkID uuid.UUID) (string, error)
	GetOffset(ctx context.Context) (int64, error)
	SetOffset(ctx context.Context, offset int64) error

	UpsertAccount(ctx context.Context, userID uuid.UUID, email string, refreshEnc []byte, scopes, work, family string) (sqlcgen.GoogleAccount, error)
	GetAccount(ctx context.Context, userID uuid.UUID) (sqlcgen.GoogleAccount, error)
	UpdateGoogleCalendars(context.Context, uuid.UUID, []byte, string, string) (sqlcgen.GoogleAccount, error)
	UpdateSelectedCalendars(context.Context, uuid.UUID, []byte, []byte) (sqlcgen.GoogleAccount, error)
	ListAccounts(ctx context.Context) ([]sqlcgen.GoogleAccount, error)
	DeleteAccount(ctx context.Context, userID uuid.UUID) error
	CreateState(ctx context.Context, state string, userID uuid.UUID, expires time.Time) (sqlcgen.GoogleOauthState, error)
	ConsumeState(ctx context.Context, state string) (sqlcgen.GoogleOauthState, error)
	PendingOAuthState(ctx context.Context, state string, userID uuid.UUID) error
	SavePendingTelegramGoogle(ctx context.Context, userID uuid.UUID, email string, refreshEnc []byte, expires time.Time) (uuid.UUID, error)
	PendingTelegramGoogle(ctx context.Context, userID uuid.UUID) (string, uuid.UUID, error)
	ConfirmTelegramGoogle(ctx context.Context, userID, confirmationID uuid.UUID, scopes, work, family string) error
	CleanupTelegram(ctx context.Context) error

	CreateAlarm(ctx context.Context, owner uuid.UUID, chatID int64, kind string, fireAt time.Time, message, calendarID, eventID string) (sqlcgen.Alarm, error)
	GetAlarm(ctx context.Context, id uuid.UUID) (sqlcgen.Alarm, error)
	SetAlarmJob(ctx context.Context, id, jobID uuid.UUID) error
	MarkAlarmSent(ctx context.Context, id uuid.UUID) (int64, error)
	RevertAlarm(ctx context.Context, id uuid.UUID) error
	MarkAlarmFailed(ctx context.Context, id uuid.UUID) error
	CancelAlarm(ctx context.Context, id, owner uuid.UUID) (int64, error)
	ListDueAlarms(ctx context.Context, limit int32) ([]sqlcgen.Alarm, error)
	ListAlarmsByOwner(ctx context.Context, owner uuid.UUID) ([]sqlcgen.Alarm, error)
	CreateEventReminder(ctx context.Context, owner uuid.UUID, chatID int64, fireAt time.Time, message, calendarID, eventID string) (int64, error)
	AdminUsers(ctx context.Context) ([]sqlcgen.AdminAssistantUsersRow, error)
	AdminStats(ctx context.Context) (sqlcgen.AdminAssistantStatsRow, error)
}

type Service struct {
	repo        Repository
	audit       audit.Recorder
	agent       AgentRunner
	perms       PermissionLoader
	sender      Sender
	tz          string
	webURL      string
	botUsername string
	sttEnabled  bool
	jobs        JobEnqueuer
	stt         Transcriber
	google      *Google
	tokenKey    string
}

func NewService(repo Repository, rec audit.Recorder) *Service {
	return &Service{repo: repo, audit: rec, tz: config.AssistantTimezone}
}

// SetAgent wires the LLM agent and permission loader for headless Ask calls.
func (s *Service) SetAgent(a AgentRunner, perms PermissionLoader) { s.agent, s.perms = a, perms }

// SetSender wires the outbound Telegram sender (used by alarm delivery).
func (s *Service) SetSender(sender Sender) { s.sender = sender }

// SetWeb keeps its timezone argument for compatibility; the demo uses Yakutsk for every account.
func (s *Service) SetWeb(webURL, botUsername, _ string) {
	s.webURL, s.botUsername = webURL, botUsername
}

// SetSTTEnabled reports whether voice transcription is configured.
func (s *Service) SetSTTEnabled(on bool) { s.sttEnabled = on }

// SetJobs wires the queue for delayed alarm delivery.
func (s *Service) SetJobs(j JobEnqueuer) { s.jobs = j }

// SetSTT wires the speech-to-text transcriber.
func (s *Service) SetSTT(t Transcriber) { s.stt = t }

// Transcribe recognizes voice audio, failing clearly when STT is not configured.
func (s *Service) Transcribe(ctx context.Context, audio []byte, filename string) (string, error) {
	if s.stt == nil {
		return "", apperr.Unavailable("stt_disabled", "голосовые сообщения не настроены: задайте STT_PROVIDER")
	}
	return s.stt.Transcribe(ctx, audio, filename)
}

// Status reports the caller's integration state for the web SPA.
func (s *Service) Status(ctx context.Context, p *reqctx.Principal) Status {
	st := Status{STTEnabled: s.sttEnabled}
	if _, err := s.repo.GetLinkByUser(ctx, p.UserID); err == nil {
		st.TelegramLinked = true
	}
	if acc, err := s.repo.GetAccount(ctx, p.UserID); err == nil {
		st.GoogleConnected = true
		st.GoogleEmail = acc.Email
		st.WorkCalendarID = acc.WorkCalendarID
		st.FamilyCalendarID = acc.FamilyCalendarID
	}
	return st
}

func (s *Service) loadItem(ctx context.Context, p *reqctx.Principal, id uuid.UUID, perm string) (ListItem, error) {
	it, err := s.repo.GetItem(ctx, id)
	if err != nil {
		return ListItem{}, err
	}
	if !p.CanAccess(perm, it.OwnerID) {
		return ListItem{}, apperr.NotFound("list item")
	}
	return it, nil
}

func (s *Service) CreateItem(ctx context.Context, p *reqctx.Principal, req CreateItemRequest) (ListItem, error) {
	it, err := s.repo.CreateItem(ctx, p.UserID, req.List, req.Title)
	if err != nil {
		return ListItem{}, err
	}
	s.auditListAddition(ctx, it)
	return it, nil
}

func (s *Service) auditListAddition(ctx context.Context, it ListItem) {
	s.audit.Record(ctx, audit.Event{Action: "assistant.list.add", ResourceType: "list_item", ResourceID: it.ID.String(),
		Metadata: map[string]any{"list": it.List, "title": it.Title}})
}

func (s *Service) ListItems(ctx context.Context, p *reqctx.Principal, list string, includeDone bool) ([]ListItem, error) {
	if !lists[list] {
		return nil, apperr.Validation(map[string]string{"list": "must be shopping or todo"})
	}
	return s.repo.ListItems(ctx, p.UserID, list, includeDone)
}

func (s *Service) UpdateItem(ctx context.Context, p *reqctx.Principal, id uuid.UUID, req UpdateItemRequest) (ListItem, error) {
	it, err := s.loadItem(ctx, p, id, PermWrite)
	if err != nil {
		return ListItem{}, err
	}
	if req.Title != nil {
		it.Title = strings.TrimSpace(*req.Title)
	}
	if req.Done != nil {
		it.Done = *req.Done
	}
	out, err := s.repo.UpdateItem(ctx, it)
	if err != nil {
		return ListItem{}, err
	}
	s.audit.Record(ctx, audit.Event{Action: "assistant.list.update", ResourceType: "list_item", ResourceID: id.String(),
		Metadata: map[string]any{"done": out.Done}})
	return out, nil
}

func (s *Service) DeleteItem(ctx context.Context, p *reqctx.Principal, id uuid.UUID) error {
	if _, err := s.loadItem(ctx, p, id, PermWrite); err != nil {
		return err
	}
	if err := s.repo.DeleteItem(ctx, id); err != nil {
		return err
	}
	s.audit.Record(ctx, audit.Event{Action: "assistant.list.delete", ResourceType: "list_item", ResourceID: id.String()})
	return nil
}
