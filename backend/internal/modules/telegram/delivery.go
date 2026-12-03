package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"strings"
	"time"

	"boilerplate/internal/platform/lock"
	"boilerplate/internal/platform/queue"
)

const taskUpdate = "telegram.update"

type updateReceipts interface {
	ClaimUpdate(ctx context.Context, updateID int64) (bool, error)
}

type updateDelivery struct {
	queue    queue.Queue
	handler  *MessageHandler
	locker   lock.Locker
	receipts updateReceipts
}

// RegisterUpdates keeps slow voice, AI and Google work out of the polling loop.
func RegisterUpdates(q queue.Queue, registry *queue.Registry, handler *MessageHandler, locker lock.Locker, receipts updateReceipts) *updateDelivery {
	delivery := &updateDelivery{queue: q, handler: handler, locker: locker, receipts: receipts}
	registry.Register(taskUpdate, delivery.run)
	return delivery
}

func (d *updateDelivery) Accept(ctx context.Context, update Update) error {
	if update.chatMessage() == nil || update.chatMessage().Chat.Type != "private" {
		return nil
	}
	payload, err := json.Marshal(update)
	if err != nil {
		return err
	}
	// The retained task ID deduplicates delivery if persisting the polling offset fails.
	_, err = d.queue.Enqueue(ctx, queue.Task{Type: taskUpdate, Payload: payload},
		queue.Key(fmt.Sprintf("telegram-update-%d", update.UpdateID)), queue.InQueue(queue.Default),
		queue.MaxRetry(8), queue.Timeout(4*time.Minute))
	if errors.Is(err, queue.ErrDuplicate) {
		err = nil
	}
	return err
}

func (d *updateDelivery) run(ctx context.Context, payload []byte) error {
	var update Update
	if err := json.Unmarshal(payload, &update); err != nil {
		return fmt.Errorf("%w: invalid Telegram update", queue.ErrSkipRetry)
	}
	if update.chatMessage() == nil {
		return nil
	}
	// Serialize each private conversation.
	key := fmt.Sprintf("telegram:message:%d", update.chatMessage().Chat.ID)
	switch command(strings.TrimSpace(update.chatMessage().Text)) {
	case "/buy", "/task":
		// PostgreSQL records the receipt and the item in the same transaction.
		return lock.With(ctx, d.locker, key, 30*time.Second, func(ctx context.Context) error {
			return d.handler.Handle(ctx, update)
		})
	}
	return d.runOnce(ctx, key, update.UpdateID, func(ctx context.Context) {
		_ = d.handler.Handle(ctx, update)
	})
}

func (d *updateDelivery) runOnce(ctx context.Context, key string, updateID int64, process func(context.Context)) error {
	return lock.With(ctx, d.locker, key, 30*time.Second, func(ctx context.Context) error {
		claimed, err := d.receipts.ClaimUpdate(ctx, updateID)
		if err != nil || !claimed {
			return err
		}
		process(ctx)
		// The action may already have changed external state. A recovered
		// task must not repeat an update once its handler has started.
		return nil
	})
}
