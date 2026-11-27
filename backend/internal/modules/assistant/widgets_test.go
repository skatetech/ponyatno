package assistant

import (
	"bytes"
	"compress/zlib"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/apperr"
)

func zlibSize(s string) int {
	var b bytes.Buffer
	w, _ := zlib.NewWriterLevel(&b, 9)
	_, _ = w.Write([]byte(s))
	_ = w.Close()
	return b.Len()
}

func TestWidgetHTMLSize(t *testing.T) {
	for name, html := range map[string]string{
		"list": listWidgetHTML, "events": eventsWidgetHTML, "alarms": alarmsWidgetHTML, "mail": mailWidgetHTML,
	} {
		if len(html) > 32768 {
			t.Errorf("%s raw %d > 32768", name, len(html))
		}
		if z := zlibSize(html); z > 4096 {
			t.Errorf("%s zlib %d > 4096", name, z)
		}
	}
}

func TestListDataTruncation(t *testing.T) {
	var items []ListItem
	for i := 0; i < 20; i++ {
		items = append(items, ListItem{ID: uuid.New(), Title: "позиция", Done: false})
	}
	data := listData("Покупки", items)
	if len(data) > 1024 {
		t.Fatalf("chat_data %d > 1024 bytes", len(data))
	}
	if !bytes.Contains([]byte(data), []byte(`"more":12`)) {
		t.Fatalf("expected more:12, got %s", data)
	}
}

type widgetSender struct {
	edits   []string
	answers int
}

func (s *widgetSender) SendMessage(context.Context, int64, string) error { return nil }
func (s *widgetSender) SendWidget(context.Context, int64, string, string, string, bool) (int64, error) {
	return 1, nil
}
func (s *widgetSender) EditMessageWidgetData(_ context.Context, _, _ int64, data string) error {
	s.edits = append(s.edits, data)
	return nil
}
func (s *widgetSender) AnswerWidgetQuery(context.Context, string, string) error {
	s.answers++
	return nil
}

type widgetRepo struct {
	Repository
	link *sqlcgen.TelegramLink
	item *ListItem
}

func (r *widgetRepo) GetLink(context.Context, int64) (sqlcgen.TelegramLink, error) {
	if r.link != nil {
		return *r.link, nil
	}
	return sqlcgen.TelegramLink{}, apperr.NotFound("telegram link")
}
func (r *widgetRepo) GetLinkByUser(context.Context, uuid.UUID) (sqlcgen.TelegramLink, error) {
	if r.link != nil {
		return *r.link, nil
	}
	return sqlcgen.TelegramLink{}, apperr.NotFound("telegram link")
}
func (r *widgetRepo) GetItem(context.Context, uuid.UUID) (ListItem, error) {
	if r.item != nil {
		return *r.item, nil
	}
	return ListItem{}, apperr.NotFound("list item")
}
func (r *widgetRepo) UpdateItem(_ context.Context, it ListItem) (ListItem, error) {
	r.item.Done = it.Done
	return *r.item, nil
}
func (r *widgetRepo) ListItems(context.Context, uuid.UUID, string, bool) ([]ListItem, error) {
	if r.item != nil {
		return []ListItem{*r.item}, nil
	}
	return nil, nil
}

func TestHandleWidgetQueryDone(t *testing.T) {
	uid := uuid.New()
	itemID := uuid.New()
	repo := &widgetRepo{
		link: &sqlcgen.TelegramLink{TelegramUserID: 100, ChatID: 100, UserID: uid, Timezone: "UTC"},
		item: &ListItem{ID: itemID, OwnerID: uid, List: "shopping", Title: "молоко", Done: false, CreatedAt: time.Now()},
	}
	sender := &widgetSender{}
	svc := NewService(repo, audit.NewMemory())
	svc.SetSender(sender)
	svc.HandleWidgetQuery(context.Background(), WidgetQuery{ID: "q1", FromID: 100, ChatID: 100, MessageID: 7, Data: "done:" + itemID.String()})
	if !repo.item.Done {
		t.Fatal("item must be marked done")
	}
	if len(sender.edits) != 1 || sender.answers != 1 {
		t.Fatalf("expected 1 edit + 1 answer, got edits=%d answers=%d", len(sender.edits), sender.answers)
	}
}

func TestHandleWidgetQueryForeignItem(t *testing.T) {
	uid := uuid.New()
	repo := &widgetRepo{
		link: &sqlcgen.TelegramLink{TelegramUserID: 100, ChatID: 100, UserID: uid, Timezone: "UTC"},
		item: &ListItem{ID: uuid.New(), OwnerID: uuid.New(), List: "shopping", Title: "чужое"}, // different owner
	}
	sender := &widgetSender{}
	svc := NewService(repo, audit.NewMemory())
	svc.SetSender(sender)
	svc.HandleWidgetQuery(context.Background(), WidgetQuery{ID: "q1", FromID: 100, ChatID: 100, MessageID: 7, Data: "del:" + repo.item.ID.String()})
	if len(sender.edits) != 0 {
		t.Fatal("foreign item must not be modified")
	}
	if sender.answers != 1 {
		t.Fatal("query must still be answered")
	}
}

func TestHandleWidgetQueryNoLink(t *testing.T) {
	sender := &widgetSender{}
	svc := NewService(&widgetRepo{}, audit.NewMemory())
	svc.SetSender(sender)
	svc.HandleWidgetQuery(context.Background(), WidgetQuery{ID: "q1", FromID: 999, Data: "done:x"})
	if sender.answers != 1 || len(sender.edits) != 0 {
		t.Fatalf("no link: answers=%d edits=%d", sender.answers, len(sender.edits))
	}
}
