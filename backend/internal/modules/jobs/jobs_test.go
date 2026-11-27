package jobs

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"boilerplate/internal/platform/metrics"
	"boilerplate/internal/platform/pubsub"
	"boilerplate/internal/platform/queue"
	"boilerplate/internal/platform/redisx"
	"boilerplate/internal/platform/sse"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
	"boilerplate/internal/shared/reqctx"
	"boilerplate/internal/shared/testutil"
)

type fakeRepo struct {
	mu   sync.Mutex
	jobs map[uuid.UUID]Job
	tick int64
}

func newFakeRepo() *fakeRepo { return &fakeRepo{jobs: map[uuid.UUID]Job{}} }

func (r *fakeRepo) touch(j *Job) {
	r.tick++
	j.UpdatedAt = time.Unix(0, r.tick)
}

func (r *fakeRepo) Create(_ context.Context, id uuid.UUID, typ string, owner *uuid.UUID, payload []byte) (Job, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j := Job{ID: id, Type: typ, OwnerID: owner, Status: StatusQueued, Payload: payload, CreatedAt: time.Now()}
	r.touch(&j)
	r.jobs[id] = j
	return j, nil
}

func (r *fakeRepo) Get(_ context.Context, id uuid.UUID) (Job, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j, ok := r.jobs[id]
	if !ok {
		return Job{}, apperr.NotFound("job")
	}
	return j, nil
}

func (r *fakeRepo) List(_ context.Context, f Filter, _ pagination.Params) ([]Job, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Job
	for _, j := range r.jobs {
		if f.OwnerID != nil && (j.OwnerID == nil || *j.OwnerID != *f.OwnerID) {
			continue
		}
		if f.Status != "" && j.Status != f.Status {
			continue
		}
		out = append(out, j)
	}
	return out, int64(len(out)), nil
}

func (r *fakeRepo) mutate(id uuid.UUID, fn func(*Job) bool) (Job, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j, ok := r.jobs[id]
	if !ok || !fn(&j) {
		return Job{}, apperr.NotFound("job")
	}
	r.touch(&j)
	r.jobs[id] = j
	return j, nil
}

func (r *fakeRepo) MarkRunning(_ context.Context, id uuid.UUID) (Job, error) {
	return r.mutate(id, func(j *Job) bool {
		if j.Terminal() {
			return false
		}
		j.Status, j.Error = StatusRunning, ""
		j.Attempts++
		return true
	})
}

func (r *fakeRepo) UpdateProgress(_ context.Context, id uuid.UUID, pct int, msg string) (Job, error) {
	return r.mutate(id, func(j *Job) bool { j.Progress, j.Message = pct, msg; return true })
}

func (r *fakeRepo) MarkSucceeded(_ context.Context, id uuid.UUID, result []byte) (Job, error) {
	return r.mutate(id, func(j *Job) bool { j.Status, j.Progress, j.Result = StatusSucceeded, 100, result; return true })
}

func (r *fakeRepo) MarkFailed(_ context.Context, id uuid.UUID, status, msg string) (Job, error) {
	return r.mutate(id, func(j *Job) bool { j.Status, j.Error = status, msg; return true })
}

func (r *fakeRepo) DeleteOlderThan(context.Context, time.Time) (int64, error) { return 0, nil }

type env struct {
	svc  *Service
	repo *fakeRepo
	mem  *queue.Memory
	reg  *queue.Registry
}

func newEnv(t *testing.T) env {
	t.Helper()
	rc, _ := redisx.New("")
	reg := queue.NewRegistry()
	mem := queue.NewMemory(reg, 2, queue.WithBackoff(func(int) time.Duration { return time.Millisecond }))
	repo := newFakeRepo()
	svc := NewService(repo, mem, reg, pubsub.NewHub(rc), metrics.New())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = mem.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return env{svc, repo, mem, reg}
}

func (e env) wait(t *testing.T, id uuid.UUID) Job {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if j, _ := e.repo.Get(ctx, id); j.Terminal() && e.mem.Idle() {
			return j
		}
		time.Sleep(2 * time.Millisecond)
	}
	j, _ := e.repo.Get(ctx, id)
	t.Fatalf("job did not finish: %+v", j)
	return Job{}
}

var ctx = context.Background()

func TestJobSucceedsWithProgressAndResult(t *testing.T) {
	e := newEnv(t)
	owner := uuid.New()
	e.svc.Register("sum", func(_ context.Context, run *Run) (any, error) {
		var in struct{ A, B int }
		if err := run.Decode(&in); err != nil {
			return nil, err
		}
		run.Progress(50, "half")
		run.Progress(500, "clamped")
		return map[string]int{"sum": in.A + in.B}, nil
	})
	job, err := e.svc.Enqueue(ctx, &owner, "sum", map[string]int{"A": 2, "B": 3})
	if err != nil || job.Status != StatusQueued {
		t.Fatalf("%+v %v", job, err)
	}
	done := e.wait(t, job.ID)
	if done.Status != StatusSucceeded || done.Progress != 100 || string(done.Result) != `{"sum":5}` || done.Attempts != 1 {
		t.Fatalf("%+v", done)
	}
}

func TestJobRetriesThenFails(t *testing.T) {
	e := newEnv(t)
	var mu sync.Mutex
	var statuses []string
	e.svc.Register("flaky", func(_ context.Context, run *Run) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		if run.Job.Attempts > 1 {
			j, _ := e.repo.Get(ctx, run.Job.ID)
			statuses = append(statuses, j.Status)
		}
		return nil, errors.New("nope")
	}, queue.MaxRetry(2))
	job, _ := e.svc.Enqueue(ctx, nil, "flaky", nil)
	done := e.wait(t, job.ID)
	if done.Status != StatusFailed || done.Attempts != 3 || done.Error != "nope" {
		t.Fatalf("%+v", done)
	}
	if len(e.mem.Dead()) != 1 {
		t.Fatalf("exhausted task must be in dead-letter: %v", e.mem.Dead())
	}
}

func TestJobRetryStatusIsVisible(t *testing.T) {
	e := newEnv(t)
	seen := make(chan string, 1)
	e.svc.Register("once-bad", func(_ context.Context, run *Run) (any, error) {
		if run.Job.Attempts == 1 {
			return nil, errors.New("transient")
		}
		return "ok", nil
	}, queue.MaxRetry(3))
	// Watch the status between attempts through the repo.
	job, _ := e.svc.Enqueue(ctx, nil, "once-bad", nil)
	go func() {
		for i := 0; i < 2000; i++ {
			if j, _ := e.repo.Get(ctx, job.ID); j.Status == StatusRetrying {
				seen <- j.Error
				return
			}
			time.Sleep(50 * time.Microsecond)
		}
		seen <- ""
	}()
	done := e.wait(t, job.ID)
	if done.Status != StatusSucceeded || done.Attempts != 2 || done.Error != "" {
		t.Fatalf("%+v", done)
	}
	if msg := <-seen; msg != "transient" && msg != "" {
		t.Fatalf("retrying status carried %q", msg)
	}
}

func TestBadPayloadGoesStraightToFailed(t *testing.T) {
	e := newEnv(t)
	e.svc.Register("strict", func(_ context.Context, run *Run) (any, error) {
		var in struct{ N int }
		return nil, run.Decode(&in)
	}, queue.MaxRetry(5))
	job, _ := e.svc.Enqueue(ctx, nil, "strict", "not an object")
	done := e.wait(t, job.ID)
	if done.Status != StatusFailed || done.Attempts != 1 {
		t.Fatalf("unrecoverable errors must not be retried: %+v", done)
	}
}

func TestEnqueueUnknownTypeAndUnavailableQueue(t *testing.T) {
	e := newEnv(t)
	if _, err := e.svc.Enqueue(ctx, nil, "nope", nil); err == nil {
		t.Fatal("unregistered task type accepted")
	}
	rc, _ := redisx.New("")
	reg := queue.NewRegistry()
	repo := newFakeRepo()
	svc := NewService(repo, &queue.Fallback{}, reg, pubsub.NewHub(rc), nil) // production without Redis
	p := reqctx.NewPrincipal(uuid.New(), "u@example.com")
	_, err := svc.StartDemo(ctx, p, DemoRequest{Steps: 1, StepMS: 1})
	ae := apperr.From(err)
	if ae.Code != "queue_unavailable" || ae.Status != http.StatusServiceUnavailable || ae.RetryAfter == 0 {
		t.Fatalf("want 503 queue_unavailable, got %+v", ae)
	}
	for _, j := range repo.jobs {
		if j.Status != StatusFailed {
			t.Fatalf("orphan job must be marked failed: %+v", j)
		}
	}
}

func TestAccessControl(t *testing.T) {
	e := newEnv(t)
	alice := reqctx.NewPrincipal(uuid.New(), "a@example.com")
	bob := reqctx.NewPrincipal(uuid.New(), "b@example.com")
	admin := reqctx.NewPrincipal(uuid.New(), "admin@example.com", PermReadAny)
	job, err := e.svc.StartDemo(ctx, alice, DemoRequest{Steps: 1, StepMS: 1})
	if err != nil {
		t.Fatal(err)
	}
	e.wait(t, job.ID)
	if _, err := e.svc.Get(ctx, bob, job.ID); !apperr.Is(err, "not_found") {
		t.Fatalf("foreign job must be hidden: %v", err)
	}
	if _, err := e.svc.Get(ctx, admin, job.ID); err != nil {
		t.Fatal(err)
	}
	pg := pagination.Params{Page: 1, PerPage: 20}
	if _, n, _ := e.svc.List(ctx, bob, Filter{}, true, pg); n != 0 {
		t.Fatalf("scope=all without permission must fall back to own jobs, got %d", n)
	}
	if _, n, _ := e.svc.List(ctx, admin, Filter{}, true, pg); n != 1 {
		t.Fatalf("admin sees %d", n)
	}
	if _, n, _ := e.svc.List(ctx, alice, Filter{Status: StatusSucceeded}, false, pg); n != 1 {
		t.Fatalf("alice sees %d", n)
	}
}

func TestDemoJobFailsFirstThenSucceeds(t *testing.T) {
	e := newEnv(t)
	p := reqctx.NewPrincipal(uuid.New(), "a@example.com")
	job, _ := e.svc.StartDemo(ctx, p, DemoRequest{Steps: 2, StepMS: 1, FailTimes: 1})
	done := e.wait(t, job.ID)
	if done.Status != StatusSucceeded || done.Attempts != 2 {
		t.Fatalf("%+v", done)
	}
}

func TestDemoValidation(t *testing.T) {
	d := DemoRequest{}
	if errs := d.Validate(); len(errs) != 0 || d.Steps != 5 || d.StepMS != 300 {
		t.Fatalf("defaults: %+v %v", d, errs)
	}
	bad := DemoRequest{Steps: 500, StepMS: 99999, FailTimes: 9}
	if errs := bad.Validate(); len(errs) != 3 {
		t.Fatalf("%v", errs)
	}
}

// ---- HTTP ----

func (e env) router(p *reqctx.Principal) http.Handler {
	h := NewHandler(e.svc, sse.NewLimiter(1, nil))
	return testutil.Router(p, func(r chi.Router) { h.Routes(r); h.StreamRoutes(r) })
}

func TestHTTPJobs(t *testing.T) {
	e := newEnv(t)
	alice := reqctx.NewPrincipal(uuid.New(), "a@example.com")
	h := e.router(alice)
	testutil.Want(t, testutil.Do(t, e.router(nil), "GET", "/jobs", nil), http.StatusUnauthorized)
	testutil.Want(t, testutil.Do(t, e.router(nil), "POST", "/jobs/demo", map[string]int{}), http.StatusUnauthorized)

	rec := testutil.Do(t, h, "POST", "/jobs/demo", map[string]int{"steps": 99})
	testutil.Want(t, rec, http.StatusUnprocessableEntity)
	rec = testutil.Do(t, h, "POST", "/jobs/demo", map[string]int{"steps": 2, "step_ms": 1})
	testutil.Want(t, rec, http.StatusAccepted)
	job := testutil.Decode[Job](t, rec)
	e.wait(t, job.ID)

	rec = testutil.Do(t, h, "GET", "/jobs/"+job.ID.String(), nil)
	testutil.Want(t, rec, http.StatusOK)
	if got := testutil.Decode[Job](t, rec); got.Status != StatusSucceeded {
		t.Fatalf("%+v", got)
	}
	rec = testutil.Do(t, h, "GET", "/jobs?status=succeeded", nil)
	if got := testutil.Decode[pagination.Response[Job]](t, rec); got.Meta.Total != 1 {
		t.Fatalf("%+v", got)
	}
	testutil.Want(t, testutil.Do(t, h, "GET", "/jobs?status=bogus", nil), http.StatusUnprocessableEntity)
	testutil.Want(t, testutil.Do(t, h, "GET", "/jobs/not-a-uuid", nil), http.StatusBadRequest)
	other := e.router(reqctx.NewPrincipal(uuid.New(), "b@example.com"))
	testutil.Want(t, testutil.Do(t, other, "GET", "/jobs/"+job.ID.String(), nil), http.StatusNotFound)
	testutil.Want(t, testutil.Do(t, other, "GET", "/jobs/"+job.ID.String()+"/events", nil), http.StatusNotFound)
}

func TestHTTPEventsStream(t *testing.T) {
	e := newEnv(t)
	alice := reqctx.NewPrincipal(uuid.New(), "a@example.com")
	srv := httptest.NewServer(e.router(alice))
	defer srv.Close()
	job, _ := e.svc.StartDemo(ctx, alice, DemoRequest{Steps: 3, StepMS: 15})

	resp, err := http.Get(srv.URL + "/jobs/" + job.ID.String() + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("content type: %s", resp.Header.Get("Content-Type"))
	}
	var events []string
	var last Job
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		line := sc.Text()
		if ev, ok := strings.CutPrefix(line, "event: "); ok {
			events = append(events, ev)
		}
		if data, ok := strings.CutPrefix(line, "data: "); ok && events[len(events)-1] == "job" {
			if err := json.Unmarshal([]byte(data), &last); err != nil {
				t.Fatalf("bad job frame %q: %v", data, err)
			}
		}
	}
	if len(events) < 3 || events[0] != "job" || events[len(events)-1] != "done" {
		t.Fatalf("events = %v", events)
	}
	if last.Status != StatusSucceeded || last.Progress != 100 {
		t.Fatalf("the last job frame must be terminal: %+v", last)
	}
}
