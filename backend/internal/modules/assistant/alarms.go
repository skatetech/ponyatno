package assistant

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/modules/jobs"
	"boilerplate/internal/platform/config"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/platform/queue"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
)

// JobEnqueuer is the slice of the jobs service used for delayed delivery.
type JobEnqueuer interface {
	Enqueue(ctx context.Context, owner *uuid.UUID, taskType string, payload any, opts ...queue.Option) (jobs.Job, error)
}

type SetAlarmRequest struct {
	Time  string `json:"time"`
	Date  string `json:"date"`
	Label string `json:"label"`
}

type alarmPayload struct {
	AlarmID uuid.UUID `json:"alarm_id"`
}

// resolveFireAt turns "HH:MM" (optionally with a date) into an absolute time in
// the user's timezone. A time already past today rolls to tomorrow when no
// explicit date was given. RFC3339 is accepted verbatim.
func resolveFireAt(now time.Time, loc *time.Location, timeStr, dateStr string) (time.Time, error) {
	timeStr = strings.TrimSpace(timeStr)
	if t, err := time.Parse(time.RFC3339, timeStr); err == nil {
		return t, nil
	}
	var year int
	var month time.Month
	var day int
	if dateStr != "" {
		d, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(dateStr), loc)
		if err != nil {
			return time.Time{}, apperr.BadRequest("date must be YYYY-MM-DD")
		}
		year, month, day = d.Date()
	} else {
		year, month, day = now.In(loc).Date()
	}
	var hh, mm int
	if _, err := fmt.Sscanf(timeStr, "%d:%d", &hh, &mm); err != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return time.Time{}, apperr.BadRequest("time must be HH:MM")
	}
	fire := time.Date(year, month, day, hh, mm, 0, 0, loc)
	if dateStr == "" && !fire.After(now) {
		// Next calendar day (DST-safe, unlike Add(24h)).
		fire = time.Date(year, month, day+1, hh, mm, 0, 0, loc)
	}
	return fire, nil
}

// The demo temporarily uses Yakutsk for everyone, including previously linked accounts.
func (s *Service) location(_ context.Context, _ uuid.UUID) *time.Location {
	return time.FixedZone(config.AssistantTimezone, 9*60*60)
}

// SetAlarm schedules a delayed Telegram message. Time arithmetic happens on the
// server so the LLM only extracts the clock value.
func (s *Service) SetAlarm(ctx context.Context, p *reqctx.Principal, req SetAlarmRequest) (sqlcgen.Alarm, error) {
	link, err := s.repo.GetLinkByUser(ctx, p.UserID)
	if err != nil {
		return sqlcgen.Alarm{}, apperr.BadRequest("сначала привяжите Telegram через /start")
	}
	if s.jobs == nil {
		return sqlcgen.Alarm{}, apperr.Unavailable("queue_unavailable", "очередь задач не настроена")
	}
	now := time.Now()
	fire, err := resolveFireAt(now, s.location(ctx, p.UserID), req.Time, req.Date)
	if err != nil {
		return sqlcgen.Alarm{}, err
	}
	message := strings.TrimSpace(req.Label)
	if message == "" {
		message = "Будильник"
	}
	alarm, err := s.repo.CreateAlarm(ctx, p.UserID, link.ChatID, "alarm", fire, message, "", "")
	if err != nil {
		return sqlcgen.Alarm{}, err
	}
	delay := fire.Sub(now)
	if delay < 0 {
		delay = 0
	}
	job, err := s.jobs.Enqueue(ctx, &p.UserID, TaskAlarmFire, alarmPayload{AlarmID: alarm.ID},
		queue.Delay(delay), queue.Key("alarm:"+alarm.ID.String()), queue.MaxRetry(3))
	if err != nil {
		return sqlcgen.Alarm{}, err
	}
	_ = s.repo.SetAlarmJob(ctx, alarm.ID, job.ID)
	s.audit.Record(ctx, audit.Event{Action: "assistant.alarm.set", ResourceType: "alarm", ResourceID: alarm.ID.String(),
		Metadata: map[string]any{"fire_at": fire.UTC().Format(time.RFC3339)}})
	return alarm, nil
}

func (s *Service) CancelAlarm(ctx context.Context, p *reqctx.Principal, id uuid.UUID) error {
	n, err := s.repo.CancelAlarm(ctx, id, p.UserID)
	if err != nil {
		return err
	}
	if n == 0 {
		return apperr.NotFound("alarm")
	}
	s.audit.Record(ctx, audit.Event{Action: "assistant.alarm.cancel", ResourceType: "alarm", ResourceID: id.String()})
	return nil
}

// RegisterJobs wires alarm delivery and the catch-up tick into the queue.
func (s *Service) RegisterJobs(j *jobs.Service, reg *queue.Registry) {
	j.Register(TaskAlarmFire, s.alarmFireJob, queue.MaxRetry(3), queue.Timeout(time.Minute))
	// Scheduler tasks have no jobs envelope; register them directly like other cleanup tasks.
	reg.Register(TaskTick, func(ctx context.Context, _ []byte) error {
		_, err := s.tickJob(ctx, nil)
		return err
	})
}

func (s *Service) alarmFireJob(ctx context.Context, run *jobs.Run) (any, error) {
	var in alarmPayload
	if err := run.Decode(&in); err != nil {
		return nil, err
	}
	alarm, err := s.repo.GetAlarm(ctx, in.AlarmID)
	if err != nil {
		return nil, err
	}
	// Idempotency: a redelivered or cancelled alarm is a no-op.
	if alarm.Status != "scheduled" {
		return map[string]any{"skipped": true, "status": alarm.Status}, nil
	}
	if s.sender == nil {
		return nil, apperr.Unavailable("telegram_not_configured", "TELEGRAM_BOT_TOKEN is not set")
	}
	// Atomic claim before sending guards against double delivery on redelivery.
	n, err := s.repo.MarkAlarmSent(ctx, alarm.ID)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return map[string]any{"skipped": true}, nil
	}
	if err := s.sender.SendMessage(ctx, alarm.ChatID, "⏰ "+alarm.Message); err != nil {
		if queue.InfoFrom(ctx).Last() {
			// Retries exhausted: mark failed so the catch-up tick stops re-enqueuing.
			_ = s.repo.MarkAlarmFailed(ctx, alarm.ID)
		} else {
			_ = s.repo.RevertAlarm(ctx, alarm.ID) // allow the next attempt to deliver
		}
		return nil, err
	}
	return map[string]any{"sent": true}, nil
}

// tickJob inserts upcoming calendar reminders, then re-enqueues due alarms
// (recovering delayed tasks lost on restart). Running reminders first means a
// freshly inserted due reminder is delivered in the same tick.
func (s *Service) tickJob(ctx context.Context, run *jobs.Run) (any, error) {
	cleanupErr := s.repo.CleanupTelegram(ctx)
	s.calendarReminders(ctx)
	due, err := s.repo.ListDueAlarms(ctx, 100)
	if err != nil {
		return nil, err
	}
	enqueued := 0
	for _, a := range due {
		if s.jobs == nil {
			break
		}
		if _, err := s.jobs.Enqueue(ctx, &a.OwnerID, TaskAlarmFire, alarmPayload{AlarmID: a.ID},
			queue.Key("alarm:"+a.ID.String()), queue.MaxRetry(3)); err == nil {
			enqueued++
		}
	}
	return map[string]any{"due": len(due), "enqueued": enqueued}, cleanupErr
}

// calendarReminders schedules a reminder 30 minutes before each upcoming event
// in the connected calendars. The partial unique index makes it idempotent.
func (s *Service) calendarReminders(ctx context.Context) {
	if s.google == nil || !s.google.Enabled() || s.jobs == nil {
		return
	}
	accounts, err := s.repo.ListAccounts(ctx)
	if err != nil {
		return
	}
	now := time.Now()
	for _, acc := range accounts {
		if acc.WorkCalendarID == "" || acc.FamilyCalendarID == "" {
			continue
		}
		link, err := s.repo.GetLinkByUser(ctx, acc.UserID)
		if err != nil {
			continue
		}
		refresh, err := decryptToken(s.tokenKey, acc.RefreshTokenEnc)
		if err != nil {
			continue
		}
		access, err := s.google.accessToken(ctx, refresh)
		if err != nil {
			continue
		}
		for _, selected := range connectedCalendars(acc) {
			cal := struct{ id, label string }{normalizeCalendarID(selected.ID), selected.Name}
			if cal.id == "" {
				continue
			}
			events, err := s.google.ListEvents(ctx, access, cal.id, now.Add(25*time.Minute), now.Add(35*time.Minute), time.UTC)
			if err != nil {
				continue
			}
			for _, e := range events {
				fire := e.Start.Add(-30 * time.Minute)
				if fire.Before(now) {
					fire = now
				}
				msg := fmt.Sprintf("Через 30 минут: %s [%s]", e.Summary, cal.label)
				_, _ = s.repo.CreateEventReminder(ctx, acc.UserID, link.ChatID, fire, msg, cal.id, e.ID)
			}
		}
	}
}
