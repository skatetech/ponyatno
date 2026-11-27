package telegram

import (
	"context"
	"log/slog"
	"strings"

	"boilerplate/internal/modules/assistant"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/apperr"
)

const helpText = "Я личный ассистент. Спрашивайте о своей жизни обычными словами:\n" +
	"• «Какие у меня сегодня планы?»\n" +
	"• «Есть новые письма?»\n" +
	"• «Что мне купить?» / «Добавь молоко в покупки»\n" +
	"• «Поставь будильник на 7:00»\n\n" +
	"Команды: /start — привязка аккаунта, /today — планы на день, /mail — непрочитанные письма, /help — эта справка."

// MessageHandler routes Telegram updates to the assistant domain.
type MessageHandler struct {
	svc    *assistant.Service
	client *Client
}

func NewMessageHandler(svc *assistant.Service, client *Client) *MessageHandler {
	return &MessageHandler{svc: svc, client: client}
}

func (h *MessageHandler) Handle(ctx context.Context, u Update) {
	if u.WidgetQuery != nil {
		q := u.WidgetQuery
		h.svc.HandleWidgetQuery(ctx, assistant.WidgetQuery{
			ID: q.ID, FromID: q.From.ID, ChatID: q.Chat.ID, MessageID: q.MessageID, Data: q.Data,
		})
		return
	}
	if u.Message == nil {
		return
	}
	m := u.Message
	// Personal data must never be posted to groups, and /start link codes must
	// not be hijackable by other members: only private chats are served.
	if m.Chat.Type != "" && m.Chat.Type != "private" {
		return
	}
	chatID := m.Chat.ID
	tgID := m.SenderID()
	text := strings.TrimSpace(m.Text)
	switch command(text) {
	case "/start":
		h.start(ctx, tgID, chatID)
	case "/help":
		h.send(ctx, chatID, helpText)
	case "/today":
		h.widget(ctx, tgID, chatID, h.svc.SendEventsWidget)
	case "/mail":
		h.widget(ctx, tgID, chatID, h.svc.SendMailWidget)
	case "/list":
		h.widget(ctx, tgID, chatID, func(ctx context.Context, l sqlcgen.TelegramLink) error {
			return h.svc.SendListWidget(ctx, l, "shopping")
		})
	case "/todo":
		h.widget(ctx, tgID, chatID, func(ctx context.Context, l sqlcgen.TelegramLink) error { return h.svc.SendListWidget(ctx, l, "todo") })
	case "/alarms":
		h.widget(ctx, tgID, chatID, h.svc.SendAlarmsWidget)
	default:
		if m.Voice != nil {
			h.voice(ctx, tgID, chatID, m.Voice)
			return
		}
		if text != "" {
			h.text(ctx, tgID, chatID, text)
		}
	}
}

// widget sends a widget for a linked user (deterministic, no LLM round-trip).
func (h *MessageHandler) widget(ctx context.Context, tgID, chatID int64, fn func(context.Context, sqlcgen.TelegramLink) error) {
	link, err := h.svc.GetLink(ctx, tgID)
	if err != nil {
		h.send(ctx, chatID, "Сначала привяжите аккаунт: /start")
		return
	}
	if err := fn(ctx, link); err != nil {
		h.send(ctx, chatID, "Ошибка: "+apperr.From(err).Message)
	}
}

func command(text string) string {
	if !strings.HasPrefix(text, "/") {
		return ""
	}
	cmd := strings.Fields(text)[0]
	if i := strings.IndexByte(cmd, '@'); i >= 0 {
		cmd = cmd[:i]
	}
	return strings.ToLower(cmd)
}

func (h *MessageHandler) send(ctx context.Context, chatID int64, text string) {
	if err := h.client.SendMessage(ctx, chatID, text); err != nil {
		slog.Warn("telegram: cannot send message", "error", err.Error())
	}
}

func (h *MessageHandler) start(ctx context.Context, tgID, chatID int64) {
	if _, err := h.svc.GetLink(ctx, tgID); err == nil {
		h.send(ctx, chatID, "С возвращением! Задавайте вопросы о планах, почте и списках. /help — справка.")
		return
	}
	code, err := h.svc.CreateLinkCode(ctx, tgID, chatID)
	if err != nil {
		h.send(ctx, chatID, "Не удалось создать код привязки: "+apperr.From(err).Message)
		return
	}
	h.send(ctx, chatID, "Привяжите аккаунт в веб-интерфейсе (код действует 15 минут):\n"+h.svc.LinkURL(code))
}

func (h *MessageHandler) text(ctx context.Context, tgID, chatID int64, text string) {
	link, err := h.svc.GetLink(ctx, tgID)
	if err != nil {
		h.send(ctx, chatID, "Сначала привяжите аккаунт: /start")
		return
	}
	_ = h.client.SendChatAction(ctx, chatID, "typing")
	answer, err := h.svc.Ask(ctx, link, text)
	if err != nil {
		h.send(ctx, chatID, "Ошибка: "+apperr.From(err).Message)
		return
	}
	h.send(ctx, chatID, answer)
}

func (h *MessageHandler) voice(ctx context.Context, tgID, chatID int64, v *Voice) {
	link, err := h.svc.GetLink(ctx, tgID)
	if err != nil {
		h.send(ctx, chatID, "Сначала привяжите аккаунт: /start")
		return
	}
	if v.FileSize > 20<<20 {
		h.send(ctx, chatID, "Аудиосообщение слишком большое (лимит 20 МБ).")
		return
	}
	_ = h.client.SendChatAction(ctx, chatID, "typing")
	path, err := h.client.GetFile(ctx, v.FileID)
	if err != nil {
		h.send(ctx, chatID, "Не удалось получить аудио: "+apperr.From(err).Message)
		return
	}
	audio, err := h.client.DownloadFile(ctx, path)
	if err != nil {
		h.send(ctx, chatID, "Не удалось скачать аудио: "+apperr.From(err).Message)
		return
	}
	text, err := h.svc.Transcribe(ctx, audio, "voice.ogg")
	if err != nil {
		h.send(ctx, chatID, "Не удалось распознать речь: "+apperr.From(err).Message)
		return
	}
	answer, err := h.svc.Ask(ctx, link, text)
	if err != nil {
		h.send(ctx, chatID, "Ошибка: "+apperr.From(err).Message)
		return
	}
	h.send(ctx, chatID, "🎤 Распознано: «"+text+"»\n\n"+answer)
}
