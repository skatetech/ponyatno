package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"boilerplate/internal/modules/assistant"
	"boilerplate/internal/platform/queue"
	"github.com/google/uuid"
)

func TestConfirmationButtonPayloadAndNativeKeyboard(t *testing.T) {
	id := uuid.New()
	hash := strings.Repeat("ab", 32)
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var raw map[string]any
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			t.Error(err)
		}
		rows := raw["reply_markup"].(map[string]any)["inline_keyboard"].([]any)
		for i, b := range rows[0].([]any) {
			button := b.(map[string]any)
			data := button["callback_data"].(string)
			if len([]byte(data)) > 64 {
				t.Error("callback exceeds Telegram limit")
			}
			got, prefix, yes, err := parseCalendarCallback(data)
			if err != nil || got != id || len(prefix) != 16 || yes != (i == 0) {
				t.Fatalf("invalid callback: %s %v", data, err)
			}
		}
		okResult(w, Message{})
	})
	if err := c.SendConfirmation(context.Background(), 42, assistant.CalendarConfirmation{ID: id, ArgsHash: hash, Text: "Удалить встречу?"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "ca:bad", "other:abc", strings.Repeat("a", 70)} {
		if _, _, _, err := parseCalendarCallback(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestCallbackUpdatesAreAcceptedIntoDeliveryQueue(t *testing.T) {
	q := &updateQueue{}
	d := &updateDelivery{queue: q}
	u := Update{UpdateID: 123, CallbackQuery: &CallbackQuery{ID: "q", From: &User{ID: 42}, Message: &Message{MessageID: 5, Chat: Chat{ID: 42, Type: "private"}}, Data: "button"}}
	if err := d.Accept(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	if q.task.Type != taskUpdate || len(q.task.Payload) == 0 {
		t.Fatalf("callback dropped: %+v", q.task)
	}
	var got Update
	if err := json.Unmarshal(q.task.Payload, &got); err != nil || got.CallbackQuery == nil {
		t.Fatal("callback not serialized")
	}
	q.task = queue.Task{}
	u.CallbackQuery.Message.Chat.Type = "group"
	_ = d.Accept(context.Background(), u)
	if q.task.Type != "" {
		t.Fatal("group callback accepted")
	}
}
