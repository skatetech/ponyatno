package telegram

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"

	"boilerplate/internal/modules/assistant"
	"boilerplate/internal/shared/apperr"
	"github.com/google/uuid"
)

// A UUID + 128-bit arguments digest + decision fits within Telegram's 64-byte
// limit and binds the button to the action that was actually displayed.
func calendarCallback(id uuid.UUID, argsHash string, approve bool) (string, error) {
	hash, err := hex.DecodeString(argsHash)
	if err != nil || len(hash) != 32 {
		return "", fmt.Errorf("invalid approval hash")
	}
	raw := append(append([]byte{}, id[:]...), hash[:16]...)
	flag := byte(0)
	if approve {
		flag = 1
	}
	raw = append(raw, flag)
	return "ca:" + base64.RawURLEncoding.EncodeToString(raw), nil
}
func parseCalendarCallback(data string) (uuid.UUID, []byte, bool, error) {
	if !strings.HasPrefix(data, "ca:") {
		return uuid.Nil, nil, false, fmt.Errorf("invalid callback")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(data, "ca:"))
	if err != nil || len(raw) != 33 || raw[32] > 1 {
		return uuid.Nil, nil, false, fmt.Errorf("invalid callback")
	}
	id, err := uuid.FromBytes(raw[:16])
	return id, raw[16:32], raw[32] == 1, err
}
func (c *Client) SendConfirmation(ctx context.Context, chatID int64, confirmation assistant.CalendarConfirmation) error {
	yes, err := calendarCallback(confirmation.ID, confirmation.ArgsHash, true)
	if err != nil {
		return err
	}
	no, _ := calendarCallback(confirmation.ID, confirmation.ArgsHash, false)
	text, entities := formatMessage(confirmation.Text)
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("empty confirmation text")
	}
	offset := 0
	for i, caption := range splitCaptions(text) {
		length := textUnits(caption)
		payload := map[string]any{"chat_id": chatID, "text": caption}
		if i == 0 {
			// The action details start the card; keep its buttons together with them.
			payload["reply_markup"] = map[string]any{"inline_keyboard": [][]map[string]string{{{"text": "Подтвердить", "callback_data": yes}, {"text": "Отмена", "callback_data": no}}}}
		}
		if formatted := captionEntities(entities, offset, length); len(formatted) > 0 {
			payload["entities"] = formatted
		}
		if err := c.call(ctx, "sendMessage", payload, nil); err != nil {
			return err
		}
		offset += length
	}
	return nil
}
func (c *Client) AnswerCallback(ctx context.Context, id, text string) error {
	return c.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": id, "text": text}, nil)
}
func (c *Client) ClearConfirmation(ctx context.Context, chatID, messageID int64) error {
	return c.call(ctx, "editMessageReplyMarkup", map[string]any{"chat_id": chatID, "message_id": messageID, "reply_markup": map[string]any{"inline_keyboard": [][]any{}}}, nil)
}
func (h *MessageHandler) reply(ctx context.Context, chatID int64, reply assistant.TelegramReply) {
	if reply.Text != "" {
		h.send(ctx, chatID, reply.Text)
	}
	for _, confirmation := range reply.Confirmations {
		if err := h.client.SendConfirmation(ctx, chatID, confirmation); err != nil {
			slog.Warn("telegram: cannot send confirmation", "error", err.Error())
		}
	}
}
func (h *MessageHandler) callback(ctx context.Context, query *CallbackQuery) error {
	if query.From == nil || query.Message == nil || query.Message.Chat.Type != "private" || query.From.ID != query.Message.Chat.ID {
		return nil
	}
	id, hash, approve, err := parseCalendarCallback(query.Data)
	if err != nil {
		return h.client.AnswerCallback(ctx, query.ID, "Недействительная кнопка.")
	}
	_ = h.client.AnswerCallback(ctx, query.ID, "Обрабатываю…")
	reply, err := h.svc.DecideCalendar(ctx, query.From.ID, id, hash, approve)
	if err != nil {
		if apperr.Is(err, "agent_approval_decided") || apperr.Is(err, "agent_approval_expired") {
			_ = h.client.ClearConfirmation(ctx, query.Message.Chat.ID, query.Message.MessageID)
		}
		message := apperr.From(err).Message
		switch apperr.From(err).Code {
		case "not_found":
			message = "Подтверждение недоступно. Повторите команду."
		case "agent_approval_decided":
			message = "Это действие уже обработано."
		case "agent_approval_expired":
			message = "Срок подтверждения истёк. Повторите команду."
		case "agent_arguments_changed":
			message = "Действие изменилось. Повторите команду."
		}
		h.send(ctx, query.Message.Chat.ID, "Не удалось подтвердить: "+message)
		return nil
	}
	_ = h.client.ClearConfirmation(ctx, query.Message.Chat.ID, query.Message.MessageID)
	h.reply(ctx, query.Message.Chat.ID, reply)
	return nil
}
