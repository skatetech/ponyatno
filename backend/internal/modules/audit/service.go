// Package audit records who did what. Modules depend only on Recorder.
package audit

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/platform/queue"
	"boilerplate/internal/shared/pagination"
	"boilerplate/internal/shared/perm"
	"boilerplate/internal/shared/reqctx"
)

const (
	Success = "success"
	Failure = "failure"

	TaskWrite = "audit.write"

	PermRead = "audit:read"
)

var Permissions = []perm.Def{
	{Name: PermRead, Description: "View the audit log"},
}

// Event is one audit record. Actor, IP, user agent and request id are filled
// from the request context when left empty.
type Event struct {
	ActorID      *uuid.UUID     `json:"actor_id,omitempty"`
	ActorEmail   string         `json:"actor_email,omitempty"`
	Action       string         `json:"action"`
	ResourceType string         `json:"resource_type,omitempty"`
	ResourceID   string         `json:"resource_id,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
	IP           string         `json:"ip,omitempty"`
	UserAgent    string         `json:"user_agent,omitempty"`
	RequestID    string         `json:"request_id,omitempty"`
	Result       string         `json:"result,omitempty"`
	At           time.Time      `json:"at"`
}

// Recorder is the interface handed to other modules.
type Recorder interface {
	Record(ctx context.Context, e Event)
}

// Entry is a stored audit record.
type Entry struct {
	ID           int64           `json:"id"`
	ActorID      *uuid.UUID      `json:"actor_id"`
	ActorEmail   string          `json:"actor_email"`
	Action       string          `json:"action"`
	ResourceType string          `json:"resource_type"`
	ResourceID   string          `json:"resource_id"`
	Metadata     json.RawMessage `json:"metadata"`
	IP           string          `json:"ip"`
	UserAgent    string          `json:"user_agent"`
	RequestID    string          `json:"request_id"`
	Result       string          `json:"result"`
	CreatedAt    time.Time       `json:"created_at"`
}

type Filter struct {
	ActorID      *uuid.UUID
	Action       string // prefix match, e.g. "auth."
	ResourceType string
	ResourceID   string
	Result       string
	From, To     *time.Time
}

type Repository interface {
	Insert(ctx context.Context, e Event) error
	List(ctx context.Context, f Filter, p pagination.Params) ([]Entry, int64, error)
}

type Service struct {
	repo  Repository
	queue queue.Queue
}

func NewService(repo Repository, q queue.Queue) *Service {
	return &Service{repo: repo, queue: q}
}

// RegisterHandlers wires the queue consumer.
func (s *Service) RegisterHandlers(reg *queue.Registry) {
	reg.Register(TaskWrite, func(ctx context.Context, payload []byte) error {
		var e Event
		if err := json.Unmarshal(payload, &e); err != nil {
			return queue.ErrSkipRetry
		}
		return s.repo.Insert(ctx, e)
	})
}

var secretKeys = []string{"password", "token", "secret", "authorization", "api_key", "apikey", "cookie", "credential"}

// Sanitize removes values whose key looks like a secret, recursively.
func Sanitize(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		lk := strings.ToLower(k)
		redacted := false
		for _, s := range secretKeys {
			if strings.Contains(lk, s) {
				redacted = true
				break
			}
		}
		switch {
		case redacted:
			out[k] = "[redacted]"
		default:
			out[k] = sanitizeValue(v)
		}
	}
	return out
}

func sanitizeValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return Sanitize(t)
	case []any:
		out := make([]any, len(t))
		for i := range t {
			out[i] = sanitizeValue(t[i])
		}
		return out
	case string:
		if len(t) > 2000 {
			return t[:2000] + "…"
		}
		return t
	default:
		return v
	}
}

// Prepare fills defaults from the context and strips secrets.
func Prepare(ctx context.Context, e Event) Event {
	meta := reqctx.MetaFrom(ctx)
	if e.IP == "" {
		e.IP = meta.IP
	}
	if e.UserAgent == "" {
		e.UserAgent = meta.UserAgent
	}
	if e.RequestID == "" {
		e.RequestID = meta.RequestID
	}
	if p := reqctx.PrincipalFrom(ctx); p != nil && e.ActorID == nil {
		id := p.UserID
		e.ActorID = &id
		if e.ActorEmail == "" {
			e.ActorEmail = p.Email
		}
	}
	if e.Result == "" {
		e.Result = Success
	}
	if e.At.IsZero() {
		e.At = time.Now().UTC()
	}
	e.Metadata = Sanitize(e.Metadata)
	return e
}

// Record enqueues the event; if the queue is unavailable it writes directly.
// It never fails the caller: audit problems are logged.
func (s *Service) Record(ctx context.Context, e Event) {
	e = Prepare(ctx, e)
	payload, err := json.Marshal(e)
	if err != nil {
		slog.Error("audit: marshal event", "error", err.Error(), "action", e.Action)
		return
	}
	// Detach from the request: the record must survive a cancelled request.
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if _, err := s.queue.Enqueue(bg, queue.Task{Type: TaskWrite, Payload: payload},
		queue.InQueue(queue.Low), queue.MaxRetry(8), queue.Timeout(15*time.Second)); err == nil {
		return
	}
	if err := s.repo.Insert(bg, e); err != nil {
		slog.Error("audit: event lost", "error", err.Error(), "action", e.Action)
	}
}

func (s *Service) List(ctx context.Context, f Filter, p pagination.Params) ([]Entry, int64, error) {
	return s.repo.List(ctx, f, p)
}

// Memory is a Recorder that keeps events in memory (tests).
type Memory struct {
	mu     sync.Mutex
	events []Event
}

func NewMemory() *Memory { return &Memory{} }

func (m *Memory) Record(ctx context.Context, e Event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, Prepare(ctx, e))
}

func (m *Memory) Events() []Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Event(nil), m.events...)
}

// Actions returns recorded action names in order.
func (m *Memory) Actions() []string {
	var out []string
	for _, e := range m.Events() {
		out = append(out, e.Action)
	}
	return out
}
