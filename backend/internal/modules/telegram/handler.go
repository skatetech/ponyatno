package telegram

import (
	"context"
	"log/slog"
	"strings"

	"github.com/google/uuid"

	"boilerplate/internal/modules/assistant"
	"boilerplate/internal/shared/apperr"
)

const helpText = "Я личный ассистент. Спрашивайте о своей жизни обычными словами:\n" +
	"• «Какие у меня сегодня планы?»\n" +
	"• «Есть новые письма?»\n" +
	"• «Что мне купить?» / «Добавь молоко в покупки»\n" +
	"• «Поставь будильник на 7:00»\n\n" +
	"Команды: /start — меню, /link — привязать существующий аккаунт, /list — покупки, /todo — дела, /today — календарь, /mail — почта, /alarms — будильники, /settings — настройки, /app — приложение.\n\n" +
	"Ввод: /buy название, /task название, /alarm ЧЧ:ММ текст, /findmail запрос.\n" +
	"Календарь: /newevent ID календаря | название | ГГГГ-ММ-ДД ЧЧ:ММ, /moveevent ID календаря | код | ГГГГ-ММ-ДД ЧЧ:ММ, /cancelevent ID календаря | код. Перенос и удаление требуют подтверждения кнопкой. Список доступных календарей можно спросить у бота."

// MessageHandler routes Telegram updates to the assistant domain.
type MessageHandler struct {
	svc    *assistant.Service
	client *Client
}

func NewMessageHandler(svc *assistant.Service, client *Client) *MessageHandler {
	return &MessageHandler{svc: svc, client: client}
}

func (h *MessageHandler) Handle(ctx context.Context, u Update) error {
	if u.CallbackQuery != nil {
		return h.callback(ctx, u.CallbackQuery)
	}
	if u.Message == nil {
		return nil
	}
	m := u.Message
	// Personal data must never be posted to groups, and /start link codes must
	// not be hijackable by other members: only private chats are served.
	if (m.Chat.Type != "" && m.Chat.Type != "private") || m.From == nil || m.From.ID != m.Chat.ID {
		return nil
	}
	chatID := m.Chat.ID
	tgID := m.SenderID()
	text := strings.TrimSpace(m.Text)
	switch command(text) {
	case "/start":
		fields := strings.Fields(text)
		if len(fields) == 2 && strings.HasPrefix(fields[1], "google_") {
			id, err := uuid.Parse(strings.TrimPrefix(fields[1], "google_"))
			if err != nil || h.svc.CompleteMiniAppGoogle(ctx, tgID, id) != nil {
				h.send(ctx, chatID, "Ссылка подтверждения недействительна. Начните подключение заново через /app.")
			} else {
				h.send(ctx, chatID, "Google подключён. Откройте /settings и выберите рабочий и семейный календари.")
			}
			return nil
		}
		return h.client.SendWebApp(ctx, chatID, h.svc.MiniAppURL())
	case "/link":
		if _, err := h.svc.GetLink(ctx, tgID); err == nil {
			h.send(ctx, chatID, "Telegram уже привязан.")
			return nil
		} else if !apperr.Is(err, "not_found") {
			return err
		}
		code, err := h.svc.CreateLinkCode(ctx, tgID, chatID)
		if err != nil {
			return err
		}
		h.send(ctx, chatID, "Введите этот код в настройках ассистента на сайте в течение 15 минут: "+code)
	case "/help":
		h.send(ctx, chatID, helpText)
	case "/today", "/mail", "/list", "/todo", "/alarms", "/summary":
		screen := map[string]string{"/today": "events", "/mail": "mail", "/list": "shopping", "/todo": "todo", "/alarms": "alarms", "/summary": "admin"}[command(text)]
		h.screen(ctx, tgID, chatID, screen)
	case "/app", "/settings":
		return h.client.SendWebApp(ctx, chatID, h.svc.MiniAppURL())
	case "/buy", "/task", "/rename", "/alarm", "/findmail", "/newevent", "/moveevent", "/cancelevent":
		return h.commandAction(ctx, tgID, chatID, u.UpdateID, command(text), strings.TrimSpace(strings.TrimPrefix(text, strings.Fields(text)[0])))
	default:
		if m.Audio != nil {
			h.voice(ctx, tgID, chatID, m.Audio)
			return nil
		}
		if m.Voice != nil {
			h.voice(ctx, tgID, chatID, m.Voice)
			return nil
		}
		if text != "" {
			h.text(ctx, tgID, chatID, text)
		}
	}
	return nil
}

// List commands read current data without an LLM round-trip.
func (h *MessageHandler) screen(ctx context.Context, tgID, chatID int64, screen string) {
	link, err := h.svc.GetLink(ctx, tgID)
	if err != nil {
		h.send(ctx, chatID, "Сначала привяжите аккаунт: /start")
		return
	}
	result, err := h.svc.TelegramScreen(ctx, link, screen)
	if err == nil {
		h.send(ctx, chatID, result)
	} else {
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
	h.reply(ctx, chatID, answer)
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
	text, err := h.svc.Transcribe(ctx, audio, path)
	if err != nil {
		h.send(ctx, chatID, "Не удалось распознать речь: "+apperr.From(err).Message)
		return
	}
	answer, err := h.svc.Ask(ctx, link, text)
	if err != nil {
		h.send(ctx, chatID, "Ошибка: "+apperr.From(err).Message)
		return
	}
	transcript := strings.Join(strings.Fields(text), " ")
	// Speech is literal text: spoken markup must not style the transcript.
	transcript = literalMessageText(transcript)
	answer.Text = strings.TrimSpace(answer.Text)
	footer := "Распознано:\n> " + transcript
	if len(answer.Confirmations) > 0 {
		last := len(answer.Confirmations) - 1
		answer.Confirmations[last].Text = strings.TrimSpace(answer.Confirmations[last].Text) + "\n\n" + footer
	} else {
		if answer.Text != "" {
			answer.Text += "\n\n"
		}
		answer.Text += footer
	}
	h.reply(ctx, chatID, answer)
}

func (h *MessageHandler) commandAction(ctx context.Context, tgID, chatID, updateID int64, action, input string) error {
	link, err := h.svc.GetLink(ctx, tgID)
	if err != nil {
		h.send(ctx, chatID, "Сначала привяжите аккаунт: /start")
		return nil
	}
	switch action {
	case "/buy", "/task":
		list := assistant.ListShopping
		if action == "/task" {
			list = assistant.ListTodo
		}
		if input == "" {
			h.send(ctx, chatID, "Введите название после "+action)
			return nil
		}
		created, addErr := h.svc.AddTelegramItem(ctx, link, updateID, list, input)
		if addErr == nil {
			if created {
				h.screen(ctx, tgID, chatID, list)
			}
			return nil
		}
		if apperr.From(addErr).Status >= 500 {
			return addErr
		}
		err = addErr
	case "/rename":
		idText, title, _ := strings.Cut(input, " ")
		id, parseErr := uuid.Parse(idText)
		if parseErr != nil || strings.TrimSpace(title) == "" {
			h.send(ctx, chatID, "Формат: /rename ID новое название")
			return nil
		}
		err = h.svc.RenameTelegramItem(ctx, link, id, title)
		if err == nil {
			h.send(ctx, chatID, "Название обновлено.")
			return nil
		}
	case "/alarm":
		when, message, _ := strings.Cut(input, " ")
		err = h.svc.AddTelegramAlarm(ctx, link, when, strings.TrimSpace(message))
		if err == nil {
			h.screen(ctx, tgID, chatID, "alarms")
			return nil
		}
	case "/moveevent", "/cancelevent":
		var reply assistant.TelegramReply
		reply, err = h.svc.ConfirmCalendarCommand(ctx, link, action, input)
		if err == nil {
			h.reply(ctx, chatID, reply)
			return nil
		}
	case "/newevent":
		var result string
		result, err = h.svc.TelegramCalendarAction(ctx, link, action, input)
		if err == nil {
			h.send(ctx, chatID, result)
			return nil
		}
	case "/findmail":
		var result string
		result, err = h.svc.SearchTelegramMail(ctx, link, input)
		if err == nil {
			h.send(ctx, chatID, result)
			return nil
		}
	}
	h.send(ctx, chatID, "Ошибка: "+apperr.From(err).Message)
	return nil
}
