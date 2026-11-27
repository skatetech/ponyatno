package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"boilerplate/internal/platform/lock"
	"boilerplate/internal/platform/queue"
)

type updateQueue struct {
	queue.Queue
	next error
	task queue.Task
}

func (q *updateQueue) Enqueue(_ context.Context, task queue.Task, _ ...queue.Option) (string, error) {
	q.task = task
	return "accepted", q.next
}

func TestWidgetAnswerAfterQueueAcceptance(t *testing.T) {
	for _, tc := range []struct {
		label    string
		queueErr error
		answer   string
	}{
		{"accepted", nil, "Принято"},
		{"duplicate", queue.ErrDuplicate, "Принято"},
		{"unavailable", queue.ErrUnavailable, "Обработка временно недоступна"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			q := &updateQueue{next: tc.queueErr}
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				var body map[string]string
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil ||
					!strings.HasPrefix(body["data"], tc.answer) || body["widget_query_id"] != "q1" ||
					q.task.Type != taskUpdate {
					t.Errorf("unexpected widget answer: %v, task=%q, err=%v", body, q.task.Type, err)
				}
				okResult(w, true)
			})
			d := &updateDelivery{queue: q, handler: &MessageHandler{client: c}}
			err := d.Accept(context.Background(), Update{UpdateID: 1, WidgetQuery: &WidgetQuery{
				ID: "q1", From: User{ID: 100}, Chat: Chat{ID: 100, Type: "private"}, Data: "open:mail",
			}})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestMessageQueueFailureIsReturnedToPoller(t *testing.T) {
	q := &updateQueue{next: queue.ErrUnavailable}
	d := &updateDelivery{queue: q}
	err := d.Accept(context.Background(), Update{UpdateID: 1, Message: &Message{
		Text: "/buy молоко", Chat: Chat{ID: 100, Type: "private"},
	}})
	if !errors.Is(err, queue.ErrUnavailable) {
		t.Fatalf("poller must retry before advancing the offset: %v", err)
	}
}

type testUpdateReceipts map[int64]bool

func (r testUpdateReceipts) ClaimUpdate(_ context.Context, id int64) (bool, error) {
	if r[id] {
		return false, nil
	}
	r[id] = true
	return true, nil
}

func TestRunningSameUpdateTwiceDoesNotRepeatCommand(t *testing.T) {
	h, sent := setupHandler(t, &fakeRepo{}, "")
	d := &updateDelivery{handler: h, locker: lock.NewMemory(), receipts: testUpdateReceipts{}}
	payload, err := json.Marshal(Update{UpdateID: 1, Message: &Message{
		Text: "/help", Chat: Chat{ID: 100, Type: "private"}, From: &User{ID: 100},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := d.run(context.Background(), payload); err != nil {
			t.Fatal(err)
		}
	}
	if len(*sent) != 1 {
		t.Fatalf("sent %d replies for one Telegram update", len(*sent))
	}
}
