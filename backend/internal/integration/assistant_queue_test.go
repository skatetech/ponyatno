//go:build integration

package integration

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"boilerplate/internal/modules/assistant"
	"boilerplate/internal/modules/audit"
	"boilerplate/internal/modules/jobs"
	"boilerplate/internal/platform/lock"
	"boilerplate/internal/platform/pubsub"
	"boilerplate/internal/platform/queue"
)

type reminderSender struct{ calls atomic.Int32 }

func (s *reminderSender) SendMessage(context.Context, int64, string) error {
	s.calls.Add(1)
	return nil
}

// Exercise the real scheduler payload, tracked alarm job and database status in
// both queue modes; calling tickJob directly would miss the missing-envelope bug.
func TestAssistantPeriodicTickDeliversDueAlarm(t *testing.T) {
	for _, mode := range []string{"memory", "redis"} {
		t.Run(mode, func(t *testing.T) {
			reg := queue.NewRegistry()
			var q queue.Queue
			if mode == "redis" {
				rc := newRedis(t)
				q = queue.NewAsynq(rc)
				startWorker(t, rc, reg)
			} else {
				m := queue.NewMemory(reg, 1)
				q = m
				runCtx, cancel := context.WithCancel(ctx)
				done := make(chan struct{})
				go func() { _ = m.Run(runCtx); close(done) }()
				t.Cleanup(func() { cancel(); <-done })
			}
			repo := assistant.NewRepository(pool)
			user := newUser(t)
			alarm, err := repo.CreateAlarm(ctx, user.ID, time.Now().UnixNano(), "alarm", time.Now().Add(-time.Minute), "проверка", "", "")
			if err != nil {
				t.Fatal(err)
			}
			tracked := jobs.NewService(jobs.NewRepository(pool), q, reg, pubsub.NewHub(nil), nil)
			svc := assistant.NewService(repo, audit.NewMemory())
			svc.SetJobs(tracked)
			sender := &reminderSender{}
			svc.SetSender(sender)
			svc.RegisterJobs(tracked, reg)
			sched := queue.NewScheduler(q, lock.NewMemory())
			sched.Add(queue.Periodic{Name: assistant.TaskTick, Interval: 50 * time.Millisecond, Task: queue.Task{Type: assistant.TaskTick}, Opts: []queue.Option{queue.InQueue(queue.Low)}})
			schedCtx, stop := context.WithCancel(ctx)
			stopped := make(chan struct{})
			go func() { sched.Run(schedCtx); close(stopped) }()
			t.Cleanup(func() { stop(); <-stopped })
			eventually(t, "alarm delivered from periodic tick", func() bool {
				got, err := repo.GetAlarm(ctx, alarm.ID)
				return err == nil && got.Status == "sent" && sender.calls.Load() == 1
			})
			stop()
			<-stopped
			// Redelivery must not generate another notification after the alarm is sent.
			if err := reg.Dispatch(ctx, assistant.TaskTick, nil); err != nil {
				t.Fatal(err)
			}
			if sender.calls.Load() != 1 {
				t.Fatalf("duplicate notification: %d", sender.calls.Load())
			}
			if m, ok := q.(*queue.Memory); ok && len(m.Dead()) != 0 {
				t.Fatal("periodic task went to dead-letter")
			}
		})
	}
}
