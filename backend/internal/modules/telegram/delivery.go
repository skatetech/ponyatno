package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"boilerplate/internal/modules/assistant"
	"boilerplate/internal/platform/lock"
	"boilerplate/internal/platform/queue"
	"boilerplate/internal/shared/apperr"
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
	lane := queue.Default
	if update.WidgetQuery == nil && (update.Message == nil || update.Message.Chat.Type != "private") {
		return nil
	}
	if widget := update.WidgetQuery; widget != nil {
		if widget.Chat.Type != "private" || widget.Chat.ID != widget.From.ID {
			d.answer(ctx, widget.ID, "Откройте личный чат с ботом")
			return nil
		}
		if widget.Data != "open:mail" && widget.Data != "open:events" && len(widget.Data) <= 64 {
			lane = queue.Critical
		}
	}
	payload, err := json.Marshal(update)
	if err != nil {
		return err
	}
	// The retained task ID deduplicates delivery if persisting the polling offset fails.
	_, err = d.queue.Enqueue(ctx, queue.Task{Type: taskUpdate, Payload: payload},
		queue.Key(fmt.Sprintf("telegram-update-%d", update.UpdateID)), queue.InQueue(lane),
		queue.MaxRetry(8), queue.Timeout(4*time.Minute))
	if errors.Is(err, queue.ErrDuplicate) {
		err = nil
	}
	if widget := update.WidgetQuery; widget != nil {
		if err != nil {
			d.answer(ctx, widget.ID, "Обработка временно недоступна. Нажмите ещё раз.")
			return nil
		}
		d.answer(ctx, widget.ID, "Принято")
	}
	return err
}

func (d *updateDelivery) answer(ctx context.Context, id, message string) {
	answerCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := d.handler.client.AnswerWidgetQuery(answerCtx, id, message); err != nil {
		slog.Warn("telegram: widget answer failed", "code", apperr.From(err).Code)
	}
}

func (d *updateDelivery) run(ctx context.Context, payload []byte) error {
	var update Update
	if err := json.Unmarshal(payload, &update); err != nil {
		return fmt.Errorf("%w: invalid Telegram update", queue.ErrSkipRetry)
	}
	if widget := update.WidgetQuery; widget != nil {
		key := fmt.Sprintf("telegram:widget:%d:%d", widget.Chat.ID, widget.MessageID)
		return d.runOnce(ctx, key, update.UpdateID, func(ctx context.Context) {
			err := d.handler.svc.ApplyWidgetQuery(ctx, assistant.WidgetQuery{
				FromID: widget.From.ID, ChatID: widget.Chat.ID, MessageID: widget.MessageID, Data: widget.Data,
			})
			if err != nil {
				d.handler.send(ctx, widget.Chat.ID, "Карточка: "+apperr.From(err).Message)
			}
		})
	}
	if update.Message == nil {
		return nil
	}
	// Keep a user's conversation updates from racing each other. Widgets have
	// their own lane and never acquire this lock.
	key := fmt.Sprintf("telegram:message:%d", update.Message.Chat.ID)
	switch command(strings.TrimSpace(update.Message.Text)) {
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
