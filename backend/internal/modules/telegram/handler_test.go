package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/modules/agent"
	"boilerplate/internal/modules/assistant"
	"boilerplate/internal/modules/audit"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
)

type fakeRepo struct {
	assistant.Repository
	mu   sync.Mutex
	link *sqlcgen.TelegramLink
	code string
}

func (r *fakeRepo) GetLink(_ context.Context, tgID int64) (sqlcgen.TelegramLink, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.link != nil && r.link.TelegramUserID == tgID {
		return *r.link, nil
	}
	return sqlcgen.TelegramLink{}, apperr.NotFound("telegram link")
}
func (r *fakeRepo) CreateCode(_ context.Context, code string, tgID, chatID int64, exp time.Time) (sqlcgen.TelegramLinkCode, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.code = code
	return sqlcgen.TelegramLinkCode{Code: code, TelegramUserID: tgID, ChatID: chatID, ExpiresAt: exp}, nil
}
func (r *fakeRepo) SetConversation(context.Context, int64, uuid.UUID) error { return nil }

type fakeAgent struct{ answer string }

func (a fakeAgent) Chat(context.Context, *reqctx.Principal, agent.ChatRequest) (agent.Execution, error) {
	return agent.Execution{ID: uuid.New(), ConversationID: uuid.New()}, nil
}
func (a fakeAgent) Wait(context.Context, *reqctx.Principal, uuid.UUID) (agent.ChatResponse, error) {
	return agent.ChatResponse{Message: &agent.Message{Content: a.answer}, Execution: agent.Execution{Status: "COMPLETED"}}, nil
}

type fakePerms struct{}

func (fakePerms) Effective(context.Context, uuid.UUID) (map[string]struct{}, error) {
	return map[string]struct{}{"ai:use": {}, "agent:use": {}, "assistant:read": {}, "assistant:write": {}}, nil
}

func setupHandler(t *testing.T, repo *fakeRepo, answer string) (*MessageHandler, *[]string) {
	t.Helper()
	svc := assistant.NewService(repo, audit.NewMemory())
	svc.SetAgent(fakeAgent{answer: answer}, fakePerms{})
	svc.SetWeb("http://localhost:5173", "mybot", "Europe/Moscow")
	var sent []string
	var mu sync.Mutex
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path != "/botTEST_TOKEN/sendChatAction" {
			if r.URL.Path != "/botTEST_TOKEN/sendWidget" {
				t.Errorf("unexpected method %s", r.URL.Path)
			}
			txt, _ := body["caption"].(string)
			mu.Lock()
			sent = append(sent, txt)
			mu.Unlock()
		}
		okResult(w, map[string]any{})
	})
	return NewMessageHandler(svc, client), &sent
}

func TestStartCreatesLink(t *testing.T) {
	repo := &fakeRepo{}
	h, sent := setupHandler(t, repo, "")
	_ = h.Handle(context.Background(), Update{UpdateID: 1, Message: &Message{Text: "/start", From: &User{ID: 100}, Chat: Chat{ID: 100}}})
	if repo.code == "" {
		t.Fatal("expected a link code to be created")
	}
	if len(*sent) != 1 || !strings.Contains((*sent)[0], "/assistant?code=") {
		t.Fatalf("start reply: %v", *sent)
	}
}

func TestTextAsksAgent(t *testing.T) {
	repo := &fakeRepo{link: &sqlcgen.TelegramLink{TelegramUserID: 100, ChatID: 100, UserID: uuid.New()}}
	h, sent := setupHandler(t, repo, "Сегодня два события.")
	_ = h.Handle(context.Background(), Update{UpdateID: 1, Message: &Message{Text: "какие планы?", From: &User{ID: 100}, Chat: Chat{ID: 100}}})
	if len(*sent) == 0 || (*sent)[len(*sent)-1] != "Сегодня два события." {
		t.Fatalf("agent answer not sent: %v", *sent)
	}
}

func TestTextWithoutLink(t *testing.T) {
	repo := &fakeRepo{}
	h, sent := setupHandler(t, repo, "x")
	_ = h.Handle(context.Background(), Update{UpdateID: 1, Message: &Message{Text: "привет", From: &User{ID: 100}, Chat: Chat{ID: 100}}})
	if len(*sent) != 1 || !strings.Contains((*sent)[0], "/start") {
		t.Fatalf("expected link prompt: %v", *sent)
	}
}

func TestHelp(t *testing.T) {
	repo := &fakeRepo{}
	h, sent := setupHandler(t, repo, "")
	_ = h.Handle(context.Background(), Update{UpdateID: 1, Message: &Message{Text: "/help", From: &User{ID: 100}, Chat: Chat{ID: 100}}})
	if len(*sent) != 1 || !strings.Contains((*sent)[0], "личный ассистент") {
		t.Fatalf("help reply: %v", *sent)
	}
}

func TestGroupChatIgnored(t *testing.T) {
	repo := &fakeRepo{link: &sqlcgen.TelegramLink{TelegramUserID: 100, ChatID: 100, UserID: uuid.New()}}
	h, sent := setupHandler(t, repo, "секретные данные")
	_ = h.Handle(context.Background(), Update{UpdateID: 1, Message: &Message{Text: "какие планы?", From: &User{ID: 100}, Chat: Chat{ID: -100, Type: "group"}}})
	if len(*sent) != 0 {
		t.Fatalf("personal data must not be posted to groups: %v", *sent)
	}
}
