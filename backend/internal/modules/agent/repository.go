package agent

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"boilerplate/internal/modules/ai"
	"boilerplate/internal/platform/db"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
)

var (
	// errNotAcquired: another live process runs the execution, or it is no
	// longer runnable.
	errNotAcquired = errors.New("agent: execution lease not acquired")
	// errLeaseLost: this process no longer owns the execution.
	errLeaseLost = errors.New("agent: execution lease lost")
	// ErrPendingDuplicate: another pending proposal already has this text
	// (agent_memories_pending_content_idx). Standalone proposals fold into
	// it, but a rewrite must not silently switch to a different target.
	ErrPendingDuplicate = errors.New("agent: a pending memory with this content already exists")
)

// SaveMode tells SaveExecution whether the process keeps its lease.
type SaveMode bool

const (
	KeepLease    SaveMode = false
	ReleaseLease SaveMode = true
)

// Repository is the persistence boundary of the agent (Postgres is the
// source of truth; tests use an in-memory fake).
type Repository interface {
	ResetMemory(context.Context, uuid.UUID) error
	CreateConversation(ctx context.Context, userID uuid.UUID, title string) (Conversation, error)
	GetConversation(ctx context.Context, id uuid.UUID) (Conversation, error)
	ListConversations(ctx context.Context, userID uuid.UUID, pg pagination.Params) ([]Conversation, int64, error)
	TouchConversation(ctx context.Context, id uuid.UUID) error
	SaveSummary(ctx context.Context, id uuid.UUID, summary string, upto int64) error
	DeleteConversation(ctx context.Context, id uuid.UUID) error

	InsertMessage(ctx context.Context, m Message) (Message, error)
	// InsertLeased writes a loop message only while owner holds the lease.
	// A repeated tool result for the same call returns the stored one with
	// created=false instead of failing.
	InsertLeased(ctx context.Context, m Message, owner string) (Message, bool, error)
	// ListMessages returns the latest `limit` messages in chronological order.
	ListMessages(ctx context.Context, conversationID uuid.UUID, limit int) ([]Message, error)
	ContextMessages(ctx context.Context, conversationID uuid.UUID, afterSeq int64, executionID uuid.UUID) ([]Message, error)
	ExecutionMessages(ctx context.Context, executionID uuid.UUID) ([]Message, error)

	CreateExecution(ctx context.Context, e Execution) (Execution, error)
	GetExecution(ctx context.Context, id uuid.UUID) (Execution, error)
	ListExecutions(ctx context.Context, conversationID uuid.UUID, limit int) ([]Execution, error)
	CountActive(ctx context.Context, userID uuid.UUID) (int64, error)
	AcquireLease(ctx context.Context, id uuid.UUID, owner string, ttl time.Duration) (Execution, error)
	RenewLease(ctx context.Context, id uuid.UUID, owner string, ttl time.Duration) (cancelRequested bool, err error)
	SaveExecution(ctx context.Context, e Execution, owner string, mode SaveMode) error
	RequestCancel(ctx context.Context, id uuid.UUID) (Execution, bool, error)
	CancelIdle(ctx context.Context, id uuid.UUID) (Execution, bool, error)
	ResumeParked(ctx context.Context, id uuid.UUID) (Execution, bool, error)
	ListStale(ctx context.Context, grace time.Duration, limit int) ([]Execution, error)
	FailAbandoned(ctx context.Context, id uuid.UUID, code, msg string) (Execution, bool, error)

	InsertEvent(ctx context.Context, executionID uuid.UUID, typ string, data json.RawMessage) (Event, error)
	ListEvents(ctx context.Context, executionID uuid.UUID, afterID int64, limit int) ([]Event, error)

	CreateApproval(ctx context.Context, a Approval) (Approval, error)
	GetApproval(ctx context.Context, id uuid.UUID) (Approval, error)
	ListApprovals(ctx context.Context, userID uuid.UUID, status string, pg pagination.Params) ([]Approval, int64, error)
	ExecutionApprovals(ctx context.Context, executionID uuid.UUID) ([]Approval, error)
	DecideApproval(ctx context.Context, id uuid.UUID, status, comment string) (Approval, bool, error)
	ExpireApprovals(ctx context.Context, limit int) ([]Approval, error)
	RejectPendingApprovals(ctx context.Context, executionID uuid.UUID, comment string) error

	CreateMemory(ctx context.Context, m Memory) (Memory, error)
	GetMemory(ctx context.Context, id uuid.UUID) (Memory, error)
	// FindPendingMemoryByContent and FindPendingMemoryByTarget collapse
	// repeated proposals into one review item.
	FindPendingMemoryByContent(ctx context.Context, userID uuid.UUID, content string) (Memory, bool, error)
	FindPendingMemoryByTarget(ctx context.Context, userID, targetID uuid.UUID) (Memory, bool, error)
	FindMemoryByContent(ctx context.Context, userID uuid.UUID, content string) (Memory, bool, error)
	UpdateMemory(ctx context.Context, m Memory) (Memory, error)
	// UpdatePendingMemory rewrites a proposal only while it is still pending;
	// found=false means it was reviewed concurrently.
	UpdatePendingMemory(ctx context.Context, m Memory) (Memory, bool, error)
	// ApproveMemory activates a pending proposal (and drops the entry it
	// replaces); RejectMemory marks it rejected. Both report found=false when
	// the entry is missing, already reviewed or owned by another user.
	ApproveMemory(ctx context.Context, userID, id uuid.UUID) (Memory, bool, error)
	RejectMemory(ctx context.Context, userID, id uuid.UUID) (Memory, bool, error)
	DeleteMemory(ctx context.Context, userID, id uuid.UUID) error
	ListMemories(ctx context.Context, userID uuid.UUID, q string, pg pagination.Params) ([]Memory, int64, error)
	CountMemories(ctx context.Context, userID uuid.UUID) (int64, error)
	CountPendingMemories(ctx context.Context, userID uuid.UUID) (int64, error)
	SearchMemories(ctx context.Context, userID uuid.UUID, tsquery string, limit int) ([]Memory, error)
	DeleteExpiredMemories(ctx context.Context) (int64, error)
}

type PgRepository struct {
	q    *sqlcgen.Queries
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) *PgRepository {
	return &PgRepository{q: sqlcgen.New(pool), pool: pool}
}

func notFound(what string, err error) error {
	if db.IsNoRows(err) {
		return apperr.NotFound(what)
	}
	return err
}

func jsonOr(b []byte, def string) json.RawMessage {
	if len(b) == 0 {
		return json.RawMessage(def)
	}
	return json.RawMessage(b)
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("null")
	}
	return b
}

// ---- conversations ----

func toConversation(c sqlcgen.AgentConversation) Conversation {
	return Conversation{ID: c.ID, UserID: c.UserID, Title: c.Title, Summary: c.Summary, SummaryUpto: c.SummaryUpto,
		HasSummary: c.Summary != "", CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt}
}

func (r *PgRepository) CreateConversation(ctx context.Context, userID uuid.UUID, title string) (Conversation, error) {
	c, err := r.q.CreateAgentConversation(ctx, sqlcgen.CreateAgentConversationParams{UserID: userID, Title: title})
	return toConversation(c), err
}

func (r *PgRepository) GetConversation(ctx context.Context, id uuid.UUID) (Conversation, error) {
	c, err := r.q.GetAgentConversation(ctx, id)
	if err != nil {
		return Conversation{}, notFound("conversation", err)
	}
	return toConversation(c), nil
}

func (r *PgRepository) ListConversations(ctx context.Context, userID uuid.UUID, pg pagination.Params) ([]Conversation, int64, error) {
	rows, err := r.q.ListAgentConversations(ctx, sqlcgen.ListAgentConversationsParams{UserID: userID, Lim: pg.Limit(), Off: pg.Offset()})
	if err != nil {
		return nil, 0, err
	}
	total, err := r.q.CountAgentConversations(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	out := make([]Conversation, len(rows))
	for i, c := range rows {
		out[i] = toConversation(c)
	}
	return out, total, nil
}

func (r *PgRepository) TouchConversation(ctx context.Context, id uuid.UUID) error {
	return r.q.TouchAgentConversation(ctx, id)
}

func (r *PgRepository) SaveSummary(ctx context.Context, id uuid.UUID, summary string, upto int64) error {
	return r.q.UpdateAgentConversationSummary(ctx, sqlcgen.UpdateAgentConversationSummaryParams{ID: id, Summary: summary, SummaryUpto: upto})
}

func (r *PgRepository) DeleteConversation(ctx context.Context, id uuid.UUID) error {
	n, err := r.q.DeleteAgentConversation(ctx, id)
	if err != nil {
		return err
	}
	if n == 0 {
		return apperr.NotFound("conversation")
	}
	return nil
}

// ---- messages ----

func toMessage(m sqlcgen.AgentMessage) Message {
	out := Message{ID: m.ID, Seq: m.Seq, ConversationID: m.ConversationID, ExecutionID: m.ExecutionID, Role: m.Role,
		Content: m.Content, ToolCallID: m.ToolCallID, ToolName: m.ToolName, ToolError: m.ToolError, CreatedAt: m.CreatedAt}
	_ = json.Unmarshal(m.ToolCalls, &out.ToolCalls)
	_ = json.Unmarshal(m.Citations, &out.Citations)
	if out.ToolCalls == nil {
		out.ToolCalls = []ToolCallRef{}
	}
	if out.Citations == nil {
		out.Citations = []ai.Citation{}
	}
	if len(m.ProviderData) > 0 {
		out.ProviderData = json.RawMessage(m.ProviderData)
	}
	return out
}

func toMessages(rows []sqlcgen.AgentMessage) []Message {
	out := make([]Message, len(rows))
	for i, m := range rows {
		out[i] = toMessage(m)
	}
	return out
}

func messageParams(m Message) sqlcgen.InsertAgentMessageParams {
	calls := m.ToolCalls
	if calls == nil {
		calls = []ToolCallRef{}
	}
	cites := m.Citations
	if cites == nil {
		cites = []ai.Citation{}
	}
	var pd []byte
	if len(m.ProviderData) > 0 {
		pd = m.ProviderData
	}
	return sqlcgen.InsertAgentMessageParams{ConversationID: m.ConversationID, ExecutionID: m.ExecutionID, Role: m.Role,
		Content: m.Content, ToolCalls: mustJSON(calls), ToolCallID: m.ToolCallID, ToolName: m.ToolName,
		ToolError: m.ToolError, ProviderData: pd, Citations: mustJSON(cites)}
}

func (r *PgRepository) InsertMessage(ctx context.Context, m Message) (Message, error) {
	row, err := r.q.InsertAgentMessage(ctx, messageParams(m))
	if err != nil {
		return Message{}, err
	}
	return toMessage(row), nil
}

func (r *PgRepository) InsertLeased(ctx context.Context, m Message, owner string) (Message, bool, error) {
	p := messageParams(m)
	row, err := r.q.InsertAgentMessageLeased(ctx, sqlcgen.InsertAgentMessageLeasedParams{ConversationID: p.ConversationID,
		ExecutionID: p.ExecutionID, Role: p.Role, Content: p.Content, ToolCalls: p.ToolCalls, ToolCallID: p.ToolCallID,
		ToolName: p.ToolName, ToolError: p.ToolError, ProviderData: p.ProviderData, Citations: p.Citations, Owner: owner})
	if db.IsUnique(err) && m.ExecutionID != nil && m.ToolCallID != "" {
		// The result was already stored (a retry or a very slow previous
		// write): return the stored row so the loop stays consistent.
		existing, gerr := r.q.GetAgentToolResult(ctx, sqlcgen.GetAgentToolResultParams{ExecutionID: m.ExecutionID, ToolCallID: m.ToolCallID})
		if gerr == nil {
			return toMessage(existing), false, nil
		}
	}
	if db.IsNoRows(err) {
		return Message{}, false, errLeaseLost
	}
	if err != nil {
		return Message{}, false, err
	}
	return toMessage(row), true, nil
}

func (r *PgRepository) ListMessages(ctx context.Context, conversationID uuid.UUID, limit int) ([]Message, error) {
	rows, err := r.q.ListAgentMessages(ctx, sqlcgen.ListAgentMessagesParams{ConversationID: conversationID, Lim: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := toMessages(rows)
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

func (r *PgRepository) ContextMessages(ctx context.Context, conversationID uuid.UUID, afterSeq int64, executionID uuid.UUID) ([]Message, error) {
	rows, err := r.q.ListAgentContextMessages(ctx, sqlcgen.ListAgentContextMessagesParams{ConversationID: conversationID,
		AfterSeq: afterSeq, ExecutionID: executionID})
	if err != nil {
		return nil, err
	}
	return toMessages(rows), nil
}

func (r *PgRepository) ExecutionMessages(ctx context.Context, executionID uuid.UUID) ([]Message, error) {
	rows, err := r.q.ListAgentExecutionMessages(ctx, &executionID)
	if err != nil {
		return nil, err
	}
	return toMessages(rows), nil
}

// ---- executions ----

func toExecution(e sqlcgen.AgentExecution) Execution {
	out := Execution{ID: e.ID, ConversationID: e.ConversationID, UserID: e.UserID, Status: e.Status, Mode: e.Mode,
		Input: e.Input, CurrentStep: e.CurrentStep, FinishReason: e.FinishReason, InputTokens: e.InputTokens,
		OutputTokens: e.OutputTokens, CostUSD: e.CostUsd, Model: e.Model, ErrorCode: e.ErrorCode, Error: e.Error,
		Attempts: int(e.Attempts), CancelRequested: e.CancelRequested, LeaseOwner: e.LeaseOwner, LeaseUntil: e.LeaseUntil,
		RequestID: e.RequestID, DurationMS: e.DurationMs, StartedAt: e.StartedAt, CompletedAt: e.CompletedAt,
		CreatedAt: e.CreatedAt, UpdatedAt: e.UpdatedAt}
	_ = json.Unmarshal(e.Options, &out.Options)
	_ = json.Unmarshal(e.Checkpoint, &out.Checkpoint)
	if len(e.Plan) > 0 && string(e.Plan) != "null" {
		var p Plan
		if json.Unmarshal(e.Plan, &p) == nil {
			out.Plan = &p
		}
	}
	out.Iteration, out.ToolCallCount = out.Checkpoint.Iteration, out.Checkpoint.ToolCalls
	return out
}

func (r *PgRepository) CreateExecution(ctx context.Context, e Execution) (Execution, error) {
	var execution Execution
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		// Serialize execution creation against changing Google calendar aliases.
		if _, err := q.LockUserCalendarSettings(ctx, e.UserID); err != nil {
			return err
		}
		row, err := q.CreateAgentExecution(ctx, sqlcgen.CreateAgentExecutionParams{ConversationID: e.ConversationID, UserID: e.UserID, Mode: e.Mode, Input: e.Input, Options: mustJSON(e.Options), RequestID: e.RequestID})
		if err != nil {
			if db.IsUnique(err) {
				return errActiveExecution
			}
			return err
		}
		execution = toExecution(row)
		return nil
	})
	return execution, err
}

func (r *PgRepository) GetExecution(ctx context.Context, id uuid.UUID) (Execution, error) {
	row, err := r.q.GetAgentExecution(ctx, id)
	if err != nil {
		return Execution{}, notFound("execution", err)
	}
	return toExecution(row), nil
}

func (r *PgRepository) ListExecutions(ctx context.Context, conversationID uuid.UUID, limit int) ([]Execution, error) {
	rows, err := r.q.ListAgentExecutionsByConversation(ctx, sqlcgen.ListAgentExecutionsByConversationParams{
		ConversationID: conversationID, Lim: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]Execution, len(rows))
	for i, e := range rows {
		out[i] = toExecution(e)
	}
	return out, nil
}

func (r *PgRepository) CountActive(ctx context.Context, userID uuid.UUID) (int64, error) {
	return r.q.CountActiveAgentExecutions(ctx, userID)
}

func (r *PgRepository) AcquireLease(ctx context.Context, id uuid.UUID, owner string, ttl time.Duration) (Execution, error) {
	row, err := r.q.AcquireAgentExecutionLease(ctx, sqlcgen.AcquireAgentExecutionLeaseParams{ID: id, Owner: owner, TtlSeconds: ttl.Seconds()})
	if db.IsNoRows(err) {
		return Execution{}, errNotAcquired
	}
	if err != nil {
		return Execution{}, err
	}
	return toExecution(row), nil
}

func (r *PgRepository) RenewLease(ctx context.Context, id uuid.UUID, owner string, ttl time.Duration) (bool, error) {
	cancel, err := r.q.RenewAgentExecutionLease(ctx, sqlcgen.RenewAgentExecutionLeaseParams{ID: id, Owner: owner, TtlSeconds: ttl.Seconds()})
	if db.IsNoRows(err) {
		return false, errLeaseLost
	}
	return cancel, err
}

func (r *PgRepository) SaveExecution(ctx context.Context, e Execution, owner string, mode SaveMode) error {
	var plan []byte
	if e.Plan != nil {
		plan = mustJSON(e.Plan)
	}
	n, err := r.q.SaveAgentExecution(ctx, sqlcgen.SaveAgentExecutionParams{ID: e.ID, Owner: owner, Status: e.Status,
		Mode: e.Mode, CurrentStep: e.CurrentStep, Plan: plan, Checkpoint: mustJSON(e.Checkpoint),
		FinishReason: e.FinishReason, InputTokens: e.InputTokens, OutputTokens: e.OutputTokens, CostUsd: e.CostUSD,
		Model: e.Model, ErrorCode: e.ErrorCode, Error: e.Error, DurationMs: e.DurationMS, CompletedAt: e.CompletedAt,
		Release: bool(mode)})
	if err != nil {
		return err
	}
	if n == 0 {
		return errLeaseLost
	}
	return nil
}

func optional(row sqlcgen.AgentExecution, err error) (Execution, bool, error) {
	if db.IsNoRows(err) {
		return Execution{}, false, nil
	}
	if err != nil {
		return Execution{}, false, err
	}
	return toExecution(row), true, nil
}

func (r *PgRepository) RequestCancel(ctx context.Context, id uuid.UUID) (Execution, bool, error) {
	return optional(r.q.RequestAgentExecutionCancel(ctx, id))
}

func (r *PgRepository) CancelIdle(ctx context.Context, id uuid.UUID) (Execution, bool, error) {
	return optional(r.q.CancelIdleAgentExecution(ctx, id))
}

func (r *PgRepository) ResumeParked(ctx context.Context, id uuid.UUID) (Execution, bool, error) {
	return optional(r.q.ResumeParkedAgentExecution(ctx, id))
}

func (r *PgRepository) ListStale(ctx context.Context, grace time.Duration, limit int) ([]Execution, error) {
	rows, err := r.q.ListStaleAgentExecutions(ctx, sqlcgen.ListStaleAgentExecutionsParams{GraceSeconds: grace.Seconds(), Lim: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]Execution, len(rows))
	for i, e := range rows {
		out[i] = toExecution(e)
	}
	return out, nil
}

func (r *PgRepository) FailAbandoned(ctx context.Context, id uuid.UUID, code, msg string) (Execution, bool, error) {
	return optional(r.q.FailAbandonedAgentExecution(ctx, sqlcgen.FailAbandonedAgentExecutionParams{ID: id, ErrorCode: code, Error: msg}))
}

// ---- events ----

func toEvent(e sqlcgen.AgentEvent) Event {
	return Event{ID: e.ID, ExecutionID: e.ExecutionID, Type: e.Type, Data: jsonOr(e.Data, "{}"), CreatedAt: e.CreatedAt}
}

func (r *PgRepository) InsertEvent(ctx context.Context, executionID uuid.UUID, typ string, data json.RawMessage) (Event, error) {
	row, err := r.q.InsertAgentEvent(ctx, sqlcgen.InsertAgentEventParams{ExecutionID: executionID, Type: typ, Data: data})
	if err != nil {
		return Event{}, err
	}
	return toEvent(row), nil
}

func (r *PgRepository) ListEvents(ctx context.Context, executionID uuid.UUID, afterID int64, limit int) ([]Event, error) {
	rows, err := r.q.ListAgentEvents(ctx, sqlcgen.ListAgentEventsParams{ExecutionID: executionID, AfterID: afterID, Lim: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]Event, len(rows))
	for i, e := range rows {
		out[i] = toEvent(e)
	}
	return out, nil
}

// ---- approvals ----

func toApproval(a sqlcgen.AgentApproval) Approval {
	return Approval{ID: a.ID, ExecutionID: a.ExecutionID, UserID: a.UserID, ToolCallID: a.ToolCallID, ToolName: a.ToolName,
		Arguments: jsonOr(a.Arguments, "{}"), ArgsHash: a.ArgsHash, Reason: a.Reason, Status: a.Status, Comment: a.Comment,
		CreatedAt: a.CreatedAt, DecidedAt: a.DecidedAt, ExpiresAt: a.ExpiresAt}
}

func toApprovals(rows []sqlcgen.AgentApproval) []Approval {
	out := make([]Approval, len(rows))
	for i, a := range rows {
		out[i] = toApproval(a)
	}
	return out
}

func (r *PgRepository) CreateApproval(ctx context.Context, a Approval) (Approval, error) {
	row, err := r.q.CreateAgentApproval(ctx, sqlcgen.CreateAgentApprovalParams{ExecutionID: a.ExecutionID, UserID: a.UserID,
		ToolCallID: a.ToolCallID, ToolName: a.ToolName, Arguments: a.Arguments, ArgsHash: a.ArgsHash, Reason: a.Reason,
		ExpiresAt: a.ExpiresAt})
	if err != nil {
		return Approval{}, err
	}
	return toApproval(row), nil
}

func (r *PgRepository) GetApproval(ctx context.Context, id uuid.UUID) (Approval, error) {
	row, err := r.q.GetAgentApproval(ctx, id)
	if err != nil {
		return Approval{}, notFound("approval", err)
	}
	return toApproval(row), nil
}

func (r *PgRepository) ListApprovals(ctx context.Context, userID uuid.UUID, status string, pg pagination.Params) ([]Approval, int64, error) {
	rows, err := r.q.ListAgentApprovals(ctx, sqlcgen.ListAgentApprovalsParams{UserID: userID, Status: status, Lim: pg.Limit(), Off: pg.Offset()})
	if err != nil {
		return nil, 0, err
	}
	total, err := r.q.CountAgentApprovals(ctx, sqlcgen.CountAgentApprovalsParams{UserID: userID, Status: status})
	if err != nil {
		return nil, 0, err
	}
	return toApprovals(rows), total, nil
}

func (r *PgRepository) ExecutionApprovals(ctx context.Context, executionID uuid.UUID) ([]Approval, error) {
	rows, err := r.q.ListAgentApprovalsByExecution(ctx, executionID)
	if err != nil {
		return nil, err
	}
	return toApprovals(rows), nil
}

func (r *PgRepository) DecideApproval(ctx context.Context, id uuid.UUID, status, comment string) (Approval, bool, error) {
	row, err := r.q.DecideAgentApproval(ctx, sqlcgen.DecideAgentApprovalParams{ID: id, Status: status, Comment: comment})
	if db.IsNoRows(err) {
		return Approval{}, false, nil
	}
	if err != nil {
		return Approval{}, false, err
	}
	return toApproval(row), true, nil
}

func (r *PgRepository) ExpireApprovals(ctx context.Context, limit int) ([]Approval, error) {
	rows, err := r.q.ExpireAgentApprovals(ctx, int32(limit))
	if err != nil {
		return nil, err
	}
	return toApprovals(rows), nil
}

func (r *PgRepository) RejectPendingApprovals(ctx context.Context, executionID uuid.UUID, comment string) error {
	return r.q.RejectPendingAgentApprovals(ctx, sqlcgen.RejectPendingAgentApprovalsParams{ExecutionID: executionID, Comment: comment})
}

// ---- memory ----

func memoryFrom(row sqlcgen.AgentMemory) Memory {
	return Memory{ID: row.ID, UserID: row.UserID, Kind: row.Kind, Content: row.Content, SourceExecutionID: row.SourceExecutionID,
		ExpiresAt: row.ExpiresAt, Origin: row.Origin, Status: row.Status, ReplacesID: row.ReplacesID,
		ReviewedAt: row.ReviewedAt, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
}

func (r *PgRepository) CreateMemory(ctx context.Context, m Memory) (Memory, error) {
	if m.Origin == "" {
		m.Origin = MemoryOriginAgent
	}
	if m.Status == "" {
		m.Status = MemoryPending
	}
	row, err := r.q.CreateAgentMemory(ctx, sqlcgen.CreateAgentMemoryParams{UserID: m.UserID, Kind: m.Kind, Content: m.Content,
		SourceExecutionID: m.SourceExecutionID, ExpiresAt: m.ExpiresAt, Origin: m.Origin, Status: m.Status, ReplacesID: m.ReplacesID})
	if db.IsUnique(err) && m.Status == MemoryPending {
		// A concurrent proposal of the same text won the race: the review
		// queue keeps one item, so return the stored one. A rewrite is not
		// interchangeable with a standalone proposal, though: folding it in
		// would apply the edit to a different entry on approval.
		existing, ok, ferr := r.FindPendingMemoryByContent(ctx, m.UserID, m.Content)
		if ferr != nil {
			return Memory{}, ferr
		}
		if ok {
			if m.ReplacesID != nil && (existing.ReplacesID == nil || *existing.ReplacesID != *m.ReplacesID) {
				return Memory{}, ErrPendingDuplicate
			}
			return existing, nil
		}
		// The colliding row is expired or invisible, so it cannot be returned
		// (and Cleanup will remove it): report the conflict instead of a 500.
		return Memory{}, ErrPendingDuplicate
	}
	if err != nil {
		return Memory{}, err
	}
	return memoryFrom(row), nil
}

func (r *PgRepository) GetMemory(ctx context.Context, id uuid.UUID) (Memory, error) {
	row, err := r.q.GetAgentMemory(ctx, id)
	if err != nil {
		return Memory{}, notFound("memory", err)
	}
	return memoryFrom(row), nil
}

func (r *PgRepository) FindMemoryByContent(ctx context.Context, userID uuid.UUID, content string) (Memory, bool, error) {
	row, err := r.q.FindAgentMemoryByContent(ctx, sqlcgen.FindAgentMemoryByContentParams{UserID: userID, Content: content})
	if db.IsNoRows(err) {
		return Memory{}, false, nil
	}
	if err != nil {
		return Memory{}, false, err
	}
	return memoryFrom(row), true, nil
}

func (r *PgRepository) FindPendingMemoryByContent(ctx context.Context, userID uuid.UUID, content string) (Memory, bool, error) {
	row, err := r.q.FindPendingAgentMemoryByContent(ctx, sqlcgen.FindPendingAgentMemoryByContentParams{UserID: userID, Content: content})
	if db.IsNoRows(err) {
		return Memory{}, false, nil
	}
	if err != nil {
		return Memory{}, false, err
	}
	return memoryFrom(row), true, nil
}

func (r *PgRepository) FindPendingMemoryByTarget(ctx context.Context, userID, targetID uuid.UUID) (Memory, bool, error) {
	row, err := r.q.FindPendingAgentMemoryByTarget(ctx, sqlcgen.FindPendingAgentMemoryByTargetParams{UserID: userID, ReplacesID: &targetID})
	if db.IsNoRows(err) {
		return Memory{}, false, nil
	}
	if err != nil {
		return Memory{}, false, err
	}
	return memoryFrom(row), true, nil
}

func (r *PgRepository) UpdateMemory(ctx context.Context, m Memory) (Memory, error) {
	row, err := r.q.UpdateAgentMemory(ctx, sqlcgen.UpdateAgentMemoryParams{ID: m.ID, Kind: m.Kind, Content: m.Content, ExpiresAt: m.ExpiresAt})
	if err != nil {
		return Memory{}, notFound("memory", err)
	}
	return memoryFrom(row), nil
}

func (r *PgRepository) UpdatePendingMemory(ctx context.Context, m Memory) (Memory, bool, error) {
	row, err := r.q.UpdatePendingAgentMemory(ctx, sqlcgen.UpdatePendingAgentMemoryParams{ID: m.ID, Kind: m.Kind, Content: m.Content, ExpiresAt: m.ExpiresAt})
	if db.IsNoRows(err) {
		return Memory{}, false, nil
	}
	if db.IsUnique(err) {
		// The new text is already a pending review item; renaming this one to
		// match it would merge two different entries behind the user's back.
		return Memory{}, false, ErrPendingDuplicate
	}
	if err != nil {
		return Memory{}, false, err
	}
	return memoryFrom(row), true, nil
}

func (r *PgRepository) ApproveMemory(ctx context.Context, userID, id uuid.UUID) (Memory, bool, error) {
	row, err := r.q.ApproveAgentMemory(ctx, sqlcgen.ApproveAgentMemoryParams{ID: id, UserID: userID})
	if db.IsNoRows(err) {
		return Memory{}, false, nil
	}
	if err != nil {
		return Memory{}, false, err
	}
	return Memory{ID: row.ID, UserID: row.UserID, Kind: row.Kind, Content: row.Content,
		SourceExecutionID: row.SourceExecutionID, ExpiresAt: row.ExpiresAt, Origin: row.Origin, Status: row.Status,
		// The CTE returns the value captured before the superseded row was
		// deleted; the FK has already nulled it in storage.
		ReplacesID: nil, ReviewedAt: row.ReviewedAt, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}, true, nil
}

func (r *PgRepository) RejectMemory(ctx context.Context, userID, id uuid.UUID) (Memory, bool, error) {
	row, err := r.q.RejectAgentMemory(ctx, sqlcgen.RejectAgentMemoryParams{ID: id, UserID: userID})
	if db.IsNoRows(err) {
		return Memory{}, false, nil
	}
	if err != nil {
		return Memory{}, false, err
	}
	return memoryFrom(row), true, nil
}

func (r *PgRepository) DeleteMemory(ctx context.Context, userID, id uuid.UUID) error {
	n, err := r.q.DeleteAgentMemory(ctx, sqlcgen.DeleteAgentMemoryParams{UserID: userID, ID: id})
	if err != nil {
		return err
	}
	if n == 0 {
		return apperr.NotFound("memory")
	}
	return nil
}

func (r *PgRepository) ListMemories(ctx context.Context, userID uuid.UUID, q string, pg pagination.Params) ([]Memory, int64, error) {
	rows, err := r.q.ListAgentMemories(ctx, sqlcgen.ListAgentMemoriesParams{UserID: userID, Q: q, Lim: pg.Limit(), Off: pg.Offset()})
	if err != nil {
		return nil, 0, err
	}
	total, err := r.q.CountLiveAgentMemories(ctx, sqlcgen.CountLiveAgentMemoriesParams{UserID: userID, Q: q})
	if err != nil {
		return nil, 0, err
	}
	out := make([]Memory, len(rows))
	for i, m := range rows {
		out[i] = memoryFrom(m)
	}
	return out, total, nil
}

func (r *PgRepository) CountPendingMemories(ctx context.Context, userID uuid.UUID) (int64, error) {
	return r.q.CountPendingAgentMemories(ctx, userID)
}

func (r *PgRepository) CountMemories(ctx context.Context, userID uuid.UUID) (int64, error) {
	return r.q.CountActiveAgentMemories(ctx, sqlcgen.CountActiveAgentMemoriesParams{UserID: userID})
}

func (r *PgRepository) SearchMemories(ctx context.Context, userID uuid.UUID, tsquery string, limit int) ([]Memory, error) {
	rows, err := r.q.SearchAgentMemories(ctx, sqlcgen.SearchAgentMemoriesParams{UserID: userID, Tsq: tsquery, Lim: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]Memory, len(rows))
	for i, m := range rows {
		out[i] = memoryFrom(m)
	}
	return out, nil
}

func (r *PgRepository) DeleteExpiredMemories(ctx context.Context) (int64, error) {
	return r.q.DeleteExpiredAgentMemories(ctx)
}

func (r *PgRepository) ResetMemory(ctx context.Context, user uuid.UUID) error {
	return r.q.ResetMemory(ctx, user)
}
