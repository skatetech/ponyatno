// Package agent is the single universal AI agent: one runtime whose
// behaviour (prompt, instructions, tools, limits, approval rules) comes from
// configuration. It reuses the AI service for model calls, the shared tool
// registry (local + MCP tools), RAG for documents and Postgres as the source
// of truth for conversations, executions, events, approvals and memory.
//
// Components (one file each): handler/routes (controller), runtime (reasoning
// loop), planner, registry + executor (tools), context (context manager),
// memory, manager (execution manager), policy, approval, formatter.
package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"boilerplate/internal/modules/ai"
	"boilerplate/internal/shared/perm"
)

const (
	PermUse = "agent:use"
	// PermRAGRead is owned by the rag module; the agent checks it before
	// retrieving documents on the user's behalf.
	PermRAGRead = "rag:read"

	maxInputChars = 32000
)

var Permissions = []perm.Def{
	{Name: PermUse, Description: "Use the AI agent: conversations, executions, approvals and memory", DefaultRoles: perm.ForUser},
}

// Execution statuses.
const (
	StatusPending            = "PENDING"
	StatusRunning            = "RUNNING"
	StatusWaitingForTool     = "WAITING_FOR_TOOL"
	StatusWaitingForApproval = "WAITING_FOR_APPROVAL"
	StatusCompleted          = "COMPLETED"
	StatusFailed             = "FAILED"
	StatusCancelled          = "CANCELLED"
	StatusTimeout            = "TIMEOUT"
)

// IsTerminal reports whether an execution can no longer change.
func IsTerminal(status string) bool {
	switch status {
	case StatusCompleted, StatusFailed, StatusCancelled, StatusTimeout:
		return true
	}
	return false
}

// Modes.
const (
	ModeAuto     = "auto"
	ModeDirect   = "direct"
	ModePlanning = "planning"
)

const (
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
)

type Conversation struct {
	ID          uuid.UUID `json:"id"`
	UserID      uuid.UUID `json:"user_id"`
	Title       string    `json:"title"`
	Summary     string    `json:"-"`
	SummaryUpto int64     `json:"-"`
	HasSummary  bool      `json:"has_summary"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type ToolCallRef struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type Message struct {
	ID             uuid.UUID     `json:"id"`
	Seq            int64         `json:"seq"`
	ConversationID uuid.UUID     `json:"conversation_id"`
	ExecutionID    *uuid.UUID    `json:"execution_id"`
	Role           string        `json:"role"`
	Content        string        `json:"content"`
	ToolCalls      []ToolCallRef `json:"tool_calls"`
	ToolCallID     string        `json:"tool_call_id,omitempty"`
	ToolName       string        `json:"tool_name,omitempty"`
	ToolError      bool          `json:"tool_error,omitempty"`
	Citations      []ai.Citation `json:"citations"`
	CreatedAt      time.Time     `json:"created_at"`
	// ProviderData is the provider's own copy of an assistant turn (thinking
	// blocks); replayed to the model, never shown to clients.
	ProviderData json.RawMessage `json:"-"`
}

// Options are the per-request knobs stored with the execution.
type Options struct {
	UseRAG     bool   `json:"use_rag"`
	Collection string `json:"collection,omitempty"`
}

type PlanStep struct {
	Title string `json:"title"`
}

type Plan struct {
	Goal  string     `json:"goal"`
	Steps []PlanStep `json:"steps"`
}

// Fragment is a RAG fragment kept in working memory with its full text (the
// public Citation hides the text).
type Fragment struct {
	Citation ai.Citation `json:"citation"`
	Content  string      `json:"content"`
}

// Checkpoint is the working memory of one execution: the state of the loop
// that is not already in agent_messages. It is saved after every step, so an
// execution can resume after a crash or an approval.
type Checkpoint struct {
	Prepared   bool           `json:"prepared"`
	Iteration  int            `json:"iteration"`
	ToolCalls  int            `json:"tool_calls"`
	ToolErrors int            `json:"tool_errors"`
	CallCounts map[string]int `json:"call_counts,omitempty"`
	// Calls tracks each tool call of the execution by id.
	Calls map[string]*CallState `json:"calls,omitempty"`
	// StopReason, once set, makes the next model call the last one: no tools,
	// answer with what is known (limits, loops, too many errors).
	StopReason   string `json:"stop_reason,omitempty"`
	StopNotified bool   `json:"stop_notified,omitempty"`
	// Recoveries counts resumptions after the process running it died.
	Recoveries int           `json:"recoveries,omitempty"`
	ActiveMS   int64         `json:"active_ms"`
	RAG        []Fragment    `json:"rag,omitempty"`
	Memories   []Memory      `json:"memories,omitempty"`
	Citations  []ai.Citation `json:"citations,omitempty"`
	// Results are short notes of finished tool calls (intermediate results).
	Results []StepResult `json:"results,omitempty"`
}

// CallState is the progress of one tool call across crashes and approvals.
type CallState struct {
	Guarded   bool `json:"guarded,omitempty"`   // counted by the loop/limit guards
	Announced bool `json:"announced,omitempty"` // tool_call event emitted
	// Started: execution began. After a crash such a call is reported as
	// interrupted instead of being run twice (tools may not be idempotent).
	Started bool `json:"started,omitempty"`
}

type StepResult struct {
	Tool    string `json:"tool"`
	OK      bool   `json:"ok"`
	Summary string `json:"summary"`
}

type Execution struct {
	ID              uuid.UUID  `json:"id"`
	ConversationID  uuid.UUID  `json:"conversation_id"`
	UserID          uuid.UUID  `json:"user_id"`
	Status          string     `json:"status"`
	Mode            string     `json:"mode"`
	Input           string     `json:"input"`
	Options         Options    `json:"options"`
	CurrentStep     string     `json:"current_step"`
	Plan            *Plan      `json:"plan"`
	Checkpoint      Checkpoint `json:"-"`
	Iteration       int        `json:"iteration"`
	ToolCallCount   int        `json:"tool_call_count"`
	FinishReason    string     `json:"finish_reason"`
	InputTokens     int64      `json:"input_tokens"`
	OutputTokens    int64      `json:"output_tokens"`
	CostUSD         float64    `json:"cost_usd"`
	Model           string     `json:"model"`
	ErrorCode       string     `json:"error_code"`
	Error           string     `json:"error"`
	Attempts        int        `json:"attempts"`
	CancelRequested bool       `json:"cancel_requested"`
	LeaseOwner      string     `json:"-"`
	LeaseUntil      *time.Time `json:"-"`
	RequestID       string     `json:"request_id"`
	DurationMS      int64      `json:"duration_ms"`
	StartedAt       *time.Time `json:"started_at"`
	CompletedAt     *time.Time `json:"completed_at"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// TotalTokens is what the per-execution token budget counts.
func (e *Execution) TotalTokens() int64 { return e.InputTokens + e.OutputTokens }

// Event is one persisted step of an execution (ID > 0) or an ephemeral
// streaming fragment (ID == 0, never stored).
type Event struct {
	ID          int64           `json:"id"`
	ExecutionID uuid.UUID       `json:"execution_id"`
	Type        string          `json:"type"`
	Data        json.RawMessage `json:"data"`
	CreatedAt   time.Time       `json:"created_at"`
}

// Event types (SSE event names and agent_events.type).
const (
	EventStatus           = "status"            // {status, current_step}
	EventPlan             = "plan"              // Plan
	EventDelta            = "delta"             // {text}           ephemeral
	EventMessage          = "message"           // Message (assistant turn)
	EventToolCall         = "tool_call"         // {id, name, arguments, source}
	EventToolResult       = "tool_result"       // {id, name, content, is_error, duration_ms}
	EventCitations        = "citations"         // {items}
	EventMemory           = "memory"            // {action, memory}
	EventApprovalRequired = "approval_required" // Approval
	EventApprovalResolved = "approval_resolved" // Approval
	EventRetry            = "retry"             // {scope, attempt, error}
	EventLimit            = "limit"             // {reason}
	EventUsage            = "usage"             // {input_tokens, output_tokens, cost_usd, model}
	EventError            = "error"             // {code, message} the execution failed
	EventWarning          = "warning"           // {code, message} a non-fatal integration problem
	EventPaused           = "paused"            // {status} execution parked for approval
	EventDone             = "done"              // {status, finish_reason}
)

type Approval struct {
	ID          uuid.UUID       `json:"id"`
	ExecutionID uuid.UUID       `json:"execution_id"`
	UserID      uuid.UUID       `json:"user_id"`
	ToolCallID  string          `json:"tool_call_id"`
	ToolName    string          `json:"tool_name"`
	Arguments   json.RawMessage `json:"arguments"`
	ArgsHash    string          `json:"args_hash"`
	Reason      string          `json:"reason"`
	Status      string          `json:"status"`
	Comment     string          `json:"comment"`
	CreatedAt   time.Time       `json:"created_at"`
	DecidedAt   *time.Time      `json:"decided_at"`
	ExpiresAt   time.Time       `json:"expires_at"`
}

const (
	ApprovalPending  = "pending"
	ApprovalApproved = "approved"
	ApprovalRejected = "rejected"
	ApprovalExpired  = "expired"
)

const (
	MemoryOriginUser  = "user"
	MemoryOriginAgent = "agent"

	MemoryPending  = "pending"
	MemoryActive   = "active"
	MemoryRejected = "rejected"
)

type Memory struct {
	ID                uuid.UUID  `json:"id"`
	UserID            uuid.UUID  `json:"user_id"`
	Kind              string     `json:"kind"`
	Content           string     `json:"content"`
	SourceExecutionID *uuid.UUID `json:"source_execution_id"`
	ExpiresAt         *time.Time `json:"expires_at"`
	// Origin is who produced the entry; content written by the agent is only
	// replayed into prompts after the user approves it (Status active).
	Origin     string     `json:"origin"`
	Status     string     `json:"status"`
	ReplacesID *uuid.UUID `json:"replaces_id,omitempty"`
	ReviewedAt *time.Time `json:"reviewed_at"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

var memoryKinds = map[string]bool{"fact": true, "preference": true, "context": true}

// ---- requests ----

type ChatRequest struct {
	ConversationID *uuid.UUID `json:"conversation_id"`
	Message        string     `json:"message"`
	Mode           string     `json:"mode"`
	UseRAG         *bool      `json:"use_rag"`
	Collection     string     `json:"collection"`
}

func (r *ChatRequest) Validate() map[string]string {
	errs := map[string]string{}
	r.Message = strings.TrimSpace(r.Message)
	if r.Message == "" {
		errs["message"] = "must not be empty"
	} else if utf8.RuneCountInString(r.Message) > maxInputChars {
		errs["message"] = fmt.Sprintf("must be at most %d characters", maxInputChars)
	}
	switch r.Mode {
	case "", ModeAuto, ModeDirect, ModePlanning:
	default:
		errs["mode"] = "must be auto, direct or planning"
	}
	if len(r.Collection) > 64 {
		errs["collection"] = "must be at most 64 characters"
	}
	return errs
}

type CreateConversationRequest struct {
	Title string `json:"title"`
}

func (r *CreateConversationRequest) Validate() map[string]string {
	r.Title = strings.TrimSpace(r.Title)
	if utf8.RuneCountInString(r.Title) > 200 {
		return map[string]string{"title": "must be at most 200 characters"}
	}
	return nil
}

// DecisionRequest approves or rejects an action. ArgsHash must be the hash
// the client was shown: it proves the user saw exactly these arguments.
type DecisionRequest struct {
	ArgsHash string `json:"args_hash"`
	Comment  string `json:"comment"`
}

func (r *DecisionRequest) Validate() map[string]string {
	errs := map[string]string{}
	if len(r.ArgsHash) != 64 {
		errs["args_hash"] = "must be the 64-character hash of the arguments shown to the user"
	}
	if utf8.RuneCountInString(r.Comment) > 1000 {
		errs["comment"] = "must be at most 1000 characters"
	}
	return errs
}

// ---- responses ----

// ToolTrace pairs a tool call with its result for clients.
type ToolTrace struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
	Content   string          `json:"content"`
	IsError   bool            `json:"is_error"`
	Done      bool            `json:"done"`
}

type ChatResponse struct {
	ConversationID uuid.UUID     `json:"conversation_id"`
	Execution      Execution     `json:"execution"`
	Message        *Message      `json:"message"`
	ToolCalls      []ToolTrace   `json:"tool_calls"`
	Citations      []ai.Citation `json:"citations"`
	Approvals      []Approval    `json:"approvals"`
}

type ConversationDetail struct {
	Conversation Conversation `json:"conversation"`
	Messages     []Message    `json:"messages"`
	Executions   []Execution  `json:"executions"`
	Approvals    []Approval   `json:"approvals"`
}

type ToolView struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Source      string          `json:"source"`
	Permission  string          `json:"permission"`
	Policy      string          `json:"policy"` // allow | approve
	TimeoutMS   int64           `json:"timeout_ms"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type ConfigView struct {
	Name          string     `json:"name"`
	Description   string     `json:"description"`
	DefaultMode   string     `json:"default_mode"`
	Instructions  []string   `json:"instructions"`
	Limits        Limits     `json:"limits"`
	Model         string     `json:"model"`
	Provider      string     `json:"provider"`
	RAGAvailable  bool       `json:"rag_available"`
	RAGDefault    bool       `json:"rag_default"`
	MemoryEnabled bool       `json:"memory_enabled"`
	Tools         []ToolView `json:"tools"`
}
