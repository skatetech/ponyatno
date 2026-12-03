package assistant

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/modules/jobs"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/platform/queue"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
)

func TestResolveFireAt(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, loc)
	cases := []struct {
		timeStr, dateStr string
		want             time.Time
		bad              bool
	}{
		{"11:30", "", time.Date(2026, 11, 27, 11, 30, 0, 0, loc), false},
		{"07:00", "", time.Date(2026, 11, 28, 7, 0, 0, 0, loc), false}, // past → tomorrow
		{"09:00", "2026-12-01", time.Date(2026, 12, 1, 9, 0, 0, 0, loc), false},
		{"25:00", "", time.Time{}, true},
		{"abc", "", time.Time{}, true},
	}
	for _, c := range cases {
		got, err := resolveFireAt(now, loc, c.timeStr, c.dateStr)
		if c.bad {
			if err == nil {
				t.Errorf("%q expected error", c.timeStr)
			}
			continue
		}
		if err != nil || !got.Equal(c.want) {
			t.Errorf("%q %q = %v err %v, want %v", c.timeStr, c.dateStr, got, err, c.want)
		}
	}
	if got, err := resolveFireAt(now, loc, "2026-12-01T09:00:00Z", ""); err != nil || got.Hour() != 9 {
		t.Errorf("RFC3339: %v %v", got, err)
	}
}

type alarmRepo struct {
	Repository
	link    *sqlcgen.TelegramLink
	alarm   sqlcgen.Alarm
	due     []sqlcgen.Alarm
	sentIDs []uuid.UUID
}

func (r *alarmRepo) GetLinkByUser(context.Context, uuid.UUID) (sqlcgen.TelegramLink, error) {
	if r.link != nil {
		return *r.link, nil
	}
	return sqlcgen.TelegramLink{}, apperr.NotFound("telegram link")
}
func (r *alarmRepo) CreateAlarm(_ context.Context, owner uuid.UUID, chatID int64, kind string, fireAt time.Time, message, cal, ev string) (sqlcgen.Alarm, error) {
	r.alarm = sqlcgen.Alarm{ID: uuid.New(), OwnerID: owner, ChatID: chatID, Kind: kind, FireAt: fireAt, Message: message, Status: "scheduled"}
	return r.alarm, nil
}
func (r *alarmRepo) GetAlarm(context.Context, uuid.UUID) (sqlcgen.Alarm, error) { return r.alarm, nil }
func (r *alarmRepo) SetAlarmJob(context.Context, uuid.UUID, uuid.UUID) error    { return nil }
func (r *alarmRepo) MarkAlarmSent(_ context.Context, id uuid.UUID) (int64, error) {
	if r.alarm.Status != "scheduled" {
		return 0, nil
	}
	r.sentIDs = append(r.sentIDs, id)
	r.alarm.Status = "sent"
	return 1, nil
}
func (r *alarmRepo) RevertAlarm(context.Context, uuid.UUID) error                  { return nil }
func (r *alarmRepo) MarkAlarmFailed(context.Context, uuid.UUID) error              { return nil }
func (r *alarmRepo) DeleteLinkByUser(context.Context, uuid.UUID) error             { return nil }
func (r *alarmRepo) ListDueAlarms(context.Context, int32) ([]sqlcgen.Alarm, error) { return r.due, nil }

type fakeJobs struct {
	calls   int
	lastPay any
}

func (j *fakeJobs) Enqueue(_ context.Context, _ *uuid.UUID, _ string, payload any, _ ...queue.Option) (jobs.Job, error) {
	j.calls++
	j.lastPay = payload
	return jobs.Job{ID: uuid.New()}, nil
}

type fakeSender struct{ sent []string }

func (s *fakeSender) SendMessage(_ context.Context, _ int64, text string) error {
	s.sent = append(s.sent, text)
	return nil
}
func TestSetAlarmRequiresLink(t *testing.T) {
	repo := &alarmRepo{}
	svc := NewService(repo, audit.NewMemory())
	svc.SetJobs(&fakeJobs{})
	p := reqctx.NewPrincipal(uuid.New(), "a@e.com", PermWrite)
	if _, err := svc.SetAlarm(ctx, p, SetAlarmRequest{Time: "07:00"}); err == nil {
		t.Fatal("expected error without a Telegram link")
	}
}

func TestSetAlarmEnqueuesDelayedJob(t *testing.T) {
	repo := &alarmRepo{link: &sqlcgen.TelegramLink{UserID: uuid.New(), ChatID: 42, Timezone: "UTC"}}
	jobsFake := &fakeJobs{}
	svc := NewService(repo, audit.NewMemory())
	svc.SetJobs(jobsFake)
	p := reqctx.NewPrincipal(repo.link.UserID, "a@e.com", PermWrite)
	alarm, err := svc.SetAlarm(ctx, p, SetAlarmRequest{Time: "23:59", Label: "сон"})
	if err != nil {
		t.Fatal(err)
	}
	if jobsFake.calls != 1 || alarm.ChatID != 42 || alarm.Message != "сон" {
		t.Fatalf("alarm/jobs: %+v calls=%d", alarm, jobsFake.calls)
	}
}

func TestAlarmFireIdempotency(t *testing.T) {
	repo := &alarmRepo{alarm: sqlcgen.Alarm{ID: uuid.New(), ChatID: 42, Message: "подъём", Status: "scheduled"}}
	sender := &fakeSender{}
	svc := NewService(repo, audit.NewMemory())
	svc.SetSender(sender)
	payload, _ := json.Marshal(alarmPayload{AlarmID: repo.alarm.ID})
	run := &jobs.Run{Job: jobs.Job{Payload: payload}}
	res, err := svc.alarmFireJob(ctx, run)
	if err != nil || res.(map[string]any)["sent"] != true || len(sender.sent) != 1 {
		t.Fatalf("first fire: %v %v sent=%v", res, err, sender.sent)
	}
	// redelivery after sent → no-op
	res, err = svc.alarmFireJob(ctx, run)
	if err != nil || res.(map[string]any)["skipped"] != true || len(sender.sent) != 1 {
		t.Fatalf("redelivery must skip: %v %v sent=%v", res, err, sender.sent)
	}
	// cancelled → no-op
	repo.alarm.Status = "cancelled"
	res, _ = svc.alarmFireJob(ctx, run)
	if res.(map[string]any)["skipped"] != true {
		t.Fatalf("cancelled must skip: %v", res)
	}
}

func TestTickReenqueuesDue(t *testing.T) {
	dueID := uuid.New()
	repo := &alarmRepo{due: []sqlcgen.Alarm{{ID: dueID, OwnerID: uuid.New(), Status: "scheduled"}}}
	jobsFake := &fakeJobs{}
	svc := NewService(repo, audit.NewMemory())
	svc.SetJobs(jobsFake)
	run := &jobs.Run{Job: jobs.Job{Payload: []byte(`{}`)}}
	res, err := svc.tickJob(ctx, run)
	if err != nil || res.(map[string]any)["enqueued"] != 1 || jobsFake.calls != 1 {
		t.Fatalf("tick: %v %v calls=%d", res, err, jobsFake.calls)
	}
}

func (r *alarmRepo) CleanupTelegram(context.Context) error { return nil }

func TestTickAcceptsSchedulerPayloadWithoutJobEnvelope(t *testing.T) {
	repo := &alarmRepo{due: []sqlcgen.Alarm{{ID: uuid.New(), OwnerID: uuid.New(), Status: "scheduled"}}}
	svc := NewService(repo, audit.NewMemory())
	j := &fakeJobs{}
	svc.SetJobs(j)
	reg := queue.NewRegistry()
	tracked := jobs.NewService(nil, nil, reg, nil, nil)
	svc.RegisterJobs(tracked, reg)
	if err := reg.Dispatch(ctx, TaskTick, nil); err != nil {
		t.Fatalf("scheduler payload: %v", err)
	}
	if j.calls != 1 {
		t.Fatalf("due alarm not re-enqueued: %d", j.calls)
	}
}

func TestYakutskOverridesSavedAndConfiguredTimezone(t *testing.T) {
	repo := &alarmRepo{link: &sqlcgen.TelegramLink{UserID: uuid.New(), ChatID: 42, Timezone: "Europe/Moscow"}}
	svc := NewService(repo, audit.NewMemory())
	svc.SetJobs(&fakeJobs{})
	svc.SetWeb("https://example.test", "bot", "UTC")
	p := reqctx.NewPrincipal(repo.link.UserID, "a@example.com", PermWrite)
	alarm, err := svc.SetAlarm(ctx, p, SetAlarmRequest{Time: "09:00", Date: "2030-12-10"})
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2030, 12, 10, 0, 0, 0, 0, time.UTC)
	if !alarm.FireAt.Equal(want) {
		t.Fatalf("09:00 Yakutsk must be midnight UTC: %v", alarm.FireAt)
	}
	loc := svc.location(ctx, p.UserID)
	now := time.Date(2030, 12, 9, 18, 0, 0, 0, time.UTC)
	start, end, err := dayBounds(now, loc, "today")
	if err != nil || !start.Equal(time.Date(2030, 12, 9, 15, 0, 0, 0, time.UTC)) || end.Sub(start) != 24*time.Hour {
		t.Fatalf("Yakutsk day: %v %v %v", start, end, err)
	}
	if svc.tz != "Asia/Yakutsk" {
		t.Fatalf("new links would use %s", svc.tz)
	}
}
