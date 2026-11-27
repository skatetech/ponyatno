package assistant

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/modules/agent"
	"boilerplate/internal/modules/audit"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/platform/observability"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
)

// AgentRunner is the slice of the agent service the assistant needs.
type AgentRunner interface {
	Chat(ctx context.Context, p *reqctx.Principal, req agent.ChatRequest) (agent.Execution, error)
	Wait(ctx context.Context, p *reqctx.Principal, id uuid.UUID) (agent.ChatResponse, error)
}

// PermissionLoader rebuilds a user's effective permissions for headless calls.
type PermissionLoader interface {
	Effective(ctx context.Context, userID uuid.UUID) (map[string]struct{}, error)
}

// Sender delivers outbound Telegram messages and widgets (implemented by
// telegram.Client). Widget methods return primitives to avoid an import cycle.
type Sender interface {
	SendMessage(ctx context.Context, chatID int64, text string) error
	SendWidget(ctx context.Context, chatID int64, html, caption, chatData string, allowQueries bool) (int64, error)
	EditMessageWidgetData(ctx context.Context, chatID, messageID int64, chatData string) error
	AnswerWidgetQuery(ctx context.Context, queryID, data string) error
}

// CreateLinkCode issues a short-lived code the user follows into the web SPA to
// bind their Telegram account to an app user.
func (s *Service) CreateLinkCode(ctx context.Context, telegramUserID, chatID int64) (string, error) {
	code := uuid.NewString()
	if _, err := s.repo.CreateCode(ctx, code, telegramUserID, chatID, time.Now().Add(15*time.Minute)); err != nil {
		return "", err
	}
	return code, nil
}

// LinkByCode consumes a code and binds the Telegram user to the app user.
func (s *Service) LinkByCode(ctx context.Context, code string, userID uuid.UUID) (sqlcgen.TelegramLink, error) {
	c, err := s.repo.ConsumeCode(ctx, code)
	if err != nil {
		return sqlcgen.TelegramLink{}, apperr.BadRequest("код привязки недействителен или истёк")
	}
	_ = s.repo.DeleteLink(ctx, c.TelegramUserID)
	_ = s.repo.DeleteLinkByUser(ctx, userID) // one link per app user
	link, err := s.repo.CreateLink(ctx, c.TelegramUserID, c.ChatID, userID, s.tz)
	if err != nil {
		return sqlcgen.TelegramLink{}, err
	}
	s.audit.Record(ctx, audit.Event{Action: "assistant.telegram.link", ResourceType: "telegram_link", ResourceID: link.ID.String(),
		Metadata: map[string]any{"user_id": userID.String()}})
	return link, nil
}

func (s *Service) GetLink(ctx context.Context, telegramUserID int64) (sqlcgen.TelegramLink, error) {
	return s.repo.GetLink(ctx, telegramUserID)
}

func (s *Service) GetLinkByUser(ctx context.Context, userID uuid.UUID) (sqlcgen.TelegramLink, error) {
	return s.repo.GetLinkByUser(ctx, userID)
}

// LinkURL builds the SPA URL the bot sends in /start.
func (s *Service) LinkURL(code string) string {
	return fmt.Sprintf("%s/assistant?code=%s", s.webURL, code)
}

// principalFor rebuilds the user's effective permissions for a headless call.
func (s *Service) principalFor(ctx context.Context, link sqlcgen.TelegramLink) (context.Context, *reqctx.Principal, error) {
	perms, err := s.perms.Effective(ctx, link.UserID)
	if err != nil {
		return ctx, nil, err
	}
	p := &reqctx.Principal{UserID: link.UserID, Perms: perms}
	return reqctx.WithPrincipal(ctx, p), p, nil
}

// TodayText is the deterministic /today fast-path (no LLM round-trip).
func (s *Service) TodayText(ctx context.Context, link sqlcgen.TelegramLink) (string, error) {
	ctx, p, err := s.principalFor(ctx, link)
	if err != nil {
		return "", err
	}
	return s.ListEventsText(ctx, p, "today", "both")
}

// MailText is the deterministic /mail fast-path (no LLM round-trip).
func (s *Service) MailText(ctx context.Context, link sqlcgen.TelegramLink) (string, error) {
	ctx, p, err := s.principalFor(ctx, link)
	if err != nil {
		return "", err
	}
	return s.UnreadMailText(ctx, p, 5, "")
}

// Ask runs the agent headlessly for a linked Telegram user and returns the
// final answer text. The conversation is persisted per Telegram user.
func (s *Service) Ask(ctx context.Context, link sqlcgen.TelegramLink, text string) (string, error) {
	if s.agent == nil || s.perms == nil {
		return "", apperr.Unavailable("assistant_not_configured", "агент не настроен")
	}
	perms, err := s.perms.Effective(ctx, link.UserID)
	if err != nil {
		return "", err
	}
	p := &reqctx.Principal{UserID: link.UserID, Perms: perms}
	ctx = reqctx.WithPrincipal(ctx, p)
	ctx = observability.WithTrace(ctx, link.UserID.String(), "assistant")
	useRAG := false
	req := agent.ChatRequest{Message: text, UseRAG: &useRAG}
	if link.ConversationID != nil {
		req.ConversationID = link.ConversationID
	}
	ex, err := s.agent.Chat(ctx, p, req)
	if err != nil {
		return "", err
	}
	if link.ConversationID == nil {
		_ = s.repo.SetConversation(ctx, link.TelegramUserID, ex.ConversationID)
	}
	resp, err := s.agent.Wait(ctx, p, ex.ID)
	if err != nil {
		return "", err
	}
	if resp.Execution.Status == agent.StatusWaitingForApproval {
		return "Это действие требует подтверждения. Откройте веб-интерфейс ассистента.", nil
	}
	if resp.Message != nil && resp.Message.Content != "" {
		return resp.Message.Content, nil
	}
	if resp.Execution.Error != "" {
		return "", apperr.Internal(fmt.Errorf("agent: %s", resp.Execution.Error))
	}
	return "Не удалось получить ответ. Попробуйте ещё раз.", nil
}
