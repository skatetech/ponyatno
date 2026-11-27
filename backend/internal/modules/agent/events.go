package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/platform/pubsub"
)

// EventBus records execution events in Postgres (the history and the source
// of truth for replay) and fans them out through pub/sub so streams on any
// replica see them at once. Streaming text deltas are published only.
type EventBus struct {
	repo Repository
	ps   pubsub.PubSub
	// PollInterval is the fallback for streams when pub/sub does not cross
	// processes (no Redis): new events are read from Postgres.
	PollInterval time.Duration
}

func NewEventBus(repo Repository, ps pubsub.PubSub) *EventBus {
	return &EventBus{repo: repo, ps: ps, PollInterval: 2 * time.Second}
}

func eventChannel(id uuid.UUID) string  { return "agent:exec:" + id.String() }
func cancelChannel(id uuid.UUID) string { return "agent:cancel:" + id.String() }

// Emit persists and publishes an event. A failed insert is logged and the
// event is still delivered live; it is never allowed to break the run.
func (b *EventBus) Emit(ctx context.Context, executionID uuid.UUID, typ string, data any) Event {
	raw := json.RawMessage(mustJSON(data))
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	ev, err := b.repo.InsertEvent(bg, executionID, typ, raw)
	if err != nil {
		slog.Warn("agent: cannot store event", "execution_id", executionID.String(), "type", typ, "error", err.Error())
		ev = Event{ExecutionID: executionID, Type: typ, Data: raw, CreatedAt: time.Now().UTC()}
	}
	b.publish(bg, ev)
	return ev
}

// Ephemeral publishes without storing (streamed text).
func (b *EventBus) Ephemeral(ctx context.Context, executionID uuid.UUID, typ string, data any) {
	b.publish(context.WithoutCancel(ctx), Event{ExecutionID: executionID, Type: typ, Data: mustJSON(data), CreatedAt: time.Now().UTC()})
}

func (b *EventBus) publish(ctx context.Context, ev Event) {
	if b.ps == nil {
		return
	}
	b.ps.Publish(ctx, eventChannel(ev.ExecutionID), mustJSON(ev))
}

// isStop reports events after which a live stream ends.
func isStop(ev Event) bool { return ev.Type == EventDone || ev.Type == EventPaused }

// Tail sends persisted events after `after`, then follows the live stream
// until the execution finishes or parks for approval, or ctx ends.
// status reports the current execution status (used after the replay and
// as a safety net when a final event was lost).
func (b *EventBus) Tail(ctx context.Context, executionID uuid.UUID, after int64,
	status func(ctx context.Context) (string, error), send func(Event) error) error {
	// Subscribe before replaying so nothing slips between the two.
	var live <-chan []byte
	if b.ps != nil {
		ch, unsub := b.ps.Subscribe(eventChannel(executionID))
		defer unsub()
		live = ch
	}
	last := after
	var lastEv Event
	replay := func() error {
		for {
			evs, err := b.repo.ListEvents(ctx, executionID, last, 200)
			if err != nil {
				return err
			}
			for _, ev := range evs {
				if err := send(ev); err != nil {
					return err
				}
				last, lastEv = ev.ID, ev
			}
			if len(evs) < 200 {
				return nil
			}
		}
	}
	// finished reports whether the stream should end: the execution is
	// terminal or parked and its final event was sent. The state is saved
	// before the final event is written, so a short grace period covers
	// that gap; an execution finished by another path without an event
	// (e.g. data cleanup) still ends the stream after it.
	var settledAt time.Time
	finished := func() (bool, error) {
		st, err := status(ctx)
		if err != nil {
			return false, err
		}
		if !IsTerminal(st) && st != StatusWaitingForApproval {
			settledAt = time.Time{}
			return false, nil
		}
		if err := replay(); err != nil {
			return false, err
		}
		if isStop(lastEv) {
			return true, nil
		}
		if settledAt.IsZero() {
			settledAt = time.Now()
		}
		return time.Since(settledAt) > 2*time.Second, nil
	}
	if err := replay(); err != nil {
		return err
	}
	if done, err := finished(); err != nil || done {
		return err
	}
	tick := time.NewTicker(b.PollInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case msg := <-live:
			var ev Event
			if json.Unmarshal(msg, &ev) != nil {
				continue
			}
			if ev.ID == 0 {
				if err := send(ev); err != nil {
					return err
				}
				continue
			}
			if ev.ID <= last {
				continue
			}
			// Read from the store: fills any gap and keeps the order.
			if err := replay(); err != nil {
				return err
			}
			if isStop(lastEv) {
				return nil
			}
		case <-tick.C:
			if err := replay(); err != nil {
				return err
			}
			if isStop(lastEv) {
				return nil
			}
			if done, err := finished(); err != nil || done {
				return err
			}
		}
	}
}
