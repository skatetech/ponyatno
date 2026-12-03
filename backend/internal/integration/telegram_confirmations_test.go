//go:build integration

package integration

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"boilerplate/internal/modules/agent"
	"boilerplate/internal/modules/ai"
	"boilerplate/internal/modules/assistant"
	"boilerplate/internal/modules/audit"
	"boilerplate/internal/modules/telegram"
	"boilerplate/internal/platform/lock"
	"boilerplate/internal/platform/pubsub"
	"boilerplate/internal/platform/queue"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/tools"
	"github.com/google/uuid"
)

type calendarApprovalPerms struct{}

func (calendarApprovalPerms) Effective(context.Context, uuid.UUID) (map[string]struct{}, error) {
	return map[string]struct{}{agent.PermUse: {}, "ai:use": {}, assistant.PermRead: {}, assistant.PermWrite: {}}, nil
}

func TestTelegramCalendarConfirmationRoundTrip(t *testing.T) {
	cases := []struct {
		name, command, tool string
		approve, natural    bool
	}{
		{"delete approve", "/cancelevent work | event | да", "calendar_cancel_event", true, false},
		{"delete reject", "/cancelevent work | event", "calendar_cancel_event", false, false},
		{"move approve", "/moveevent family | event | 2030-12-10 11:00", "calendar_reschedule_event", true, false},
		{"move reject", "/moveevent family | event | 2030-12-10 11:00", "calendar_reschedule_event", false, false},
		{"model tool call", "удали встречу", "calendar_cancel_event", true, true},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			user := newUser(t)
			repo := assistant.NewRepository(pool)
			tgID := time.Now().UnixNano()
			if _, err := repo.CreateLink(ctx, tgID, tgID, user.ID, "Asia/Yakutsk"); err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			registry := tools.NewRegistry()
			registry.MustRegister(tools.Tool{Name: tt.tool, Description: "Calendar operation", Permission: assistant.PermWrite, Schema: json.RawMessage(`{"type":"object","properties":{"calendar":{"type":"string"},"event_id":{"type":"string"},"start":{"type":"string"},"end":{"type":"string"}},"required":["calendar","event_id"],"additionalProperties":false}`), Handler: func(context.Context, json.RawMessage) (string, error) {
				calls.Add(1)
				return "Событие изменено.", nil
			}})
			model := &blockingModel{reply: func(_ context.Context, _ int, req ai.Request) (*ai.Response, error) {
				if len(req.Messages) > 0 && req.Messages[len(req.Messages)-1].Role == ai.RoleTool {
					return &ai.Response{Content: "Готово", FinishReason: "stop"}, nil
				}
				return &ai.Response{ToolCalls: []ai.ToolCall{{ID: "calendar-call", Name: tt.tool, Arguments: json.RawMessage(`{"calendar":"work","event_id":"event"}`)}}, FinishReason: "tool_calls"}, nil
			}}
			cfg := agent.DefaultConfig()
			cfg.Memory.Enabled = false
			cfg.RAG.Default = false
			agentSvc := agent.NewService(agent.Deps{Repo: agent.NewRepository(pool), Model: model, Tools: registry, PubSub: pubsub.NewHub(nil), Perms: calendarApprovalPerms{}, Audit: audit.NewMemory(), Config: cfg})
			agentSvc.Events().PollInterval = 10 * time.Millisecond
			t.Cleanup(func() { agentSvc.Manager().Shutdown(5 * time.Second) })
			svc := assistant.NewService(repo, audit.NewMemory())
			svc.SetAgent(agentSvc, calendarApprovalPerms{})
			sent := make(chan map[string]any, 32)
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload map[string]any
				_ = json.NewDecoder(r.Body).Decode(&payload)
				if strings.HasSuffix(r.URL.Path, "/sendMessage") {
					sent <- payload
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
			}))
			t.Cleanup(api.Close)
			client := telegram.NewClient("test-token", "")
			client.Base = api.URL
			handler := telegram.NewMessageHandler(svc, client)
			queueRegistry := queue.NewRegistry()
			q := queue.NewMemory(queueRegistry, 1)
			delivery := telegram.RegisterUpdates(q, queueRegistry, handler, lock.NewMemory(), repo)
			runCtx, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() { _ = q.Run(runCtx); close(done) }()
			t.Cleanup(func() { cancel(); <-done })
			accept := func(update telegram.Update) {
				t.Helper()
				if err := delivery.Accept(ctx, update); err != nil {
					t.Fatal(err)
				}
				eventually(t, "Telegram update processed", q.Idle)
				if len(q.Dead()) > 0 {
					t.Fatalf("delivery failed: %v", q.Dead())
				}
			}
			updateID := time.Now().UnixNano()
			accept(telegram.Update{UpdateID: updateID, Message: &telegram.Message{From: &telegram.User{ID: tgID}, Chat: telegram.Chat{ID: tgID, Type: "private"}, Text: tt.command}})
			if calls.Load() != 0 {
				t.Fatal("calendar changed before clicking confirmation")
			}
			var card map[string]any
			for len(sent) > 0 {
				candidate := <-sent
				if candidate["reply_markup"] != nil {
					card = candidate
				}
			}
			if card == nil {
				t.Fatal("no confirmation keyboard")
			}
			buttons := card["reply_markup"].(map[string]any)["inline_keyboard"].([]any)[0].([]any)
			index := 1
			if tt.approve {
				index = 0
			}
			data := buttons[index].(map[string]any)["callback_data"].(string)
			raw, _ := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(data, "ca:"))
			approvalID, _ := uuid.FromBytes(raw[:16])
			callback := func(actor int64, value string) telegram.Update {
				updateID++
				return telegram.Update{UpdateID: updateID, CallbackQuery: &telegram.CallbackQuery{ID: "callback", From: &telegram.User{ID: actor}, Message: &telegram.Message{MessageID: 55, Chat: telegram.Chat{ID: actor, Type: "private"}}, Data: value}}
			}
			if tt.name == "delete approve" {
				// Buttons keep working after the process that created them has stopped.
				agentSvc.Manager().Shutdown(5 * time.Second)
				resumed := agent.NewService(agent.Deps{Repo: agent.NewRepository(pool), Model: model, Tools: registry, PubSub: pubsub.NewHub(nil), Perms: calendarApprovalPerms{}, Audit: audit.NewMemory(), Config: cfg})
				resumed.Events().PollInterval = 10 * time.Millisecond
				t.Cleanup(func() { resumed.Manager().Shutdown(5 * time.Second) })
				svc.SetAgent(resumed, calendarApprovalPerms{})
			}
			// Neither calendar remapping nor OAuth replacement can retarget an old button.
			if _, err := repo.UpsertAccount(ctx, user.ID, "test@example.com", []byte("new-token"), "scopes", "other-work", "other-family"); !apperr.Is(err, "google_calendar_action_pending") {
				t.Fatalf("account switched under pending approval: %v", err)
			}
			if _, err := repo.UpdateSelectedCalendars(ctx, user.ID, []byte("token"), []byte(`[{"id":"changed","name":"Другой"}]`)); !apperr.Is(err, "google_calendar_action_pending") {
				t.Fatalf("changed calendars during approval: %v", err)
			}

			if _, err := repo.UpdateGoogleCalendars(ctx, user.ID, []byte("token"), "other-work", "other-family"); !apperr.Is(err, "google_calendar_action_pending") {
				t.Fatalf("calendar aliases changed under pending approval: %v", err)
			}
			// Typing yes redisplays the stored confirmation and never authorizes it.
			updateID++
			accept(telegram.Update{UpdateID: updateID, Message: &telegram.Message{From: &telegram.User{ID: tgID}, Chat: telegram.Chat{ID: tgID, Type: "private"}, Text: "да"}})
			if calls.Load() != 0 {
				t.Fatal("text bypassed button confirmation")
			}
			// The same Telegram actor cannot approve changed arguments.
			bad := append([]byte{}, raw...)
			bad[16] ^= 1
			accept(callback(tgID, "ca:"+base64.RawURLEncoding.EncodeToString(bad)))
			if calls.Load() != 0 {
				t.Fatal("tampered button executed")
			}
			other := newUser(t)
			otherTG := time.Now().UnixNano()
			if _, err := repo.CreateLink(ctx, otherTG, otherTG, other.ID, "UTC"); err != nil {
				t.Fatal(err)
			}
			accept(callback(otherTG, data))
			if calls.Load() != 0 {
				t.Fatal("foreign user approved action")
			}
			clicked := callback(tgID, data)
			accept(clicked)
			want := int32(0)
			if tt.approve {
				want = 1
			}
			if calls.Load() != want {
				t.Fatalf("action count %d want %d", calls.Load(), want)
			}
			stored, err := agent.NewRepository(pool).GetApproval(ctx, approvalID)
			status := agent.ApprovalRejected
			if tt.approve {
				status = agent.ApprovalApproved
			}
			if err != nil || stored.Status != status {
				t.Fatalf("decision not saved: %+v %v", stored, err)
			}
			accept(clicked)              // Redelivered update.
			accept(callback(tgID, data)) // A separate second click.
			if calls.Load() != want {
				t.Fatal("repeated click executed action twice")
			}
		})
	}
}
