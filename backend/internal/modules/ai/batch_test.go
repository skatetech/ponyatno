package ai

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/modules/jobs"
	"boilerplate/internal/platform/pubsub"
	"boilerplate/internal/platform/queue"
	"boilerplate/internal/platform/redisx"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
)

// memJobs is the smallest jobs.Repository that lets a job run end to end.
type memJobs struct{ job jobs.Job }

func (m *memJobs) Create(_ context.Context, id uuid.UUID, typ string, owner *uuid.UUID, payload []byte) (jobs.Job, error) {
	m.job = jobs.Job{ID: id, Type: typ, OwnerID: owner, Status: jobs.StatusQueued, Payload: payload}
	return m.job, nil
}
func (m *memJobs) Get(context.Context, uuid.UUID) (jobs.Job, error) { return m.job, nil }
func (m *memJobs) List(context.Context, jobs.Filter, pagination.Params) ([]jobs.Job, int64, error) {
	return nil, 0, nil
}
func (m *memJobs) MarkRunning(context.Context, uuid.UUID) (jobs.Job, error) {
	if m.job.Terminal() {
		return jobs.Job{}, apperr.NotFound("job")
	}
	m.job.Status = jobs.StatusRunning
	m.job.Attempts++
	return m.job, nil
}
func (m *memJobs) UpdateProgress(_ context.Context, _ uuid.UUID, p int, msg string) (jobs.Job, error) {
	m.job.Progress, m.job.Message = p, msg
	return m.job, nil
}
func (m *memJobs) MarkSucceeded(_ context.Context, _ uuid.UUID, result []byte) (jobs.Job, error) {
	m.job.Status, m.job.Result = jobs.StatusSucceeded, result
	return m.job, nil
}
func (m *memJobs) MarkFailed(_ context.Context, _ uuid.UUID, status, msg string) (jobs.Job, error) {
	m.job.Status, m.job.Error = status, msg
	return m.job, nil
}
func (m *memJobs) DeleteOlderThan(context.Context, time.Time) (int64, error) { return 0, nil }

// runBatch pushes a batch through a real in-memory queue and returns the results JSON.
func runBatch(t *testing.T, e env, prompts []string) (string, error) {
	t.Helper()
	rc, _ := redisx.New("")
	reg := queue.NewRegistry()
	mem := queue.NewMemory(reg, 1)
	repo := &memJobs{}
	js := jobs.NewService(repo, mem, reg, pubsub.NewHub(rc), nil)
	e.svc.RegisterJobs(js)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = mem.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	job, err := e.svc.StartBatch(ctx, js, e.user, BatchRequest{Prompts: prompts})
	if err != nil {
		return "", err
	}
	deadline := time.Now().Add(3 * time.Second)
	for !mem.Idle() || !repo.job.Terminal() {
		if time.Now().After(deadline) {
			t.Fatalf("batch job %s did not finish: %+v", job.ID, repo.job)
		}
		time.Sleep(2 * time.Millisecond)
	}
	if repo.job.Status != jobs.StatusSucceeded || repo.job.Progress != 100 {
		t.Fatalf("job: %+v", repo.job)
	}
	var out struct {
		Results json.RawMessage `json:"results"`
	}
	if err := json.Unmarshal(repo.job.Result, &out); err != nil {
		return "", err
	}
	return string(out.Results), nil
}
