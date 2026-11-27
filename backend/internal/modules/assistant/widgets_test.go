package assistant

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/apperr"
)

func TestWidgetHTMLSize(t *testing.T) {
	var b bytes.Buffer
	w, _ := zlib.NewWriterLevel(&b, 9)
	_, _ = w.Write([]byte(widgetHTML))
	_ = w.Close()
	if len(widgetHTML) > 32768 || b.Len() > 4096 {
		t.Fatalf("widget is too large: raw %d, compressed %d", len(widgetHTML), b.Len())
	}
}

func TestWidgetPaginatesAndBoundsUTF8(t *testing.T) {
	var rows []widgetRow
	for i := 0; i < 7; i++ {
		rows = append(rows, widgetRow{Text: strings.Repeat("🍏<&\"молоко", 200), Buttons: []widgetButton{{"Удалить", "del:" + uuid.NewString()}}})
	}
	card := widgetPage(widgetCard{Title: "Покупки"}, rows, 1, "")
	data, err := card.data()
	if err != nil || len(data) > 1024 || !json.Valid([]byte(data)) {
		t.Fatalf("invalid state: bytes=%d, err=%v", len(data), err)
	}
	if len(card.Rows) != 3 || card.Buttons[0][1] != "page::0" || card.Buttons[1][1] != "page::2" {
		t.Fatalf("bad page: %+v", card.Buttons)
	}
}

type widgetSender struct {
	Sender
	edits []string
}

func (s *widgetSender) EditMessageWidgetData(_ context.Context, _, _ int64, data string) error {
	s.edits = append(s.edits, data)
	return nil
}

type widgetRepo struct {
	Repository
	link    sqlcgen.TelegramLink
	item    ListItem
	kind    string
	updates int
}

func (r *widgetRepo) GetLink(context.Context, int64) (sqlcgen.TelegramLink, error) {
	return r.link, nil
}
func (r *widgetRepo) WidgetKind(context.Context, int64, int64, uuid.UUID) (string, error) {
	if r.kind == "" {
		return "", apperr.NotFound("widget")
	}
	return r.kind, nil
}
func (r *widgetRepo) GetItem(context.Context, uuid.UUID) (ListItem, error) {
	return r.item, nil
}
func (r *widgetRepo) UpdateItem(_ context.Context, it ListItem) (ListItem, error) {
	r.item = it
	r.updates++
	return it, nil
}
func (r *widgetRepo) ListItems(context.Context, uuid.UUID, string, bool) ([]ListItem, error) {
	return []ListItem{r.item}, nil
}

type widgetPermissions map[string]struct{}

func (p widgetPermissions) Effective(context.Context, uuid.UUID) (map[string]struct{}, error) {
	return p, nil
}

func TestWidgetActionChecksPermissionsAndMessage(t *testing.T) {
	for _, tc := range []struct {
		name, kind, itemKind, code string
		chatID                     int64
		write, own                 bool
	}{
		{"valid", ListShopping, ListShopping, "", 100, true, true},
		{"readonly", ListShopping, ListShopping, "forbidden", 100, false, true},
		{"wrong chat", ListShopping, ListShopping, "bad_request", 200, true, true},
		{"unregistered", "", ListShopping, "bad_request", 100, true, true},
		{"wrong list", ListTodo, ListShopping, "not_found", 100, true, true},
		{"wrong owner", ListShopping, ListShopping, "not_found", 100, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uid := uuid.New()
			repo := &widgetRepo{
				link: sqlcgen.TelegramLink{TelegramUserID: 100, ChatID: 100, UserID: uid},
				item: ListItem{ID: uuid.New(), OwnerID: uid, List: tc.itemKind, Title: "молоко"},
				kind: tc.kind,
			}
			if !tc.own {
				repo.item.OwnerID = uuid.New()
			}
			sender := &widgetSender{}
			svc := NewService(repo, audit.NewMemory())
			perms := widgetPermissions{PermRead: {}}
			if tc.write {
				perms[PermWrite] = struct{}{}
			}
			svc.SetAgent(nil, perms)
			svc.SetSender(sender)
			query := WidgetQuery{FromID: 100, ChatID: tc.chatID, MessageID: 7, Data: "done:" + repo.item.ID.String()}
			err := svc.ApplyWidgetQuery(context.Background(), query)
			if tc.code != "" {
				if !apperr.Is(err, tc.code) || repo.item.Done || len(sender.edits) != 0 {
					t.Fatalf("unexpected action result: %v, done=%t, edits=%d", err, repo.item.Done, len(sender.edits))
				}
				return
			}
			if err != nil || !repo.item.Done || len(sender.edits) != 1 {
				t.Fatalf("valid action failed: %v", err)
			}
			if err := svc.ApplyWidgetQuery(context.Background(), query); err != nil || repo.updates != 1 {
				t.Fatalf("duplicate applied: %v, updates=%d", err, repo.updates)
			}
		})
	}
}

func TestTelegramGoogleCallbackRejectsOtherBrowser(t *testing.T) {
	svc := NewService(&widgetRepo{}, audit.NewMemory())
	svc.SetWeb("https://example.test", "mybot", "UTC")
	svc.tokenKey = "synthetic-test-key"
	handler := NewHandler(svc)
	state := "tg-" + uuid.NewString()
	for _, cookieValue := range []string{"", svc.telegramGoogleBrowserKey("tg-" + uuid.NewString())} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/assistant/google/callback?code=test&state="+state, nil)
		if cookieValue != "" {
			req.AddCookie(&http.Cookie{Name: telegramGoogleCookie(state), Value: cookieValue})
		}
		w := httptest.NewRecorder()
		if err := handler.googleCallback(w, req); err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusFound || w.Header().Get("Location") != "https://example.test/assistant?error=google" {
			t.Fatalf("callback accepted another browser: status=%d, location=%q", w.Code, w.Header().Get("Location"))
		}
	}
}
