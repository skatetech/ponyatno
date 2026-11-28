package agent

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
)

// fakeRepo mirrors the SQL semantics of PgRepository (leases, conditional
// updates, context filtering) in memory. Integration tests run the same
// scenarios against Postgres.
type fakeRepo struct {
	mu        sync.Mutex
	convs     map[uuid.UUID]Conversation
	msgs      []Message
	execs     map[uuid.UUID]Execution
	events    []Event
	approvals map[uuid.UUID]Approval
	memories  map[uuid.UUID]Memory
	seq       int64
	eventSeq  int64
	now       func() time.Time
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{convs: map[uuid.UUID]Conversation{}, execs: map[uuid.UUID]Execution{},
		approvals: map[uuid.UUID]Approval{}, memories: map[uuid.UUID]Memory{}, now: time.Now}
}

var activeStatuses = map[string]bool{StatusPending: true, StatusRunning: true, StatusWaitingForTool: true, StatusWaitingForApproval: true}
var runnableStatuses = map[string]bool{StatusPending: true, StatusRunning: true, StatusWaitingForTool: true}

func clone[T any](v T) T {
	b, _ := json.Marshal(v)
	var out T
	_ = json.Unmarshal(b, &out)
	return out
}

// execution copies keep the checkpoint isolated like a DB round trip would.
func (r *fakeRepo) cp(e Execution) Execution {
	e.Checkpoint = clone(e.Checkpoint)
	if e.Plan != nil {
		p := clone(*e.Plan)
		e.Plan = &p
	}
	e.Iteration, e.ToolCallCount = e.Checkpoint.Iteration, e.Checkpoint.ToolCalls
	return e
}

func (r *fakeRepo) CreateConversation(_ context.Context, userID uuid.UUID, title string) (Conversation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	c := Conversation{ID: uuid.New(), UserID: userID, Title: title, CreatedAt: now, UpdatedAt: now}
	r.convs[c.ID] = c
	return c, nil
}

func (r *fakeRepo) GetConversation(_ context.Context, id uuid.UUID) (Conversation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.convs[id]
	if !ok {
		return Conversation{}, apperr.NotFound("conversation")
	}
	c.HasSummary = c.Summary != ""
	return c, nil
}

func (r *fakeRepo) ListConversations(_ context.Context, userID uuid.UUID, pg pagination.Params) ([]Conversation, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Conversation
	for _, c := range r.convs {
		if c.UserID == userID {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	total := int64(len(out))
	lo := min(int(pg.Offset()), len(out))
	hi := min(lo+int(pg.Limit()), len(out))
	return out[lo:hi], total, nil
}

func (r *fakeRepo) TouchConversation(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.convs[id]; ok {
		c.UpdatedAt = r.now()
		r.convs[id] = c
	}
	return nil
}

func (r *fakeRepo) SaveSummary(_ context.Context, id uuid.UUID, summary string, upto int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.convs[id]
	c.Summary, c.SummaryUpto = summary, upto
	r.convs[id] = c
	return nil
}

func (r *fakeRepo) DeleteConversation(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.convs[id]; !ok {
		return apperr.NotFound("conversation")
	}
	delete(r.convs, id)
	var keep []Message
	for _, m := range r.msgs {
		if m.ConversationID != id {
			keep = append(keep, m)
		}
	}
	r.msgs = keep
	for eid, e := range r.execs {
		if e.ConversationID == id {
			delete(r.execs, eid)
		}
	}
	return nil
}

func (r *fakeRepo) InsertMessage(_ context.Context, m Message) (Message, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.convs[m.ConversationID]; !ok {
		return Message{}, apperr.NotFound("conversation")
	}
	r.seq++
	m.ID, m.Seq, m.CreatedAt = uuid.New(), r.seq, r.now()
	if m.ToolCalls == nil {
		m.ToolCalls = []ToolCallRef{}
	}
	m = clone2(m)
	r.msgs = append(r.msgs, m)
	return m, nil
}

func (r *fakeRepo) InsertLeased(ctx context.Context, m Message, owner string) (Message, bool, error) {
	r.mu.Lock()
	e, ok := r.execs[*m.ExecutionID]
	if !ok || e.LeaseOwner != owner {
		r.mu.Unlock()
		return Message{}, false, errLeaseLost
	}
	if m.Role == RoleTool && m.ToolCallID != "" {
		for _, other := range r.msgs {
			if other.ExecutionID != nil && *other.ExecutionID == *m.ExecutionID &&
				other.Role == RoleTool && other.ToolCallID == m.ToolCallID {
				found := clone2(other)
				r.mu.Unlock()
				return found, false, nil
			}
		}
	}
	r.mu.Unlock()
	msg, err := r.InsertMessage(ctx, m)
	return msg, err == nil, err
}

// clone2 keeps ProviderData (hidden from JSON) while deep-copying the rest.
func clone2(m Message) Message {
	pd := m.ProviderData
	out := clone(m)
	out.ProviderData = pd
	if out.Citations == nil {
		out.Citations = nil
	}
	return out
}

func (r *fakeRepo) ListMessages(_ context.Context, conversationID uuid.UUID, limit int) ([]Message, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Message
	for _, m := range r.msgs {
		if m.ConversationID == conversationID {
			out = append(out, clone2(m))
		}
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

func (r *fakeRepo) ContextMessages(_ context.Context, conversationID uuid.UUID, afterSeq int64, executionID uuid.UUID) ([]Message, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Message
	for _, m := range r.msgs {
		if m.ConversationID != conversationID || m.Seq <= afterSeq || m.ExecutionID == nil {
			continue
		}
		e, ok := r.execs[*m.ExecutionID]
		if !ok || (e.Status != StatusCompleted && e.ID != executionID) {
			continue
		}
		out = append(out, clone2(m))
	}
	return out, nil
}

func (r *fakeRepo) ExecutionMessages(_ context.Context, executionID uuid.UUID) ([]Message, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Message
	for _, m := range r.msgs {
		if m.ExecutionID != nil && *m.ExecutionID == executionID {
			out = append(out, clone2(m))
		}
	}
	return out, nil
}

func (r *fakeRepo) CreateExecution(_ context.Context, e Execution) (Execution, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, other := range r.execs {
		if other.ConversationID == e.ConversationID && activeStatuses[other.Status] {
			return Execution{}, errActiveExecution
		}
	}
	now := r.now()
	e.ID, e.Status, e.CreatedAt, e.UpdatedAt = uuid.New(), StatusPending, now, now
	r.execs[e.ID] = e
	return r.cp(e), nil
}

func (r *fakeRepo) GetExecution(_ context.Context, id uuid.UUID) (Execution, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.execs[id]
	if !ok {
		return Execution{}, apperr.NotFound("execution")
	}
	return r.cp(e), nil
}

func (r *fakeRepo) ListExecutions(_ context.Context, conversationID uuid.UUID, limit int) ([]Execution, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Execution
	for _, e := range r.execs {
		if e.ConversationID == conversationID {
			out = append(out, r.cp(e))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (r *fakeRepo) CountActive(_ context.Context, userID uuid.UUID) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var n int64
	for _, e := range r.execs {
		if e.UserID == userID && runnableStatuses[e.Status] {
			n++
		}
	}
	return n, nil
}

func (r *fakeRepo) AcquireLease(_ context.Context, id uuid.UUID, owner string, ttl time.Duration) (Execution, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.execs[id]
	now := r.now()
	if !ok || !runnableStatuses[e.Status] || e.CancelRequested ||
		(e.LeaseUntil != nil && !e.LeaseUntil.Before(now)) {
		return Execution{}, errNotAcquired
	}
	until := now.Add(ttl)
	e.LeaseOwner, e.LeaseUntil = owner, &until
	if e.Status == StatusPending {
		e.Status = StatusRunning
	}
	if e.StartedAt == nil {
		e.StartedAt = &now
	}
	e.Attempts++
	e.UpdatedAt = now
	r.execs[id] = e
	return r.cp(e), nil
}

func (r *fakeRepo) RenewLease(_ context.Context, id uuid.UUID, owner string, ttl time.Duration) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.execs[id]
	if !ok || e.LeaseOwner != owner || (e.Status != StatusRunning && e.Status != StatusWaitingForTool) {
		return false, errLeaseLost
	}
	until := r.now().Add(ttl)
	e.LeaseUntil = &until
	r.execs[id] = e
	return e.CancelRequested, nil
}

func (r *fakeRepo) SaveExecution(_ context.Context, in Execution, owner string, mode SaveMode) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.execs[in.ID]
	if !ok || e.LeaseOwner != owner {
		return errLeaseLost
	}
	e.Status, e.Mode, e.CurrentStep, e.Plan, e.Checkpoint = in.Status, in.Mode, in.CurrentStep, in.Plan, clone(in.Checkpoint)
	e.FinishReason, e.InputTokens, e.OutputTokens, e.CostUSD, e.Model = in.FinishReason, in.InputTokens, in.OutputTokens, in.CostUSD, in.Model
	e.ErrorCode, e.Error, e.DurationMS, e.CompletedAt = in.ErrorCode, in.Error, in.DurationMS, in.CompletedAt
	if mode == ReleaseLease {
		e.LeaseOwner, e.LeaseUntil = "", nil
	}
	e.UpdatedAt = r.now()
	r.execs[in.ID] = e
	return nil
}

func (r *fakeRepo) RequestCancel(_ context.Context, id uuid.UUID) (Execution, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.execs[id]
	if !ok || !activeStatuses[e.Status] {
		return Execution{}, false, nil
	}
	e.CancelRequested = true
	r.execs[id] = e
	return r.cp(e), true, nil
}

func (r *fakeRepo) CancelIdle(_ context.Context, id uuid.UUID) (Execution, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.execs[id]
	now := r.now()
	idle := e.Status == StatusWaitingForApproval ||
		(runnableStatuses[e.Status] && (e.LeaseUntil == nil || e.LeaseUntil.Before(now)))
	if !ok || !idle {
		return Execution{}, false, nil
	}
	e.Status, e.FinishReason, e.CurrentStep, e.CancelRequested, e.CompletedAt = StatusCancelled, "cancelled", "", true, &now
	e.LeaseOwner, e.LeaseUntil = "", nil
	r.execs[id] = e
	return r.cp(e), true, nil
}

func (r *fakeRepo) ResumeParked(_ context.Context, id uuid.UUID) (Execution, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.execs[id]
	if !ok || e.Status != StatusWaitingForApproval || e.CancelRequested {
		return Execution{}, false, nil
	}
	e.Status, e.CurrentStep, e.LeaseOwner, e.LeaseUntil = StatusRunning, "resuming", "", nil
	r.execs[id] = e
	return r.cp(e), true, nil
}

func (r *fakeRepo) ListStale(_ context.Context, grace time.Duration, limit int) ([]Execution, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	var out []Execution
	for _, e := range r.execs {
		if !runnableStatuses[e.Status] {
			continue
		}
		if (e.LeaseUntil != nil && e.LeaseUntil.Before(now)) || (e.LeaseUntil == nil && e.UpdatedAt.Before(now.Add(-grace))) {
			out = append(out, r.cp(e))
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (r *fakeRepo) FailAbandoned(_ context.Context, id uuid.UUID, code, msg string) (Execution, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.execs[id]
	if !ok || !runnableStatuses[e.Status] {
		return Execution{}, false, nil
	}
	now := r.now()
	e.Status, e.ErrorCode, e.Error, e.CompletedAt, e.LeaseOwner, e.LeaseUntil = StatusFailed, code, msg, &now, "", nil
	r.execs[id] = e
	return r.cp(e), true, nil
}

func (r *fakeRepo) InsertEvent(_ context.Context, executionID uuid.UUID, typ string, data json.RawMessage) (Event, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.eventSeq++
	ev := Event{ID: r.eventSeq, ExecutionID: executionID, Type: typ, Data: data, CreatedAt: r.now()}
	r.events = append(r.events, ev)
	return ev, nil
}

func (r *fakeRepo) ListEvents(_ context.Context, executionID uuid.UUID, afterID int64, limit int) ([]Event, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Event
	for _, ev := range r.events {
		if ev.ExecutionID == executionID && ev.ID > afterID {
			out = append(out, ev)
			if len(out) == limit {
				break
			}
		}
	}
	return out, nil
}

func (r *fakeRepo) eventTypes(executionID uuid.UUID) []string {
	evs, _ := r.ListEvents(context.Background(), executionID, 0, 10000)
	out := make([]string, len(evs))
	for i, ev := range evs {
		out[i] = ev.Type
	}
	return out
}

func (r *fakeRepo) CreateApproval(_ context.Context, a Approval) (Approval, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a.ID, a.Status, a.CreatedAt = uuid.New(), ApprovalPending, r.now()
	r.approvals[a.ID] = a
	return a, nil
}

func (r *fakeRepo) GetApproval(_ context.Context, id uuid.UUID) (Approval, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.approvals[id]
	if !ok {
		return Approval{}, apperr.NotFound("approval")
	}
	return a, nil
}

func (r *fakeRepo) ListApprovals(_ context.Context, userID uuid.UUID, status string, pg pagination.Params) ([]Approval, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Approval
	for _, a := range r.approvals {
		if a.UserID == userID && (status == "" || a.Status == status) {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, int64(len(out)), nil
}

func (r *fakeRepo) ExecutionApprovals(_ context.Context, executionID uuid.UUID) ([]Approval, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Approval
	for _, a := range r.approvals {
		if a.ExecutionID == executionID {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (r *fakeRepo) DecideApproval(_ context.Context, id uuid.UUID, status, comment string) (Approval, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.approvals[id]
	if !ok || a.Status != ApprovalPending {
		return Approval{}, false, nil
	}
	now := r.now()
	a.Status, a.Comment, a.DecidedAt = status, comment, &now
	r.approvals[id] = a
	return a, true, nil
}

func (r *fakeRepo) ExpireApprovals(_ context.Context, limit int) ([]Approval, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	var out []Approval
	for id, a := range r.approvals {
		if a.Status == ApprovalPending && a.ExpiresAt.Before(now) && len(out) < limit {
			a.Status, a.DecidedAt = ApprovalExpired, &now
			r.approvals[id] = a
			out = append(out, a)
		}
	}
	return out, nil
}

func (r *fakeRepo) RejectPendingApprovals(_ context.Context, executionID uuid.UUID, comment string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	for id, a := range r.approvals {
		if a.ExecutionID == executionID && a.Status == ApprovalPending {
			a.Status, a.Comment, a.DecidedAt = ApprovalRejected, comment, &now
			r.approvals[id] = a
		}
	}
	return nil
}

func (r *fakeRepo) live(m Memory) bool { return m.ExpiresAt == nil || m.ExpiresAt.After(r.now()) }

func (r *fakeRepo) active(m Memory) bool { return r.live(m) && m.Status == MemoryActive }

func (r *fakeRepo) CreateMemory(_ context.Context, m Memory) (Memory, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if m.Origin == "" {
		m.Origin = MemoryOriginAgent
	}
	if m.Status == "" {
		m.Status = MemoryPending
	}
	// Mirrors agent_memories_pending_content_idx: one pending review item per
	// user and text. A rewrite only folds into a proposal for the same target;
	// adopting another entry's proposal would apply the edit elsewhere.
	if m.Status == MemoryPending {
		for _, other := range r.memories {
			if other.UserID == m.UserID && other.Status == MemoryPending && strings.EqualFold(other.Content, m.Content) {
				if m.ReplacesID != nil && (other.ReplacesID == nil || *other.ReplacesID != *m.ReplacesID) {
					return Memory{}, ErrPendingDuplicate
				}
				return other, nil
			}
		}
	}
	m.ID, m.CreatedAt, m.UpdatedAt = uuid.New(), now, now
	r.memories[m.ID] = m
	return m, nil
}

func (r *fakeRepo) GetMemory(_ context.Context, id uuid.UUID) (Memory, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.memories[id]
	if !ok {
		return Memory{}, apperr.NotFound("memory")
	}
	return m, nil
}

func (r *fakeRepo) FindMemoryByContent(_ context.Context, userID uuid.UUID, content string) (Memory, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range r.memories {
		if m.UserID == userID && strings.EqualFold(m.Content, content) && r.active(m) {
			return m, true, nil
		}
	}
	return Memory{}, false, nil
}

func (r *fakeRepo) FindPendingMemoryByContent(_ context.Context, userID uuid.UUID, content string) (Memory, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range r.memories {
		if m.UserID == userID && m.Status == MemoryPending && r.live(m) && strings.EqualFold(m.Content, content) {
			return m, true, nil
		}
	}
	return Memory{}, false, nil
}

func (r *fakeRepo) FindPendingMemoryByTarget(_ context.Context, userID, targetID uuid.UUID) (Memory, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range r.memories {
		if m.UserID == userID && m.Status == MemoryPending && m.ReplacesID != nil && *m.ReplacesID == targetID {
			return m, true, nil
		}
	}
	return Memory{}, false, nil
}

func (r *fakeRepo) UpdateMemory(_ context.Context, in Memory) (Memory, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.memories[in.ID]
	if !ok {
		return Memory{}, apperr.NotFound("memory")
	}
	m.Kind, m.Content, m.ExpiresAt, m.UpdatedAt = in.Kind, in.Content, in.ExpiresAt, r.now()
	r.memories[in.ID] = m
	return m, nil
}

func (r *fakeRepo) UpdatePendingMemory(_ context.Context, in Memory) (Memory, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.memories[in.ID]
	if !ok || m.Status != MemoryPending {
		return Memory{}, false, nil
	}
	for id, other := range r.memories {
		if id != m.ID && other.UserID == m.UserID && other.Status == MemoryPending && strings.EqualFold(other.Content, in.Content) {
			return Memory{}, false, ErrPendingDuplicate
		}
	}
	m.Kind, m.Content, m.ExpiresAt, m.UpdatedAt = in.Kind, in.Content, in.ExpiresAt, r.now()
	r.memories[in.ID] = m
	return m, true, nil
}

func (r *fakeRepo) ApproveMemory(_ context.Context, userID, id uuid.UUID) (Memory, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.memories[id]
	if !ok || m.UserID != userID || m.Status != MemoryPending {
		return Memory{}, false, nil
	}
	now := r.now()
	m.Status, m.ReviewedAt, m.UpdatedAt = MemoryActive, &now, now
	target := m.ReplacesID
	if target != nil {
		delete(r.memories, *target)
		// Mirrors the ON DELETE SET NULL cascade in Postgres.
		m.ReplacesID = nil
	}
	// A concurrent proposal for the same entry must not become active too.
	for otherID, other := range r.memories {
		if other.Status == MemoryPending && other.ReplacesID != nil && target != nil && *other.ReplacesID == *target {
			other.Status, other.ReviewedAt, other.UpdatedAt = MemoryRejected, &now, now
			r.memories[otherID] = other
		}
	}
	r.memories[id] = m
	return m, true, nil
}

func (r *fakeRepo) RejectMemory(_ context.Context, userID, id uuid.UUID) (Memory, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.memories[id]
	if !ok || m.UserID != userID || m.Status != MemoryPending {
		return Memory{}, false, nil
	}
	now := r.now()
	m.Status, m.ReviewedAt, m.UpdatedAt = MemoryRejected, &now, now
	r.memories[id] = m
	return m, true, nil
}

func (r *fakeRepo) DeleteMemory(_ context.Context, userID, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.memories[id]
	if !ok || m.UserID != userID {
		return apperr.NotFound("memory")
	}
	delete(r.memories, id)
	for otherID, other := range r.memories {
		if other.ReplacesID != nil && *other.ReplacesID == id {
			delete(r.memories, otherID)
		}
	}
	return nil
}

func (r *fakeRepo) userMemories(userID uuid.UUID) []Memory {
	var out []Memory
	for _, m := range r.memories {
		if m.UserID == userID && r.live(m) {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out
}

func (r *fakeRepo) activeMemories(userID uuid.UUID) []Memory {
	var out []Memory
	for _, m := range r.userMemories(userID) {
		if m.Status == MemoryActive {
			out = append(out, m)
		}
	}
	return out
}

func (r *fakeRepo) ListMemories(_ context.Context, userID uuid.UUID, q string, pg pagination.Params) ([]Memory, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Memory
	for _, m := range r.userMemories(userID) {
		if q == "" || strings.Contains(strings.ToLower(m.Content), strings.ToLower(q)) {
			out = append(out, m)
		}
	}
	total := int64(len(out))
	from := int(pg.Offset())
	if from > len(out) {
		from = len(out)
	}
	to := from + int(pg.Limit())
	if to > len(out) {
		to = len(out)
	}
	return out[from:to], total, nil
}

func (r *fakeRepo) CountMemories(_ context.Context, userID uuid.UUID) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return int64(len(r.activeMemories(userID))), nil
}

func (r *fakeRepo) CountPendingMemories(_ context.Context, userID uuid.UUID) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var n int64
	for _, m := range r.memories {
		if m.UserID == userID && m.Status == MemoryPending && r.live(m) {
			n++
		}
	}
	return n, nil
}

// SearchMemories approximates the FTS query: any prefix term matches.
func (r *fakeRepo) SearchMemories(_ context.Context, userID uuid.UUID, tsq string, limit int) ([]Memory, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var terms []string
	for _, t := range strings.Split(tsq, "|") {
		if t = strings.TrimSuffix(strings.TrimSpace(t), ":*"); t != "" {
			terms = append(terms, t)
		}
	}
	var out []Memory
	for _, m := range r.activeMemories(userID) {
		match := len(terms) == 0
		for _, t := range terms {
			if strings.Contains(strings.ToLower(m.Content), t) {
				match = true
			}
		}
		if match {
			out = append(out, m)
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (r *fakeRepo) DeleteExpiredMemories(_ context.Context) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var n int64
	for id, m := range r.memories {
		if !r.live(m) {
			delete(r.memories, id)
			n++
		}
	}
	return n, nil
}

var _ Repository = (*fakeRepo)(nil)
var _ Repository = (*PgRepository)(nil)

func (r *fakeRepo) ResetMemory(_ context.Context, user uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, m := range r.memories {
		if m.UserID == user {
			delete(r.memories, id)
		}
	}
	return nil
}
