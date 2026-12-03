package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"boilerplate/internal/modules/ai"
	"boilerplate/internal/modules/audit"
	"boilerplate/internal/platform/metrics"
	"boilerplate/internal/platform/pubsub"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
	"boilerplate/internal/shared/reqctx"
	"boilerplate/internal/shared/tools"
)

var errActiveExecution = apperr.Conflict("agent_execution_in_progress",
	"this conversation already has a running execution; wait for it, answer its approval or cancel it")

// Deps are the existing services the agent is built on.
type Deps struct {
	Repo    Repository
	Model   Model
	Tools   *tools.Registry // shared registry: local tools + MCP tools
	RAG     ai.Retriever    // nil when RAG is disabled
	PubSub  pubsub.PubSub
	Perms   PermissionLoader
	Audit   audit.Recorder
	Metrics *metrics.Metrics
	Config  Config
	// MaxConcurrent bounds executions running in one process.
	MaxConcurrent int
}

// Service is the agent controller's application layer: it validates
// requests, enforces ownership and hands executions to the manager.
type Service struct {
	repo    Repository
	model   Model
	reg     *Registry
	policy  *Policy
	mem     *MemoryManager
	events  *EventBus
	mgr     *Manager
	rt      *Runtime
	rag     ai.Retriever
	audit   audit.Recorder
	cfg     Config
	Waiting time.Duration // how long POST /agent/chat waits for the result
}

func NewService(d Deps) *Service {
	reg := NewRegistry(d.Tools)
	mem := NewMemoryManager(d.Repo, d.Config.Memory, d.Audit)
	registerBuiltins(reg, mem, d.RAG, d.Config)
	events := NewEventBus(d.Repo, d.PubSub)
	policy := NewPolicy(d.Config)
	rt := &Runtime{repo: d.Repo, model: d.Model, reg: reg, exec: NewExecutor(reg, d.Config.Limits.ToolResultMaxChars, d.Metrics),
		policy: policy, ctxm: NewContextManager(d.Repo, d.Model, d.Config), planner: NewPlanner(d.Model), mem: mem,
		rag: d.RAG, events: events, audit: d.Audit, cfg: d.Config, m: d.Metrics}
	mgr := NewManager(d.Repo, rt, events, d.PubSub, d.Perms, d.Config, d.MaxConcurrent)
	return &Service{repo: d.Repo, model: d.Model, reg: reg, policy: policy, mem: mem, events: events, mgr: mgr, rt: rt,
		rag: d.RAG, audit: d.Audit, cfg: d.Config, Waiting: d.Config.Limits.ExecutionTimeout() + 10*time.Second}
}

// Registry exposes the agent tool registry so the application can add
// business-specific built-in tools.
func (s *Service) Registry() *Registry { return s.reg }
func (s *Service) Manager() *Manager   { return s.mgr }
func (s *Service) Events() *EventBus   { return s.events }

// Run keeps recovery and memory cleanup going (every process).
func (s *Service) Run(ctx context.Context) {
	s.mgr.Run(ctx, func(ctx context.Context) {
		n, err := s.mem.Cleanup(ctx)
		switch {
		case err != nil:
			slog.Warn("agent: memory cleanup failed", "error", err.Error())
		case n > 0:
			slog.Info("agent: expired memories removed", "count", n)
		}
	})
}

// ---- chat ----

func titleFrom(msg string) string {
	msg = strings.Join(strings.Fields(msg), " ")
	if utf8.RuneCountInString(msg) <= 80 {
		return msg
	}
	return string([]rune(msg)[:80]) + "…"
}

// Chat validates the request, records the user turn and starts an
// execution. It returns as soon as the execution is queued.
func (s *Service) Chat(ctx context.Context, p *reqctx.Principal, req ChatRequest) (Execution, error) {
	return s.start(ctx, p, req, nil)
}

// RequestTool routes deterministic commands through the same approval, lease and
// recovery machinery as model tool calls, without asking the model to pick a tool.
func (s *Service) RequestTool(ctx context.Context, p *reqctx.Principal, req ChatRequest, name string, args json.RawMessage) (Execution, error) {
	t, ok := s.reg.Get(name)
	if !ok || !s.policy.Visible(name) {
		return Execution{}, apperr.NotFound("tool")
	}
	if t.Permission != "" && !p.Can(t.Permission) {
		return Execution{}, apperr.MissingPermission(t.Permission)
	}
	if s.policy.Decide(name).Action != ActionApprove {
		return Execution{}, apperr.BadRequest("tool does not require confirmation")
	}
	validated, err := s.rt.exec.Validate(t, args)
	if err != nil {
		return Execution{}, apperr.BadRequest("invalid tool arguments")
	}
	req.Mode = ModeDirect
	noRAG := false
	req.UseRAG = &noRAG
	return s.start(ctx, p, req, &ToolCallRef{ID: "command_" + uuid.NewString(), Name: name, Arguments: validated})
}

func (s *Service) start(ctx context.Context, p *reqctx.Principal, req ChatRequest, initial *ToolCallRef) (Execution, error) {
	if err := s.model.ChatProvider().Ready(); err != nil {
		return Execution{}, err
	}
	if err := s.model.CheckLimit(ctx, p); err != nil {
		return Execution{}, err
	}
	n, err := s.repo.CountActive(ctx, p.UserID)
	if err != nil {
		return Execution{}, err
	}
	if n >= int64(s.cfg.Limits.MaxActivePerUser) {
		return Execution{}, apperr.TooMany(fmt.Sprintf("at most %d agent executions may run at once", s.cfg.Limits.MaxActivePerUser), 5)
	}
	useRAG := s.cfg.RAG.Default
	if req.UseRAG != nil {
		useRAG = *req.UseRAG
	}
	if useRAG && req.UseRAG != nil {
		if s.rag == nil {
			return Execution{}, apperr.Unavailable("rag_disabled", "RAG is disabled; set RAG_ENABLED=true")
		}
		if !p.Can(PermRAGRead) {
			return Execution{}, apperr.MissingPermission(PermRAGRead)
		}
	}
	// A configured default must not fail requests of users without rag:read.
	useRAG = useRAG && s.rag != nil && p.Can(PermRAGRead)

	var conv Conversation
	if req.ConversationID != nil {
		if conv, err = s.conversation(ctx, p, *req.ConversationID); err != nil {
			return Execution{}, err
		}
	} else {
		if conv, err = s.repo.CreateConversation(ctx, p.UserID, titleFrom(req.Message)); err != nil {
			return Execution{}, err
		}
		s.audit.Record(ctx, audit.Event{Action: "agent.conversation.create", ResourceType: "agent_conversation", ResourceID: conv.ID.String()})
	}
	ex, err := s.repo.CreateExecution(ctx, Execution{ConversationID: conv.ID, UserID: p.UserID,
		Mode: resolveMode(req.Mode, s.cfg.DefaultMode, req.Message), Input: req.Message,
		Options: Options{UseRAG: useRAG, Collection: req.Collection}, RequestID: reqctx.MetaFrom(ctx).RequestID})
	if err != nil {
		return Execution{}, err
	}
	if _, err := s.repo.InsertMessage(ctx, Message{ConversationID: conv.ID, ExecutionID: &ex.ID, Role: RoleUser, Content: req.Message}); err != nil {
		return Execution{}, err
	}
	_ = s.repo.TouchConversation(ctx, conv.ID)
	s.events.Emit(ctx, ex.ID, EventStatus, map[string]any{"status": ex.Status, "current_step": "", "execution_id": ex.ID,
		"conversation_id": conv.ID, "mode": ex.Mode, "iteration": 0})
	// Input text may be sensitive: the audit log gets its size only.
	s.audit.Record(ctx, audit.Event{Action: "agent.execution.create", ResourceType: "agent_execution", ResourceID: ex.ID.String(),
		Metadata: map[string]any{"conversation_id": conv.ID.String(), "mode": ex.Mode, "use_rag": useRAG,
			"input_chars": utf8.RuneCountInString(req.Message)}})
	if initial != nil {
		if _, err := s.repo.InsertMessage(ctx, Message{ConversationID: conv.ID, ExecutionID: &ex.ID, Role: RoleAssistant, ToolCalls: []ToolCallRef{*initial}}); err != nil {
			return Execution{}, err
		}
	}
	s.mgr.Start(ex.ID)
	return ex, nil
}

// Wait blocks until the execution finishes or parks for approval (or ctx
// ends) and returns the formatted result.
func (s *Service) Wait(ctx context.Context, p *reqctx.Principal, id uuid.UUID) (ChatResponse, error) {
	wctx, cancel := context.WithTimeout(ctx, s.Waiting)
	defer cancel()
	_ = s.events.Tail(wctx, id, 0, s.statusFn(id), func(Event) error { return nil })
	return s.Result(ctx, p, id)
}

// Result is the current state of an execution in the chat response shape.
func (s *Service) Result(ctx context.Context, p *reqctx.Principal, id uuid.UUID) (ChatResponse, error) {
	ex, err := s.Execution(ctx, p, id)
	if err != nil {
		return ChatResponse{}, err
	}
	msgs, err := s.repo.ExecutionMessages(ctx, id)
	if err != nil {
		return ChatResponse{}, err
	}
	approvals, err := s.repo.ExecutionApprovals(ctx, id)
	if err != nil {
		return ChatResponse{}, err
	}
	return buildChatResponse(ex, msgs, approvals), nil
}

func (s *Service) statusFn(id uuid.UUID) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		ex, err := s.repo.GetExecution(ctx, id)
		if err != nil {
			return "", err
		}
		return ex.Status, nil
	}
}

// Tail streams the events of an execution the caller owns.
func (s *Service) Tail(ctx context.Context, id uuid.UUID, after int64, send func(Event) error) error {
	return s.events.Tail(ctx, id, after, s.statusFn(id), send)
}

// ---- conversations ----

func (s *Service) conversation(ctx context.Context, p *reqctx.Principal, id uuid.UUID) (Conversation, error) {
	c, err := s.repo.GetConversation(ctx, id)
	if err != nil {
		return Conversation{}, err
	}
	if c.UserID != p.UserID {
		return Conversation{}, apperr.NotFound("conversation")
	}
	return c, nil
}

func (s *Service) ListConversations(ctx context.Context, p *reqctx.Principal, pg pagination.Params) ([]Conversation, int64, error) {
	return s.repo.ListConversations(ctx, p.UserID, pg)
}

func (s *Service) CreateConversation(ctx context.Context, p *reqctx.Principal, req CreateConversationRequest) (Conversation, error) {
	title := req.Title
	if title == "" {
		title = "Новый разговор"
	}
	c, err := s.repo.CreateConversation(ctx, p.UserID, title)
	if err != nil {
		return Conversation{}, err
	}
	s.audit.Record(ctx, audit.Event{Action: "agent.conversation.create", ResourceType: "agent_conversation", ResourceID: c.ID.String()})
	return c, nil
}

const detailMessages = 500

func (s *Service) GetConversation(ctx context.Context, p *reqctx.Principal, id uuid.UUID) (ConversationDetail, error) {
	c, err := s.conversation(ctx, p, id)
	if err != nil {
		return ConversationDetail{}, err
	}
	msgs, err := s.repo.ListMessages(ctx, id, detailMessages)
	if err != nil {
		return ConversationDetail{}, err
	}
	execs, err := s.repo.ListExecutions(ctx, id, 50)
	if err != nil {
		return ConversationDetail{}, err
	}
	out := ConversationDetail{Conversation: c, Messages: msgs, Executions: execs, Approvals: []Approval{}}
	for _, ex := range execs {
		if ex.Status != StatusWaitingForApproval {
			continue
		}
		list, err := s.repo.ExecutionApprovals(ctx, ex.ID)
		if err != nil {
			return ConversationDetail{}, err
		}
		out.Approvals = append(out.Approvals, pendingApprovals(list)...)
	}
	if out.Messages == nil {
		out.Messages = []Message{}
	}
	if out.Executions == nil {
		out.Executions = []Execution{}
	}
	return out, nil
}

func (s *Service) DeleteConversation(ctx context.Context, p *reqctx.Principal, id uuid.UUID) error {
	if _, err := s.conversation(ctx, p, id); err != nil {
		return err
	}
	execs, err := s.repo.ListExecutions(ctx, id, 50)
	if err != nil {
		return err
	}
	for _, ex := range execs {
		if !IsTerminal(ex.Status) {
			// Stop the loop first so it does not write into deleted rows.
			_, _, _ = s.repo.RequestCancel(ctx, ex.ID)
			s.mgr.SignalCancel(ctx, ex.ID)
		}
	}
	if err := s.repo.DeleteConversation(ctx, id); err != nil {
		return err
	}
	s.audit.Record(ctx, audit.Event{Action: "agent.conversation.delete", ResourceType: "agent_conversation", ResourceID: id.String()})
	return nil
}

// ---- executions ----

func (s *Service) Execution(ctx context.Context, p *reqctx.Principal, id uuid.UUID) (Execution, error) {
	ex, err := s.repo.GetExecution(ctx, id)
	if err != nil {
		return Execution{}, err
	}
	if ex.UserID != p.UserID {
		return Execution{}, apperr.NotFound("execution")
	}
	return ex, nil
}

// Cancel stops an execution wherever it runs. Cancelling a finished one is
// a no-op that returns its state.
func (s *Service) Cancel(ctx context.Context, p *reqctx.Principal, id uuid.UUID) (Execution, error) {
	ex, err := s.Execution(ctx, p, id)
	if err != nil {
		return Execution{}, err
	}
	if IsTerminal(ex.Status) {
		return ex, nil
	}
	if _, _, err := s.repo.RequestCancel(ctx, id); err != nil {
		return Execution{}, err
	}
	s.mgr.SignalCancel(ctx, id)
	// Nobody runs it (parked, queued or abandoned): finish it here.
	if c, ok, err := s.repo.CancelIdle(ctx, id); err != nil {
		return Execution{}, err
	} else if ok {
		_ = s.repo.RejectPendingApprovals(ctx, id, "execution cancelled")
		s.events.Emit(ctx, id, EventStatus, map[string]any{"status": c.Status, "current_step": "", "execution_id": id,
			"conversation_id": c.ConversationID})
		s.events.Emit(ctx, id, EventDone, map[string]any{"status": c.Status, "finish_reason": c.FinishReason})
	}
	s.audit.Record(ctx, audit.Event{Action: "agent.execution.cancel", ResourceType: "agent_execution", ResourceID: id.String()})
	return s.repo.GetExecution(ctx, id)
}

// ---- approvals ----

var approvalStatuses = map[string]bool{"": true, ApprovalPending: true, ApprovalApproved: true, ApprovalRejected: true, ApprovalExpired: true}

func (s *Service) ListApprovals(ctx context.Context, p *reqctx.Principal, status string, pg pagination.Params) ([]Approval, int64, error) {
	if !approvalStatuses[status] {
		return nil, 0, apperr.Validation(map[string]string{"status": "must be pending, approved, rejected or expired"})
	}
	return s.repo.ListApprovals(ctx, p.UserID, status, pg)
}

// Approval exposes only confirmations owned by the current principal.
func (s *Service) Approval(ctx context.Context, p *reqctx.Principal, id uuid.UUID) (Approval, error) {
	a, err := s.repo.GetApproval(ctx, id)
	if err != nil {
		return Approval{}, err
	}
	if a.UserID != p.UserID {
		return Approval{}, apperr.NotFound("approval")
	}
	return a, nil
}

// Decide approves or rejects a pending action. The client must send the
// hash of the arguments it showed; the server also re-derives the hash from
// the stored tool call, so neither a stale screen nor a tampered row can
// get a different action approved.
func (s *Service) Decide(ctx context.Context, p *reqctx.Principal, id uuid.UUID, approve bool, req DecisionRequest) (Approval, error) {
	a, err := s.repo.GetApproval(ctx, id)
	if err != nil {
		return Approval{}, err
	}
	if a.UserID != p.UserID {
		return Approval{}, apperr.NotFound("approval")
	}
	if a.Status != ApprovalPending {
		return Approval{}, apperr.Conflict("agent_approval_decided", "this action was already "+a.Status)
	}
	if time.Now().After(a.ExpiresAt) {
		return Approval{}, apperr.Conflict("agent_approval_expired", "the confirmation request has expired")
	}
	if req.ArgsHash != a.ArgsHash {
		return Approval{}, apperr.Conflict("agent_arguments_changed", "the action differs from the one shown; reload and review it again")
	}
	msgs, err := s.repo.ExecutionMessages(ctx, a.ExecutionID)
	if err != nil {
		return Approval{}, err
	}
	var stored *ToolCallRef
	for _, m := range msgs {
		for i := range m.ToolCalls {
			if m.ToolCalls[i].ID == a.ToolCallID {
				stored = &m.ToolCalls[i]
			}
		}
	}
	if stored == nil || stored.Name != a.ToolName || argsHash(stored.Name, stored.Arguments) != a.ArgsHash {
		_, _, _ = s.repo.DecideApproval(ctx, id, ApprovalRejected, "arguments mismatch")
		return Approval{}, apperr.Conflict("agent_arguments_changed", "the stored action does not match the approval; it was rejected")
	}
	status := ApprovalRejected
	if approve {
		status = ApprovalApproved
	}
	decided, ok, err := s.repo.DecideApproval(ctx, id, status, strings.TrimSpace(req.Comment))
	if err != nil {
		return Approval{}, err
	}
	if !ok {
		return Approval{}, apperr.Conflict("agent_approval_decided", "this action was already decided")
	}
	action := "agent.approval.reject"
	if approve {
		action = "agent.approval.approve"
	}
	s.audit.Record(ctx, audit.Event{Action: action, ResourceType: "agent_approval", ResourceID: id.String(),
		Metadata: map[string]any{"tool": a.ToolName, "execution_id": a.ExecutionID.String()}})
	s.events.Emit(ctx, a.ExecutionID, EventApprovalResolved, decided)
	if _, ok, err := s.repo.ResumeParked(ctx, a.ExecutionID); err != nil {
		return decided, err
	} else if ok {
		s.mgr.Start(a.ExecutionID)
	}
	return decided, nil
}

// ---- memory ----

func (s *Service) ListMemory(ctx context.Context, p *reqctx.Principal, q string, pg pagination.Params) ([]Memory, int64, error) {
	return s.mem.List(ctx, p, q, pg)
}

func (s *Service) ApproveMemory(ctx context.Context, p *reqctx.Principal, id uuid.UUID) (Memory, error) {
	return s.mem.Approve(ctx, p, id)
}

func (s *Service) RejectMemory(ctx context.Context, p *reqctx.Principal, id uuid.UUID) (Memory, error) {
	return s.mem.Reject(ctx, p, id)
}

func (s *Service) DeleteMemory(ctx context.Context, p *reqctx.Principal, id uuid.UUID) error {
	_, err := s.mem.Delete(ctx, p, id)
	return err
}

// ---- configuration ----

func (s *Service) ConfigView(p *reqctx.Principal) ConfigView {
	provider := s.model.ChatProvider()
	view := ConfigView{Name: s.cfg.Name, Description: s.cfg.Description, DefaultMode: s.cfg.DefaultMode,
		Instructions: s.cfg.Instructions, Limits: s.cfg.Limits, Model: provider.Model(), Provider: provider.Name(),
		RAGAvailable: s.rag != nil && p.Can(PermRAGRead), RAGDefault: s.cfg.RAG.Default, MemoryEnabled: s.mem.Enabled(),
		Tools: []ToolView{}}
	if view.Instructions == nil {
		view.Instructions = []string{}
	}
	for _, t := range s.policy.Filter(s.reg.ListFor(p)) {
		policy := ActionAllow
		if s.policy.Decide(t.Name).Action == ActionApprove {
			policy = ActionApprove
		}
		view.Tools = append(view.Tools, ToolView{ID: t.ID, Name: t.Name, Description: t.Description, Source: t.Source,
			Permission: t.Permission, Policy: policy, TimeoutMS: t.Timeout.Milliseconds(), InputSchema: t.Schema})
	}
	return view
}

func (s *Service) ResetMemory(ctx context.Context, p *reqctx.Principal) error {
	if err := s.repo.ResetMemory(ctx, p.UserID); err != nil {
		return err
	}
	s.audit.Record(ctx, audit.Event{Action: "agent.memory.reset", ResourceType: "agent_memory", ResourceID: p.UserID.String()})
	return nil
}
