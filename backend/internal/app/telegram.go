package app

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"boilerplate/internal/modules/assistant"
	"boilerplate/internal/modules/auth"
	"boilerplate/internal/modules/health"
	"boilerplate/internal/modules/permissions"
	"boilerplate/internal/modules/telegram"
	"boilerplate/internal/platform/config"
	"boilerplate/internal/shared/apperr"
)

// telegramStore adapts the assistant link repository to auth.TelegramStore.
type telegramStore struct{ repo *assistant.PgRepository }

func (s telegramStore) UserIDByTelegram(ctx context.Context, tgID int64) (uuid.UUID, error) {
	l, err := s.repo.GetLink(ctx, tgID)
	if err != nil {
		return uuid.UUID{}, err
	}
	return l.UserID, nil
}

func (s telegramStore) LinkTelegram(ctx context.Context, tgID int64, userID uuid.UUID) error {
	_, err := s.repo.CreateLink(ctx, tgID, tgID, userID, config.AssistantTimezone)
	return err
}

type telegramPermissions struct {
	users       *auth.PgRepository
	permissions *permissions.Service
}

func (p telegramPermissions) Effective(ctx context.Context, id uuid.UUID) (map[string]struct{}, error) {
	user, err := p.users.GetUserByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if !user.IsActive {
		return nil, apperr.New(http.StatusForbidden, "account_disabled", "Аккаунт отключён")
	}
	return p.permissions.Effective(ctx, id)
}

// wireTelegram binds the assistant to the agent and (when a bot token is set)
// builds the Telegram client and single-instance poller.
func (a *App) wireTelegram() {
	a.Assistant.SetAgent(a.Agent, telegramPermissions{users: auth.NewRepository(a.Pool), permissions: a.Permissions})
	a.Assistant.SetWeb(a.Cfg.Telegram.WebURL, a.Cfg.Telegram.BotUsername, a.Cfg.AssistantTZ)
	a.Assistant.SetSTTEnabled(a.Cfg.STT.Enabled())
	a.Assistant.SetSTT(assistant.NewSTT(a.Cfg.STT))
	if !a.Cfg.Telegram.Enabled() {
		return
	}
	client := telegram.NewClient(a.Cfg.Telegram.Token, a.Cfg.Telegram.Proxy)
	a.TelegramClient = client
	a.Assistant.SetSender(client)
	handler := telegram.NewMessageHandler(a.Assistant, client)
	repo := assistant.NewRepository(a.Pool)
	delivery := telegram.RegisterUpdates(a.Queue, a.Registry, handler, a.Locker, repo)
	a.TelegramPoller = telegram.NewPoller(client, repo, delivery, a.Locker)
}

func (a *App) registerTelegramHealth() {
	a.Health.Add("telegram", false, func(context.Context) health.Result {
		if a.Cfg.Telegram.Token == "" {
			return health.Degraded("TELEGRAM_BOT_TOKEN is not set; bot is disabled")
		}
		return health.OK()
	})
}
