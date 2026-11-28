package telegram

import (
	"context"
	"encoding/json"
	"errors"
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

// The incident path: /settings goes through the receipt claim before the handler runs,
// so a missing telegram_update_receipts table silently breaks the whole command.
func TestSettingsIsProcessedThroughReceipts(t *testing.T) {
	h, sent := setupHandler(t, &fakeRepo{}, "")
	receipts := testUpdateReceipts{}
	d := &updateDelivery{handler: h, locker: lock.NewMemory(), receipts: receipts}
	payload, err := json.Marshal(Update{UpdateID: 42, Message: &Message{
		Text: "/settings", Chat: Chat{ID: 100, Type: "private"}, From: &User{ID: 100},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.run(context.Background(), payload); err != nil {
		t.Fatal(err)
	}
	if !receipts[42] {
		t.Fatal("update was not claimed")
	}
	if len(*sent) != 1 || !strings.Contains((*sent)[0], "Отправьте текст") {
		t.Fatalf("settings reply: %v", *sent)
	}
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
