package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/platform/pubsub"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
)

// PermissionLoader rebuilds a user's permissions when an execution runs
// outside the request that created it (resume, recovery).
type PermissionLoader interface {
	Effective(ctx context.Context, userID uuid.UUID) (map[string]struct{}, error)
}

// Manager is the execution manager. Executions run in background goroutines
// of whichever process picks them up; ownership is a lease row in Postgres
// (renewed by a heartbeat), so it works with or without Redis. Cancellation
// is a DB flag plus a pub/sub signal; recovery resumes active executions
// whose lease expired.
type Manager struct {
	repo   Repository
	rt     *Runtime
	events *EventBus
	ps     pubsub.PubSub
	perms  PermissionLoader
	cfg    Config

	owner    string
	LeaseTTL time.Duration
	// RecoverEvery is the period of the recovery sweep in Run.
	RecoverEvery time.Duration

	base context.Context
	stop context.CancelCauseFunc
	sem  chan struct{}

	mu       sync.Mutex
	active   map[uuid.UUID]context.CancelCauseFunc
	inflight map[uuid.UUID]struct{}
	closing  bool
	wg       sync.WaitGroup
}

func newOwner() string {
	host, _ := os.Hostname()
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s:%d:%s", host, os.Getpid(), hex.EncodeToString(b))
}

func NewManager(repo Repository, rt *Runtime, events *EventBus, ps pubsub.PubSub, perms PermissionLoader, cfg Config, maxConcurrent int) *Manager {
	if maxConcurrent <= 0 {
		maxConcurrent = 32
	}
	base, stop := context.WithCancelCause(context.Background())
	return &Manager{repo: repo, rt: rt, events: events, ps: ps, perms: perms, cfg: cfg, owner: newOwner(),
		LeaseTTL: 30 * time.Second, RecoverEvery: 15 * time.Second, base: base, stop: stop,
		sem: make(chan struct{}, maxConcurrent), active: map[uuid.UUID]context.CancelCauseFunc{},
		inflight: map[uuid.UUID]struct{}{}}
}

// Start runs (or resumes) an execution in the background. It is a no-op if
// another live process already holds the execution.
func (m *Manager) Start(id uuid.UUID) {
	m.mu.Lock()
	// Registering after Wait has started is a WaitGroup misuse, and a new
	// execution would outlive Shutdown anyway.
	if m.closing {
		m.mu.Unlock()
		return
	}
	if _, ok := m.inflight[id]; ok {
		m.mu.Unlock()
		return
	}
	m.inflight[id] = struct{}{}
	// Add under the same lock that Shutdown uses to set closing, so Wait
	// cannot start between the check and the registration.
	m.wg.Add(1)
	m.mu.Unlock()

	go func() {
		defer m.wg.Done()
		defer func() {
			m.mu.Lock()
			delete(m.inflight, id)
			m.mu.Unlock()
		}()
		m.run(id)
	}()
}

func (m *Manager) run(id uuid.UUID) {
	select {
	case m.sem <- struct{}{}:
	case <-m.base.Done():
		return // shutting down: recovery elsewhere will pick it up
	}
	defer func() { <-m.sem }()

	ctx := m.base
	ex, err := m.repo.AcquireLease(ctx, id, m.owner, m.LeaseTTL)
	if err != nil {
		if !errors.Is(err, errNotAcquired) {
			slog.Warn("agent: cannot acquire execution", "execution_id", id.String(), "error", err.Error())
		}
		return
	}
	perms, err := m.perms.Effective(ctx, ex.UserID)
	p := &reqctx.Principal{UserID: ex.UserID, Perms: perms}
	if err != nil || !p.Can(PermUse) {
		if err == nil {
			err = apperr.MissingPermission(PermUse)
		}
		m.rt.failUnstarted(ctx, &ex, m.owner, err)
		return
	}
	ctx = reqctx.WithMeta(reqctx.WithPrincipal(ctx, p), reqctx.Meta{RequestID: ex.RequestID})
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	remaining := m.cfg.Limits.ExecutionTimeout() - time.Duration(ex.Checkpoint.ActiveMS)*time.Millisecond
	if remaining <= 0 {
		remaining = time.Millisecond
	}
	ctx, cancelTimeout := context.WithTimeoutCause(ctx, remaining, errTimeout)
	defer cancelTimeout()

	m.mu.Lock()
	m.active[id] = cancel
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.active, id)
		m.mu.Unlock()
	}()

	// Cancel requests published by other replicas.
	if m.ps != nil {
		sig, unsub := m.ps.Subscribe(cancelChannel(id))
		defer unsub()
		go func() {
			select {
			case <-ctx.Done():
			case <-sig:
				cancel(errCancelled)
			}
		}()
	}
	go m.heartbeat(ctx, cancel, id)
	m.rt.Run(ctx, &ex, p, m.owner)
}

// heartbeat renews the lease and doubles as the cross-process cancel check
// when pub/sub is in-process only.
func (m *Manager) heartbeat(ctx context.Context, cancel context.CancelCauseFunc, id uuid.UUID) {
	t := time.NewTicker(m.LeaseTTL / 3)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			cancelRequested, err := m.repo.RenewLease(c, id, m.owner, m.LeaseTTL)
			done()
			switch {
			case errors.Is(err, errLeaseLost):
				// Parked or finished between ticks, or taken over.
				if ctx.Err() == nil {
					cancel(errLeaseLost)
				}
				return
			case err != nil:
				slog.Warn("agent: lease renewal failed", "execution_id", id.String(), "error", err.Error())
			case cancelRequested:
				cancel(errCancelled)
				return
			}
		}
	}
}

// CancelLocal stops an execution running in this process.
func (m *Manager) CancelLocal(id uuid.UUID) {
	m.mu.Lock()
	cancel := m.active[id]
	m.mu.Unlock()
	if cancel != nil {
		cancel(errCancelled)
	}
}

// SignalCancel reaches the process running the execution, wherever it is.
func (m *Manager) SignalCancel(ctx context.Context, id uuid.UUID) {
	m.CancelLocal(id)
	if m.ps != nil {
		m.ps.Publish(ctx, cancelChannel(id), []byte("cancel"))
	}
}

// Run keeps recovery going until ctx ends, then stops local executions so
// another process can resume them.
func (m *Manager) Run(ctx context.Context, cleanup func(context.Context)) {
	t := time.NewTicker(m.RecoverEvery)
	defer t.Stop()
	lastCleanup := time.Time{}
	m.Recover(ctx)
	for {
		select {
		case <-ctx.Done():
			m.Shutdown(10 * time.Second)
			return
		case <-t.C:
			m.Recover(ctx)
			if cleanup != nil && time.Since(lastCleanup) > time.Hour {
				lastCleanup = time.Now()
				cleanup(ctx)
			}
		}
	}
}

// Shutdown interrupts local executions (they keep their status and are
// recovered elsewhere) and waits for them up to timeout.
func (m *Manager) Shutdown(timeout time.Duration) {
	m.stop(errShutdown)
	m.mu.Lock()
	m.closing = true
	for _, cancel := range m.active {
		cancel(errShutdown)
	}
	m.mu.Unlock()
	done := make(chan struct{})
	go func() { m.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
		slog.Warn("agent: executions still running at shutdown")
	}
}

// Recover expires unanswered approvals and resumes executions abandoned by
// a dead process. Safe to run on every replica at once: leases and
// conditional updates decide who wins.
func (m *Manager) Recover(ctx context.Context) {
	expired, err := m.repo.ExpireApprovals(ctx, 50)
	if err != nil {
		slog.Warn("agent: expire approvals", "error", err.Error())
	}
	for _, a := range expired {
		m.events.Emit(ctx, a.ExecutionID, EventApprovalResolved, a)
		if _, ok, err := m.repo.ResumeParked(ctx, a.ExecutionID); err == nil && ok {
			m.Start(a.ExecutionID)
		}
	}
	stale, err := m.repo.ListStale(ctx, 2*m.LeaseTTL, 20)
	if err != nil {
		slog.Warn("agent: list stale executions", "error", err.Error())
		return
	}
	for _, ex := range stale {
		slog.Info("agent: recovering execution", "execution_id", ex.ID.String(), "status", ex.Status)
		m.Start(ex.ID)
	}
}

// Wait blocks until every goroutine started by Start has returned (tests).
func (m *Manager) Wait() { m.wg.Wait() }
