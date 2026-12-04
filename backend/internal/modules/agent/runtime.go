package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"boilerplate/internal/modules/ai"
	"boilerplate/internal/modules/audit"
	"boilerplate/internal/platform/metrics"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
)

// Model is the slice of the AI service the agent needs (declared here, at
// the consumer; implemented by *ai.Service).
type Model interface {
	Step(ctx context.Context, req ai.Request, onDelta func(text string)) (*ai.Response, error)
	RecordUsage(ctx context.Context, p *reqctx.Principal, model, kind string, u ai.Usage) ai.UsageInfo
	CheckLimit(ctx context.Context, p *reqctx.Principal) error
	ChatProvider() ai.Provider
	MaxTokens() int
}

// Causes passed to context cancellation so the runtime can tell why it stopped.
var (
	errCancelled = errors.New("cancelled by the user")
	errTimeout   = errors.New("execution timeout")
	errShutdown  = errors.New("process shutting down")
)

// Runtime is the reasoning loop: build context -> call the model -> run the
// requested tools (through policy, approval and the executor) -> repeat until
// a final answer or a limit. Every step is persisted before the next one, so
// the loop can stop at any point and continue later from the checkpoint.
type Runtime struct {
	repo    Repository
	model   Model
	reg     *Registry
	exec    *Executor
	policy  *Policy
	ctxm    *ContextManager
	planner *Planner
	mem     *MemoryManager
	rag     ai.Retriever
	events  *EventBus
	audit   audit.Recorder
	cfg     Config
	m       *metrics.Metrics
}

type runState struct {
	ex          *Execution
	conv        Conversation
	p           *reqctx.Principal
	owner       string
	tc          *ToolCtx
	tools       []Tool
	memoryTools bool
	log         *slog.Logger
	segStart    time.Time
}

// Run drives one segment of an execution. The caller holds the lease; ctx
// carries the principal and is cancelled with a cause (errCancelled,
// errTimeout, errShutdown, errLeaseLost).
func (r *Runtime) Run(ctx context.Context, ex *Execution, p *reqctx.Principal, owner string) {
	st := &runState{ex: ex, p: p, owner: owner, segStart: time.Now(),
		log: slog.With("execution_id", ex.ID.String(), "conversation_id", ex.ConversationID.String(), "request_id", ex.RequestID)}
	st.tc = &ToolCtx{Principal: p, ExecutionID: ex.ID, ConversationID: ex.ConversationID, Options: ex.Options,
		Emit: func(typ string, data any) { r.events.Emit(ctx, ex.ID, typ, data) }}
	ctx = ai.WithRetryHook(ctx, func(attempt int, err error) {
		r.events.Emit(ctx, ex.ID, EventRetry, map[string]any{"scope": "model", "attempt": attempt, "error": retryReason(err)})
	})
	err := r.loop(ctx, st)
	r.settle(ctx, st, err)
}

// errParked ends a segment that is waiting for the user; errFinished ends
// the loop after the execution reached a final state.
var (
	errParked   = errors.New("parked for approval")
	errFinished = errors.New("execution finished")
)

func retryReason(err error) string {
	if pe, ok := errors.AsType[*ai.ProviderError](err); ok {
		if pe.Status == 0 {
			return "transport error"
		}
		return fmt.Sprintf("HTTP %d", pe.Status)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return "error"
}

func bg(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
}

// save persists the execution; it also accounts the active time spent since
// the last save.
func (r *Runtime) save(ctx context.Context, st *runState, mode SaveMode) error {
	now := time.Now()
	st.ex.Checkpoint.ActiveMS += now.Sub(st.segStart).Milliseconds()
	st.segStart = now
	st.ex.DurationMS = st.ex.Checkpoint.ActiveMS
	st.ex.Iteration, st.ex.ToolCallCount = st.ex.Checkpoint.Iteration, st.ex.Checkpoint.ToolCalls
	c, cancel := bg(ctx)
	defer cancel()
	return r.repo.SaveExecution(c, *st.ex, st.owner, mode)
}

// setStep records what the loop is doing now and tells the client.
func (r *Runtime) setStep(ctx context.Context, st *runState, status, step string) error {
	changed := st.ex.Status != status || st.ex.CurrentStep != step
	st.ex.Status, st.ex.CurrentStep = status, step
	if err := r.save(ctx, st, KeepLease); err != nil {
		return err
	}
	if changed {
		r.emitStatus(ctx, st)
	}
	return nil
}

func (r *Runtime) emitStatus(ctx context.Context, st *runState) {
	r.events.Emit(ctx, st.ex.ID, EventStatus, map[string]any{"status": st.ex.Status, "current_step": st.ex.CurrentStep,
		"execution_id": st.ex.ID, "conversation_id": st.ex.ConversationID, "iteration": st.ex.Checkpoint.Iteration})
}

func (r *Runtime) warn(ctx context.Context, st *runState, code string, err error) {
	ae := apperr.From(err)
	st.log.Warn("agent: degraded step", "code", code, "error", err.Error())
	r.events.Emit(ctx, st.ex.ID, EventWarning, map[string]string{"code": code, "message": ae.Message})
}

func (r *Runtime) loop(ctx context.Context, st *runState) error {
	ex := st.ex
	conv, err := r.repo.GetConversation(ctx, ex.ConversationID)
	if err != nil {
		return err
	}
	st.conv = conv
	resumedFromApproval := ex.CurrentStep == "resuming"
	if ex.Checkpoint.Prepared && !resumedFromApproval {
		// The previous process died mid-execution.
		ex.Checkpoint.Recoveries++
		if ex.Checkpoint.Recoveries > r.cfg.Limits.MaxRecoveries {
			return apperr.New(http.StatusInternalServerError, "agent_recovery_limit",
				fmt.Sprintf("the execution was interrupted %d times and is abandoned", ex.Checkpoint.Recoveries))
		}
		r.events.Emit(ctx, ex.ID, EventRetry, map[string]any{"scope": "execution", "attempt": ex.Checkpoint.Recoveries,
			"error": "resumed after an interruption"})
		st.log.Info("agent: execution recovered", "recoveries", ex.Checkpoint.Recoveries)
	}
	if err := r.setStep(ctx, st, StatusRunning, "starting"); err != nil {
		return err
	}
	if !ex.Checkpoint.Prepared {
		if err := r.prepare(ctx, st); err != nil {
			return err
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		st.tools = r.policy.Filter(r.reg.ListFor(st.p))
		msgs, err := r.repo.ExecutionMessages(ctx, ex.ID)
		if err != nil {
			return err
		}
		// A final answer is already stored (the process died right after it).
		if n := len(msgs); n > 0 && msgs[n-1].Role == RoleAssistant && len(msgs[n-1].ToolCalls) == 0 {
			return r.complete(ctx, st, "stop")
		}
		if pending := unansweredCalls(msgs); len(pending) > 0 {
			if err := r.runCalls(ctx, st, pending); err != nil {
				return err
			}
			continue
		}
		if err := r.step(ctx, st); err != nil {
			return err
		}
	}
}

// prepare runs once per execution: retrieval, memory, plan, summarization.
// Failures of optional integrations are reported as warnings, not hidden
// and not fatal: the agent can still answer.
func (r *Runtime) prepare(ctx context.Context, st *runState) error {
	ex, cp := st.ex, &st.ex.Checkpoint
	if err := r.setStep(ctx, st, StatusRunning, "preparing"); err != nil {
		return err
	}
	if ex.Options.UseRAG {
		switch {
		case r.rag == nil:
			r.warn(ctx, st, "rag_disabled", apperr.Unavailable("rag_disabled", "RAG is disabled; set RAG_ENABLED=true"))
		case !st.p.Can(PermRAGRead):
			r.warn(ctx, st, "forbidden", apperr.MissingPermission(PermRAGRead))
		default:
			cites, err := r.rag.Retrieve(ctx, st.p, ex.Input, ex.Options.Collection, r.cfg.RAG.TopK)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				r.warn(ctx, st, "rag_failed", err)
			}
			for _, c := range cites {
				cp.RAG = append(cp.RAG, Fragment{Citation: c, Content: c.Content})
			}
			cp.Citations = append(cp.Citations, cites...)
			r.events.Emit(ctx, ex.ID, EventCitations, map[string]any{"items": nonNilCitations(cites)})
		}
	}
	if r.mem.Enabled() {
		mems, err := r.mem.Relevant(ctx, ex.UserID, ex.Input, r.cfg.Memory.InjectTopK)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			r.warn(ctx, st, "memory_failed", err)
		}
		cp.Memories = mems
	}
	if ex.Mode == ModePlanning {
		if err := r.setStep(ctx, st, StatusRunning, "planning"); err != nil {
			return err
		}
		plan, resp, err := r.planner.Plan(ctx, ex.Input, r.policy.Filter(r.reg.ListFor(st.p)))
		if resp != nil {
			r.account(ctx, st, resp, "agent_plan")
		}
		switch {
		case err != nil && ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			r.warn(ctx, st, "planning_failed", err)
		case plan != nil:
			ex.Plan = plan
			r.events.Emit(ctx, ex.ID, EventPlan, plan)
		}
	}
	if r.cfg.Limits.Summarize() {
		resp, err := r.ctxm.Summarize(ctx, st)
		if resp != nil {
			r.account(ctx, st, resp, "agent_summary")
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			r.warn(ctx, st, "summarization_failed", err)
		}
	}
	cp.Prepared = true
	return r.save(ctx, st, KeepLease)
}

func nonNilCitations(c []ai.Citation) []ai.Citation {
	if c == nil {
		return []ai.Citation{}
	}
	return c
}

// account adds the tokens and cost of one model call to the execution and to
// the user's daily AI budget.
func (r *Runtime) account(ctx context.Context, st *runState, resp *ai.Response, kind string) {
	model := resp.Model
	if model == "" {
		model = r.model.ChatProvider().Model()
	}
	info := r.model.RecordUsage(ctx, st.p, model, kind, resp.Usage)
	ex := st.ex
	ex.InputTokens += int64(resp.Usage.InputTokens)
	ex.OutputTokens += int64(resp.Usage.OutputTokens)
	ex.CostUSD += info.CostUSD
	ex.Model = model
	r.events.Emit(ctx, ex.ID, EventUsage, map[string]any{"input_tokens": ex.InputTokens, "output_tokens": ex.OutputTokens,
		"cost_usd": ex.CostUSD, "model": model})
}

// step makes one model call and stores the assistant turn.
func (r *Runtime) step(ctx context.Context, st *runState) error {
	ex, cp := st.ex, &st.ex.Checkpoint
	if reason, over := r.policy.BudgetExceeded(ex); over {
		return apperr.New(http.StatusTooManyRequests, "agent_budget_exceeded", reason)
	}
	if err := r.model.CheckLimit(ctx, st.p); err != nil {
		return err
	}
	stop := r.policy.BeforeModelCall(cp)
	if stop != "" && !cp.StopNotified {
		cp.StopNotified = true
		r.events.Emit(ctx, ex.ID, EventLimit, map[string]string{"reason": stop})
		st.log.Info("agent: limit reached, asking for the final answer", "reason", stop)
	}
	req, err := r.ctxm.Build(ctx, st, stop)
	if err != nil {
		return err
	}
	if err := r.setStep(ctx, st, StatusRunning, "model"); err != nil {
		return err
	}
	resp, err := r.model.Step(ctx, req, func(text string) {
		r.events.Ephemeral(ctx, ex.ID, EventDelta, map[string]string{"text": text})
	})
	cp.Iteration++
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	r.account(ctx, st, resp, "agent")
	calls := resp.ToolCalls
	providerData := resp.ProviderData
	if stop != "" && len(calls) > 0 {
		// The model was told not to call tools; a call now would be left
		// without a result and break the next request, so drop it.
		calls, providerData = nil, nil
	}
	content := resp.Content
	if len(calls) == 0 && strings.TrimSpace(content) == "" {
		if stop != "" {
			content = "Запрос остановлен: достигнут лимит шагов или инструментов. Итоговый ответ модели не получен."
		} else if resp.FinishReason == "length" {
			return apperr.Unavailable("ai_output_limit", "the model exhausted its output budget without an answer")
		} else {
			return apperr.Unavailable("ai_empty_response", "the model returned neither an answer nor a tool call")
		}
	}
	msg := Message{ConversationID: ex.ConversationID, ExecutionID: &ex.ID, Role: RoleAssistant, Content: content}
	for _, c := range calls {
		args := c.Arguments
		if len(args) == 0 {
			args = []byte(`{}`)
		}
		msg.ToolCalls = append(msg.ToolCalls, ToolCallRef{ID: c.ID, Name: c.Name, Arguments: args})
	}
	if providerData != nil {
		msg.ProviderData = mustJSON(providerData)
	}
	final := len(calls) == 0
	if final {
		msg.Citations = cp.Citations
	}
	c, cancel := bg(ctx)
	saved, _, err := r.repo.InsertLeased(c, msg, st.owner)
	cancel()
	if err != nil {
		return err
	}
	r.events.Emit(ctx, ex.ID, EventMessage, saved)
	if final {
		reason := resp.FinishReason
		if stop != "" {
			reason = stop
		}
		if reason == "" || reason == "tool_calls" {
			reason = "stop"
		}
		return r.complete(ctx, st, reason)
	}
	return r.save(ctx, st, KeepLease)
}

// unansweredCalls returns the tool calls of the last assistant turn that
// have no result yet.
func unansweredCalls(msgs []Message) []ToolCallRef {
	last := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == RoleAssistant {
			last = i
			break
		}
	}
	if last < 0 || len(msgs[last].ToolCalls) == 0 {
		return nil
	}
	answered := map[string]bool{}
	for _, m := range msgs[last+1:] {
		if m.Role == RoleTool {
			answered[m.ToolCallID] = true
		}
	}
	var out []ToolCallRef
	for _, c := range msgs[last].ToolCalls {
		if !answered[c.ID] {
			out = append(out, c)
		}
	}
	return out
}

func (cp *Checkpoint) call(id string) *CallState {
	if cp.Calls == nil {
		cp.Calls = map[string]*CallState{}
	}
	cs := cp.Calls[id]
	if cs == nil {
		cs = &CallState{}
		cp.Calls[id] = cs
	}
	return cs
}

// runCalls processes pending tool calls in order. It returns errParked when
// a call waits for the user.
func (r *Runtime) runCalls(ctx context.Context, st *runState, calls []ToolCallRef) error {
	ex, cp := st.ex, &st.ex.Checkpoint
	for _, call := range calls {
		if err := ctx.Err(); err != nil {
			return err
		}
		cs := cp.call(call.ID)
		t, known := r.reg.Get(call.Name)
		if !cs.Announced {
			cs.Announced = true
			r.events.Emit(ctx, ex.ID, EventToolCall, map[string]any{"id": call.ID, "name": call.Name,
				"arguments": call.Arguments, "source": t.Source})
		}
		visible := known && r.policy.Visible(call.Name) && (t.Permission == "" || st.p.Can(t.Permission))
		var res *ToolResult
		set := func(v ToolResult) { res = &v }
		switch {
		case cs.Started:
			set(failed(codeInterrupted, "the previous attempt was interrupted, its outcome is unknown, so it was not repeated; "+
				"check the current state before trying again"))
		case !visible:
			set(failed(codeNotAvailable, fmt.Sprintf("tool %q is not available", call.Name)))
		case !cs.Guarded:
			cs.Guarded = true
			if code, msg := r.policy.GuardCall(cp, call.Name, call.Arguments); code != "" {
				set(failed(code, msg))
			}
		}
		if res == nil {
			switch dec := r.policy.Decide(call.Name); dec.Action {
			case ActionDeny:
				set(failed(codeDenied, dec.Reason))
			case ActionApprove:
				v, err := r.approval(ctx, st, call, dec.Reason)
				if err != nil {
					return err
				}
				res = v
			}
		}
		if res == nil {
			v := r.runTool(ctx, st, t, call)
			res = &v
		}
		if err := r.recordResult(ctx, st, call, *res); err != nil {
			return err
		}
	}
	return nil
}

// approval resolves the human-in-the-loop state of a call: it creates the
// request and parks the execution, or returns the result of a decision
// (nil means "approved, run it").
func (r *Runtime) approval(ctx context.Context, st *runState, call ToolCallRef, reason string) (*ToolResult, error) {
	ex := st.ex
	list, err := r.repo.ExecutionApprovals(ctx, ex.ID)
	if err != nil {
		return nil, err
	}
	var found *Approval
	for i := range list {
		if list[i].ToolCallID == call.ID {
			found = &list[i]
		}
	}
	hash := argsHash(call.Name, call.Arguments)
	if found == nil {
		c, cancel := bg(ctx)
		a, err := r.repo.CreateApproval(c, Approval{ExecutionID: ex.ID, UserID: ex.UserID, ToolCallID: call.ID,
			ToolName: call.Name, Arguments: []byte(canonicalJSON(call.Arguments)), ArgsHash: hash, Reason: reason,
			ExpiresAt: time.Now().UTC().Add(r.cfg.Limits.ApprovalTTL())})
		cancel()
		if err != nil {
			return nil, err
		}
		r.events.Emit(ctx, ex.ID, EventApprovalRequired, a)
		found = &a
	}
	switch found.Status {
	case ApprovalPending:
		return nil, r.park(ctx, st, call.Name)
	case ApprovalApproved:
		if found.ArgsHash != hash {
			v := failed(codeArgsChanged, "the arguments differ from the ones the user approved; the action was not run")
			return &v, nil
		}
		return nil, nil
	case ApprovalExpired:
		v := failed(codeRejected, "the user did not confirm the action in time; it was not run")
		return &v, nil
	default:
		msg := "the user rejected the action; it was not run"
		if found.Comment != "" {
			msg += ". User comment: " + found.Comment
		}
		v := failed(codeRejected, msg)
		return &v, nil
	}
}

// park releases the lease and leaves the execution waiting for the user.
func (r *Runtime) park(ctx context.Context, st *runState, tool string) error {
	st.ex.Status, st.ex.CurrentStep = StatusWaitingForApproval, "approval:"+tool
	if err := r.save(ctx, st, ReleaseLease); err != nil {
		return err
	}
	r.emitStatus(ctx, st)
	r.events.Emit(ctx, st.ex.ID, EventPaused, map[string]string{"status": StatusWaitingForApproval})
	st.log.Info("agent: waiting for approval", "tool", tool)
	return errParked
}

func (r *Runtime) runTool(ctx context.Context, st *runState, t Tool, call ToolCallRef) ToolResult {
	cs := st.ex.Checkpoint.call(call.ID)
	cs.Started = true
	// Persist "started" before running: after a crash the call is reported
	// as interrupted rather than executed twice. If this write fails the tool
	// must not run: otherwise a crash after execution would leave no trace and
	// recovery would repeat a non-idempotent tool.
	if err := r.setStep(ctx, st, StatusWaitingForTool, "tool:"+call.Name); err != nil {
		cs.Started = false
		if errors.Is(err, errLeaseLost) {
			return failed(codeCancelledTool, "the execution moved to another process")
		}
		st.log.Warn("agent: cannot checkpoint before tool call", "error", err.Error())
		return failed(codeCheckpointFailed, "the call was not started because its state could not be saved; retry later")
	}
	return r.exec.Execute(ctx, st.tc, ai.ToolCall{ID: call.ID, Name: call.Name, Arguments: call.Arguments})
}

// recordResult stores a tool result as a message, so the model sees it next
// step and the pairing tool_call -> tool_result survives restarts.
func (r *Runtime) recordResult(ctx context.Context, st *runState, call ToolCallRef, res ToolResult) error {
	ex, cp := st.ex, &st.ex.Checkpoint
	r.policy.AfterResult(cp, res)
	summary := truncate(res.Content, 160)
	cp.Results = append(cp.Results, StepResult{Tool: call.Name, OK: !res.IsError, Summary: summary})
	if len(cp.Results) > 30 {
		cp.Results = cp.Results[len(cp.Results)-30:]
	}
	c, cancel := bg(ctx)
	stored, created, err := r.repo.InsertLeased(c, Message{ConversationID: ex.ConversationID, ExecutionID: &ex.ID, Role: RoleTool,
		Content: res.Content, ToolCallID: call.ID, ToolName: call.Name, ToolError: res.IsError, Citations: res.Citations}, st.owner)
	cancel()
	if err != nil {
		return err
	}
	cites := res.Citations
	if !created {
		// Another writer already stored this result; its row is what the model
		// will read, so its citations are the ones to keep.
		st.log.Warn("agent: tool result already recorded", "tool", call.Name, "tool_call_id", call.ID)
		cites = stored.Citations
	}
	cp.Citations = append(cp.Citations, cites...)
	if created {
		r.events.Emit(ctx, ex.ID, EventToolResult, map[string]any{"id": call.ID, "name": call.Name, "content": res.Content,
			"is_error": res.IsError, "code": res.Code, "duration_ms": res.DurationMS, "source": res.Source})
		if len(cites) > 0 {
			r.events.Emit(ctx, ex.ID, EventCitations, map[string]any{"items": cp.Citations})
		}
	}
	if ex.Status != StatusRunning {
		ex.Status, ex.CurrentStep = StatusRunning, "model"
		r.emitStatus(ctx, st)
	}
	return r.save(ctx, st, KeepLease)
}

func (r *Runtime) complete(ctx context.Context, st *runState, reason string) error {
	ex := st.ex
	now := time.Now().UTC()
	ex.Status, ex.CurrentStep, ex.FinishReason, ex.CompletedAt = StatusCompleted, "", reason, &now
	if err := r.save(ctx, st, ReleaseLease); err != nil {
		return err
	}
	c, cancel := bg(ctx)
	_ = r.repo.TouchConversation(c, ex.ConversationID)
	cancel()
	r.finished(ctx, st)
	return errFinished
}

func (r *Runtime) finished(ctx context.Context, st *runState) {
	ex := st.ex
	r.emitStatus(ctx, st)
	r.events.Emit(ctx, ex.ID, EventDone, map[string]any{"status": ex.Status, "finish_reason": ex.FinishReason,
		"error_code": ex.ErrorCode})
	if r.m != nil {
		r.m.AgentExecutions.WithLabelValues(ex.Status).Inc()
		r.m.AgentDuration.Observe(float64(ex.DurationMS) / 1000)
	}
	st.log.Info("agent: execution finished", "status", ex.Status, "finish_reason", ex.FinishReason,
		"error_code", ex.ErrorCode, "iterations", ex.Checkpoint.Iteration, "tool_calls", ex.Checkpoint.ToolCalls,
		"input_tokens", ex.InputTokens, "output_tokens", ex.OutputTokens, "duration_ms", ex.DurationMS, "model", ex.Model)
}

// settle turns how the loop ended into the execution's final state.
func (r *Runtime) settle(ctx context.Context, st *runState, err error) {
	ex := st.ex
	if err == nil || errors.Is(err, errParked) || errors.Is(err, errFinished) {
		return
	}
	cause := context.Cause(ctx)
	switch {
	case errors.Is(err, errLeaseLost) || errors.Is(cause, errLeaseLost):
		st.log.Warn("agent: lease lost, another process owns the execution")
		return
	case ctx.Err() != nil && errors.Is(cause, errShutdown):
		// Leave it active with an expired lease: recovery resumes it soon.
		if serr := r.save(ctx, st, ReleaseLease); serr != nil {
			st.log.Warn("agent: cannot release on shutdown", "error", serr.Error())
		}
		return
	case ctx.Err() != nil && errors.Is(cause, errCancelled):
		ex.Status, ex.FinishReason = StatusCancelled, "cancelled"
	case ctx.Err() != nil && errors.Is(cause, errTimeout):
		ex.Status, ex.FinishReason = StatusTimeout, "timeout"
		ex.ErrorCode, ex.Error = "agent_timeout", fmt.Sprintf("the execution exceeded %s of active time", r.cfg.Limits.ExecutionTimeout())
	default:
		ae := apperr.From(err)
		ex.Status, ex.FinishReason, ex.ErrorCode, ex.Error = StatusFailed, "error", ae.Code, ae.Message
		if ae.Status >= 500 && ae.Status != http.StatusServiceUnavailable {
			st.log.Error("agent: execution failed", "error", err.Error())
		}
	}
	now := time.Now().UTC()
	ex.CurrentStep, ex.CompletedAt = "", &now
	if serr := r.save(ctx, st, ReleaseLease); serr != nil {
		st.log.Warn("agent: cannot store the final state", "error", serr.Error())
		return
	}
	c, cancel := bg(ctx)
	_ = r.repo.RejectPendingApprovals(c, ex.ID, "execution "+ex.Status)
	cancel()
	if ex.ErrorCode != "" {
		r.events.Emit(ctx, ex.ID, EventError, map[string]string{"code": ex.ErrorCode, "message": ex.Error})
	}
	r.finished(ctx, st)
}

// failUnstarted marks an execution failed before the loop could start
// (e.g. the user lost the permission). The caller holds the lease.
func (r *Runtime) failUnstarted(ctx context.Context, ex *Execution, owner string, err error) {
	st := &runState{ex: ex, owner: owner, segStart: time.Now(), log: slog.With("execution_id", ex.ID.String())}
	r.settle(ctx, st, err)
}
