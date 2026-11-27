//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/modules/agent"
	"boilerplate/internal/modules/ai"
	"boilerplate/internal/modules/audit"
	"boilerplate/internal/platform/pubsub"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
	"boilerplate/internal/shared/reqctx"
	"boilerplate/internal/shared/tools"
)

func TestAgentRepository(t *testing.T) {
	repo := agent.NewRepository(pool)
	u := newUser(t)
	conv, err := repo.CreateConversation(ctx, u.ID, "t")
	if err != nil {
		t.Fatal(err)
	}
	ex, err := repo.CreateExecution(ctx, agent.Execution{ConversationID: conv.ID, UserID: u.ID, Mode: agent.ModeDirect, Input: "hi",
		Options: agent.Options{UseRAG: true, Collection: "docs"}})
	if err != nil || ex.Status != agent.StatusPending || !ex.Options.UseRAG {
		t.Fatalf("%+v %v", ex, err)
	}
	// One active execution per conversation (partial unique index).
	if _, err := repo.CreateExecution(ctx, agent.Execution{ConversationID: conv.ID, UserID: u.ID, Mode: agent.ModeDirect, Input: "x"}); !apperr.Is(err, "agent_execution_in_progress") {
		t.Fatalf("want conflict, got %v", err)
	}

	// Leases: one owner at a time; only the owner writes.
	got, err := repo.AcquireLease(ctx, ex.ID, "A", time.Minute)
	if err != nil || got.Status != agent.StatusRunning || got.Attempts != 1 || got.StartedAt == nil {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := repo.AcquireLease(ctx, ex.ID, "B", time.Minute); err == nil {
		t.Fatal("B must not steal a live lease")
	}
	// Re-acquiring a live lease under the same owner would let two goroutines
	// (or two Start calls of one process) drive the execution at once.
	if _, err := repo.AcquireLease(ctx, ex.ID, "A", time.Minute); err == nil {
		t.Fatal("A must not re-acquire its own live lease")
	}
	if _, err := repo.RenewLease(ctx, ex.ID, "B", time.Minute); err == nil {
		t.Fatal("B cannot renew A's lease")
	}
	got.Checkpoint = agent.Checkpoint{Prepared: true, Iteration: 2, Calls: map[string]*agent.CallState{"c1": {Started: true}}}
	got.Plan = &agent.Plan{Goal: "g", Steps: []agent.PlanStep{{Title: "s"}}}
	got.InputTokens = 42
	if err := repo.SaveExecution(ctx, got, "B", agent.KeepLease); err == nil {
		t.Fatal("non-owner write must fail")
	}
	if err := repo.SaveExecution(ctx, got, "A", agent.KeepLease); err != nil {
		t.Fatal(err)
	}
	back, _ := repo.GetExecution(ctx, ex.ID)
	if !back.Checkpoint.Prepared || back.Iteration != 2 || !back.Checkpoint.Calls["c1"].Started || back.Plan.Steps[0].Title != "s" || back.InputTokens != 42 {
		t.Fatalf("checkpoint round trip: %+v", back)
	}
	if back.LeaseOwner != "A" || back.LeaseUntil == nil {
		t.Fatal("KeepLease must not touch the lease")
	}

	// Messages: leased inserts are refused for non-owners.
	if _, _, err := repo.InsertLeased(ctx, agent.Message{ConversationID: conv.ID, ExecutionID: &ex.ID, Role: agent.RoleAssistant}, "B"); err == nil {
		t.Fatal("leased insert by non-owner")
	}
	user, _ := repo.InsertMessage(ctx, agent.Message{ConversationID: conv.ID, ExecutionID: &ex.ID, Role: agent.RoleUser, Content: "hi"})
	asst, _, err := repo.InsertLeased(ctx, agent.Message{ConversationID: conv.ID, ExecutionID: &ex.ID, Role: agent.RoleAssistant,
		ToolCalls:    []agent.ToolCallRef{{ID: "c1", Name: "echo", Arguments: json.RawMessage(`{"a":1}`)}},
		ProviderData: json.RawMessage(`{"role":"assistant","content":[{"type":"text","text":"x"}]}`)}, "A")
	if err != nil || asst.Seq <= user.Seq || len(asst.ToolCalls) != 1 {
		t.Fatalf("%+v %v", asst, err)
	}
	msgs, _ := repo.ExecutionMessages(ctx, ex.ID)
	if len(msgs) != 2 || len(msgs[1].ProviderData) == 0 {
		t.Fatalf("provider data must round-trip: %+v", msgs)
	}
	// A repeated tool result is idempotent: the unique index turns the
	// second insert into a lookup of the stored row.
	res := agent.Message{ConversationID: conv.ID, ExecutionID: &ex.ID, Role: agent.RoleTool, ToolCallID: "c1", Content: "out"}
	first, created, err := repo.InsertLeased(ctx, res, "A")
	if err != nil || !created {
		t.Fatalf("%+v %v %v", first, created, err)
	}
	again, created, err := repo.InsertLeased(ctx, res, "A")
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("duplicate tool result: %+v %v %v", again, created, err)
	}
	// Context: the current execution is included even though it is not completed.
	cm, _ := repo.ContextMessages(ctx, conv.ID, 0, ex.ID)
	if len(cm) != 3 {
		t.Fatalf("context: %d", len(cm))
	}
	// ...but another execution's view excludes unfinished turns.
	if cm, _ := repo.ContextMessages(ctx, conv.ID, 0, uuid.New()); len(cm) != 0 {
		t.Fatalf("unfinished turn leaked: %d", len(cm))
	}

	// Release and park.
	got.Status = agent.StatusWaitingForApproval
	if err := repo.SaveExecution(ctx, got, "A", agent.ReleaseLease); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.AcquireLease(ctx, ex.ID, "B", time.Minute); err == nil {
		t.Fatal("a parked execution is not runnable")
	}
	a, err := repo.CreateApproval(ctx, agent.Approval{ExecutionID: ex.ID, UserID: u.ID, ToolCallID: "c1", ToolName: "echo",
		Arguments: json.RawMessage(`{"a":1}`), ArgsHash: "h", ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil || a.Status != agent.ApprovalPending {
		t.Fatal(err)
	}
	list, total, _ := repo.ListApprovals(ctx, u.ID, agent.ApprovalPending, pagination.Params{Page: 1, PerPage: 10})
	if total != 1 || list[0].ID != a.ID {
		t.Fatalf("%+v", list)
	}
	if d, ok, _ := repo.DecideApproval(ctx, a.ID, agent.ApprovalApproved, ""); !ok || d.DecidedAt == nil {
		t.Fatal("decide")
	}
	if _, ok, _ := repo.DecideApproval(ctx, a.ID, agent.ApprovalRejected, ""); ok {
		t.Fatal("a decision is final")
	}
	if r, ok, _ := repo.ResumeParked(ctx, ex.ID); !ok || r.Status != agent.StatusRunning || r.CurrentStep != "resuming" {
		t.Fatalf("resume: %+v", r)
	}
	if _, err := repo.AcquireLease(ctx, ex.ID, "B", time.Minute); err != nil {
		t.Fatalf("resumed execution must be runnable: %v", err)
	}

	// Stale detection and recovery bookkeeping.
	if _, err := pool.Exec(ctx, `UPDATE agent_executions SET lease_until = now() - interval '1 minute' WHERE id = $1`, ex.ID); err != nil {
		t.Fatal(err)
	}
	stale, _ := repo.ListStale(ctx, time.Minute, 100)
	found := false
	for _, s := range stale {
		found = found || s.ID == ex.ID
	}
	if !found {
		t.Fatal("expired lease not listed as stale")
	}
	// Cancel: the idle (expired) execution is finished at once.
	if _, ok, _ := repo.RequestCancel(ctx, ex.ID); !ok {
		t.Fatal("request cancel")
	}
	if c, ok, _ := repo.CancelIdle(ctx, ex.ID); !ok || c.Status != agent.StatusCancelled || c.CompletedAt == nil {
		t.Fatalf("%+v", c)
	}

	// Events are ordered and paged.
	for i := 0; i < 3; i++ {
		if _, err := repo.InsertEvent(ctx, ex.ID, "status", json.RawMessage(`{"i":1}`)); err != nil {
			t.Fatal(err)
		}
	}
	evs, _ := repo.ListEvents(ctx, ex.ID, 0, 2)
	more, _ := repo.ListEvents(ctx, ex.ID, evs[1].ID, 10)
	if len(evs) != 2 || len(more) != 1 || more[0].ID <= evs[1].ID {
		t.Fatalf("%v %v", evs, more)
	}

	// Approval expiry.
	a2, _ := repo.CreateApproval(ctx, agent.Approval{ExecutionID: ex.ID, UserID: u.ID, ToolCallID: "c2", ToolName: "echo",
		Arguments: json.RawMessage(`{}`), ArgsHash: "h", ExpiresAt: time.Now().Add(-time.Second)})
	expired, _ := repo.ExpireApprovals(ctx, 100)
	hit := false
	for _, e := range expired {
		hit = hit || (e.ID == a2.ID && e.Status == agent.ApprovalExpired)
	}
	if !hit {
		t.Fatal("approval not expired")
	}

	// Conversation summary and cascade delete.
	if err := repo.SaveSummary(ctx, conv.ID, "sum", asst.Seq); err != nil {
		t.Fatal(err)
	}
	if c, _ := repo.GetConversation(ctx, conv.ID); c.Summary != "sum" || !c.HasSummary || c.SummaryUpto != asst.Seq {
		t.Fatalf("%+v", c)
	}
	if err := repo.DeleteConversation(ctx, conv.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetExecution(ctx, ex.ID); !apperr.Is(err, "not_found") {
		t.Fatal("executions must cascade")
	}
}

func TestAgentMemoryRepository(t *testing.T) {
	repo := agent.NewRepository(pool)
	u, other := newUser(t), newUser(t)
	mk := func(userID uuid.UUID, content string, exp *time.Time) agent.Memory {
		m, err := repo.CreateMemory(ctx, agent.Memory{UserID: userID, Kind: "fact", Content: content, ExpiresAt: exp,
			Origin: agent.MemoryOriginUser, Status: agent.MemoryActive})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	past := time.Now().Add(-time.Hour)
	city := mk(u.ID, "Живёт в Казани и работает инженером", nil)
	mk(u.ID, "Любит короткие ответы", nil)
	mk(u.ID, "Временный факт про Казань", &past)
	mk(other.ID, "Тоже живёт в Казани", nil)

	// The query is built like MemoryManager does: OR of prefixes.
	got, err := repo.SearchMemories(ctx, u.ID, "казан:* | инжен:*", 10)
	if err != nil || len(got) != 1 || got[0].ID != city.ID {
		t.Fatalf("FTS (Russian, prefix, user-isolated, not expired): %+v %v", got, err)
	}
	recent, _ := repo.SearchMemories(ctx, u.ID, "", 10)
	if len(recent) != 2 {
		t.Fatalf("expired memories must be hidden: %d", len(recent))
	}
	if m, ok, _ := repo.FindMemoryByContent(ctx, u.ID, "любит КОРОТКИЕ ответы"); !ok || m.UserID != u.ID {
		t.Fatal("case-insensitive dedupe lookup")
	}
	if n, _ := repo.CountMemories(ctx, u.ID); n != 2 {
		t.Fatalf("count %d", n)
	}
	if n, _ := repo.DeleteExpiredMemories(ctx); n < 1 {
		t.Fatal("cleanup")
	}
	list, total, _ := repo.ListMemories(ctx, u.ID, "казан", pagination.Params{Page: 1, PerPage: 10})
	if total != 1 || list[0].ID != city.ID {
		t.Fatalf("%+v", list)
	}

	// An agent proposal stays out of search and count until the user approves
	// it; approving a replacement drops the entry it supersedes.
	proposal, err := repo.CreateMemory(ctx, agent.Memory{UserID: u.ID, Kind: "fact", Content: "Update: живёт в Москве",
		Origin: agent.MemoryOriginAgent, Status: agent.MemoryPending, ReplacesID: &city.ID})
	if err != nil || proposal.Status != agent.MemoryPending || proposal.ReviewedAt != nil {
		t.Fatalf("%+v %v", proposal, err)
	}
	if got, _ := repo.SearchMemories(ctx, u.ID, "москв:*", 10); len(got) != 0 {
		t.Fatalf("pending proposal is searchable: %+v", got)
	}
	if n, _ := repo.CountMemories(ctx, u.ID); n != 2 {
		t.Fatalf("pending proposal counts against the quota: %d", n)
	}
	if _, ok, _ := repo.ApproveMemory(ctx, other.ID, proposal.ID); ok {
		t.Fatal("a foreign user must not approve a proposal")
	}
	if _, ok, _ := repo.ApproveMemory(ctx, u.ID, proposal.ID); !ok {
		t.Fatal("approve")
	}
	if _, ok, _ := repo.ApproveMemory(ctx, u.ID, proposal.ID); ok {
		t.Fatal("approving twice must report not found")
	}
	got, _ = repo.SearchMemories(ctx, u.ID, "москв:*", 10)
	if len(got) != 1 || got[0].ID != proposal.ID {
		t.Fatalf("approved proposal: %+v", got)
	}
	if _, err := repo.GetMemory(ctx, city.ID); !apperr.Is(err, "not_found") {
		t.Fatalf("replaced entry must be dropped: %v", err)
	}
	rejected, err := repo.CreateMemory(ctx, agent.Memory{UserID: u.ID, Kind: "fact", Content: "rejected fact",
		Origin: agent.MemoryOriginAgent, Status: agent.MemoryPending})
	if err != nil {
		t.Fatal(err)
	}
	if out, ok, _ := repo.RejectMemory(ctx, u.ID, rejected.ID); !ok || out.Status != agent.MemoryRejected {
		t.Fatalf("%+v", out)
	}
	if got, _ := repo.SearchMemories(ctx, u.ID, "rejected:*", 10); len(got) != 0 {
		t.Fatalf("rejected proposal is searchable: %+v", got)
	}

	// A pending rewrite dies with the entry it targets: approving it after a
	// delete would recreate the forgotten text.
	target, err := repo.CreateMemory(ctx, agent.Memory{UserID: u.ID, Kind: "fact", Content: "Секрет компании",
		Origin: agent.MemoryOriginUser, Status: agent.MemoryActive})
	if err != nil {
		t.Fatal(err)
	}
	rewrite, err := repo.CreateMemory(ctx, agent.Memory{UserID: u.ID, Kind: "fact", Content: "Секрет компании v2",
		Origin: agent.MemoryOriginAgent, Status: agent.MemoryPending, ReplacesID: &target.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteMemory(ctx, u.ID, target.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetMemory(ctx, rewrite.ID); !apperr.Is(err, "not_found") {
		t.Fatalf("pending rewrite must be dropped with its target: %v", err)
	}
	if _, ok, _ := repo.ApproveMemory(ctx, u.ID, rewrite.ID); ok {
		t.Fatal("a dropped rewrite must not be approvable")
	}

	// Concurrent proposals of the same text collapse into one review item.
	tea, err := repo.CreateMemory(ctx, agent.Memory{UserID: u.ID, Kind: "fact", Content: "Любит зелёный чай",
		Origin: agent.MemoryOriginAgent, Status: agent.MemoryPending})
	if err != nil {
		t.Fatal(err)
	}
	teaAgain, err := repo.CreateMemory(ctx, agent.Memory{UserID: u.ID, Kind: "preference", Content: "любит ЗЕЛЁНЫЙ чай",
		Origin: agent.MemoryOriginAgent, Status: agent.MemoryPending})
	if err != nil || teaAgain.ID != tea.ID {
		t.Fatalf("pending content must be unique: %+v %v", teaAgain, err)
	}

	// A rewrite must not fold into a pending proposal that belongs to another
	// entry: approving that proposal would edit the wrong memory.
	alpha, err := repo.CreateMemory(ctx, agent.Memory{UserID: u.ID, Kind: "fact", Content: "Живёт в Казани",
		Origin: agent.MemoryOriginUser, Status: agent.MemoryActive})
	if err != nil {
		t.Fatal(err)
	}
	beta, err := repo.CreateMemory(ctx, agent.Memory{UserID: u.ID, Kind: "fact", Content: "Живёт в Самаре",
		Origin: agent.MemoryOriginUser, Status: agent.MemoryActive})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateMemory(ctx, agent.Memory{UserID: u.ID, Kind: "fact", Content: "Живёт в Туле",
		Origin: agent.MemoryOriginAgent, Status: agent.MemoryPending, ReplacesID: &beta.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateMemory(ctx, agent.Memory{UserID: u.ID, Kind: "fact", Content: "живёт в туле",
		Origin: agent.MemoryOriginAgent, Status: agent.MemoryPending, ReplacesID: &alpha.ID}); !errors.Is(err, agent.ErrPendingDuplicate) {
		t.Fatalf("a rewrite colliding with another target's proposal: %v", err)
	}
	if out, err := repo.GetMemory(ctx, alpha.ID); err != nil || out.Content != "Живёт в Казани" {
		t.Fatalf("the rejected rewrite changed its target: %+v %v", out, err)
	}
}

func TestAgentMemoryPendingLookupsAndSiblings(t *testing.T) {
	repo := agent.NewRepository(pool)
	u := newUser(t)
	base, err := repo.CreateMemory(ctx, agent.Memory{UserID: u.ID, Kind: "fact", Content: "Живёт в Казани",
		Origin: agent.MemoryOriginUser, Status: agent.MemoryActive})
	if err != nil {
		t.Fatal(err)
	}
	first, err := repo.CreateMemory(ctx, agent.Memory{UserID: u.ID, Kind: "fact", Content: "Живёт в Москве",
		Origin: agent.MemoryOriginAgent, Status: agent.MemoryPending, ReplacesID: &base.ID})
	if err != nil {
		t.Fatal(err)
	}
	second, err := repo.CreateMemory(ctx, agent.Memory{UserID: u.ID, Kind: "fact", Content: "Живёт в Самаре",
		Origin: agent.MemoryOriginAgent, Status: agent.MemoryPending, ReplacesID: &base.ID})
	if err != nil {
		t.Fatal(err)
	}
	standalone, err := repo.CreateMemory(ctx, agent.Memory{UserID: u.ID, Kind: "preference", Content: "Любит краткие ответы",
		Origin: agent.MemoryOriginAgent, Status: agent.MemoryPending})
	if err != nil {
		t.Fatal(err)
	}

	if m, ok, err := repo.FindPendingMemoryByContent(ctx, u.ID, "любит КРАТКИЕ ответы"); err != nil || !ok || m.ID != standalone.ID {
		t.Fatalf("content lookup: %+v %v %v", m, ok, err)
	}
	if m, ok, err := repo.FindPendingMemoryByTarget(ctx, u.ID, base.ID); err != nil || !ok ||
		(m.ID != first.ID && m.ID != second.ID) {
		t.Fatalf("target lookup: %+v %v %v", m, ok, err)
	}
	if n, err := repo.CountPendingMemories(ctx, u.ID); err != nil || n != 3 {
		t.Fatalf("pending count: %d %v", n, err)
	}

	// Approving one of two proposals for the same entry supersedes the other.
	approved, ok, err := repo.ApproveMemory(ctx, u.ID, first.ID)
	if err != nil || !ok {
		t.Fatalf("%+v %v", approved, err)
	}
	if approved.ReplacesID != nil || approved.Status != agent.MemoryActive {
		t.Fatalf("the deleted target must be cleared on the returned row: %+v", approved)
	}
	lost, err := repo.GetMemory(ctx, second.ID)
	if err != nil || lost.Status != agent.MemoryRejected || lost.ReviewedAt == nil {
		t.Fatalf("sibling: %+v %v", lost, err)
	}
	if _, err := repo.GetMemory(ctx, base.ID); !apperr.Is(err, "not_found") {
		t.Fatalf("superseded entry must be dropped: %v", err)
	}
	if m, ok, err := repo.FindPendingMemoryByTarget(ctx, u.ID, base.ID); err != nil || ok {
		t.Fatalf("no pending proposal must remain for the target: %+v %v %v", m, ok, err)
	}
	if n, err := repo.CountPendingMemories(ctx, u.ID); err != nil || n != 1 {
		t.Fatalf("pending count after approval: %d %v", n, err)
	}

	// A pending proposal can be rewritten, but an approval or rejection makes
	// the guard fail so the agent cannot edit an already reviewed entry.
	pending, err := repo.CreateMemory(ctx, agent.Memory{UserID: u.ID, Kind: "fact", Content: "Pending rewrite",
		Origin: agent.MemoryOriginAgent, Status: agent.MemoryPending})
	if err != nil {
		t.Fatal(err)
	}
	pending.Content = "Pending rewrite v2"
	if out, ok, err := repo.UpdatePendingMemory(ctx, pending); err != nil || !ok || out.Content != "Pending rewrite v2" {
		t.Fatalf("update pending: %+v %v %v", out, ok, err)
	}
	if _, ok, _ := repo.RejectMemory(ctx, u.ID, pending.ID); !ok {
		t.Fatal("reject")
	}
	pending.Content = "Sneaky edit"
	if _, ok, err := repo.UpdatePendingMemory(ctx, pending); err != nil || ok {
		t.Fatalf("reviewed proposal must not be editable: %v %v", ok, err)
	}
	if got, _ := repo.GetMemory(ctx, pending.ID); got.Content != "Pending rewrite v2" {
		t.Fatalf("rejected proposal was rewritten: %+v", got)
	}
}

// ---- two "processes" sharing Postgres and Redis ----

type blockingModel struct {
	mu    sync.Mutex
	calls int
	reply func(ctx context.Context, n int, req ai.Request) (*ai.Response, error)
}

func (m *blockingModel) Step(ctx context.Context, req ai.Request, _ func(string)) (*ai.Response, error) {
	m.mu.Lock()
	n := m.calls
	m.calls++
	m.mu.Unlock()
	return m.reply(ctx, n, req)
}
func (m *blockingModel) RecordUsage(_ context.Context, _ *reqctx.Principal, model, _ string, u ai.Usage) ai.UsageInfo {
	return ai.UsageInfo{Model: model, InputTokens: u.InputTokens, OutputTokens: u.OutputTokens}
}
func (m *blockingModel) CheckLimit(context.Context, *reqctx.Principal) error { return nil }
func (m *blockingModel) ChatProvider() ai.Provider                           { return &ai.Mock{} }
func (m *blockingModel) MaxTokens() int                                      { return 256 }

type allPerms struct{}

func (allPerms) Effective(context.Context, uuid.UUID) (map[string]struct{}, error) {
	return map[string]struct{}{agent.PermUse: {}, "ai:use": {}}, nil
}

func newAgentProcess(t *testing.T, ps pubsub.PubSub, model agent.Model, reg *tools.Registry) *agent.Service {
	t.Helper()
	cfg := agent.DefaultConfig()
	svc := agent.NewService(agent.Deps{Repo: agent.NewRepository(pool), Model: model, Tools: reg, PubSub: ps,
		Perms: allPerms{}, Audit: audit.NewMemory(), Config: cfg})
	svc.Manager().LeaseTTL = 600 * time.Millisecond
	svc.Events().PollInterval = 50 * time.Millisecond
	t.Cleanup(func() { svc.Manager().Shutdown(5 * time.Second) })
	return svc
}

func redisHub(t *testing.T) *pubsub.Hub {
	t.Helper()
	hub := pubsub.NewHub(newRedis(t))
	c, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	go hub.Run(c)
	time.Sleep(100 * time.Millisecond) // let the bridge subscribe
	return hub
}

func callOnce(name string) func(context.Context, int, ai.Request) (*ai.Response, error) {
	return func(_ context.Context, _ int, req ai.Request) (*ai.Response, error) {
		for i := len(req.Messages) - 1; i >= 0; i-- {
			if req.Messages[i].Role == ai.RoleTool {
				return &ai.Response{Content: "final: " + req.Messages[i].Content, Model: "m", FinishReason: "stop"}, nil
			}
		}
		return &ai.Response{Model: "m", FinishReason: "tool_calls",
			ToolCalls: []ai.ToolCall{{ID: "call-1", Name: name, Arguments: json.RawMessage(`{}`)}}}, nil
	}
}

// A process dies while a tool runs: another process recovers the execution
// from its checkpoint, reports the interrupted call instead of repeating it,
// and the dead process cannot write a late result.
func TestAgentRecoveryAcrossProcesses(t *testing.T) {
	u := newUser(t)
	p := reqctx.NewPrincipal(u.ID, "", agent.PermUse, "ai:use")
	release := make(chan struct{})
	var runs atomic.Int32
	reg := tools.NewRegistry()
	reg.MustRegister(tools.Tool{Name: "stubborn", Permission: "ai:use", Timeout: time.Minute,
		Handler: func(context.Context, json.RawMessage) (string, error) {
			runs.Add(1)
			<-release // ignores cancellation, like a hung external call
			return "late result", nil
		}})
	hubA, hubB := redisHub(t), redisHub(t)
	a := newAgentProcess(t, hubA, &blockingModel{reply: callOnce("stubborn")}, reg)
	b := newAgentProcess(t, hubB, &blockingModel{reply: callOnce("stubborn")}, reg)

	ex, err := a.Chat(ctx, p, agent.ChatRequest{Message: "go", Mode: agent.ModeDirect})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "tool started", func() bool { return runs.Load() == 1 })
	// Process A "dies": its lease is taken away as if it had expired.
	if _, err := pool.Exec(ctx, `UPDATE agent_executions SET lease_owner = 'dead', lease_until = now() - interval '1 minute' WHERE id = $1`, ex.ID); err != nil {
		t.Fatal(err)
	}
	// A stream opened on A follows events produced by B (Redis pub/sub).
	var streamed []string
	var smu sync.Mutex
	streamDone := make(chan struct{})
	go func() {
		defer close(streamDone)
		sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		_ = a.Tail(sctx, ex.ID, 0, func(ev agent.Event) error {
			smu.Lock()
			streamed = append(streamed, ev.Type)
			smu.Unlock()
			return nil
		})
	}()
	b.Manager().Recover(ctx)
	res := waitFinal(t, b, p, ex.ID)
	if res.Execution.Status != agent.StatusCompleted || res.Execution.Attempts < 2 {
		t.Fatalf("%+v", res.Execution)
	}
	if len(res.ToolCalls) != 1 || !res.ToolCalls[0].IsError || runs.Load() != 1 {
		t.Fatalf("the interrupted call must not run twice: %+v runs=%d", res.ToolCalls, runs.Load())
	}
	close(release) // A's tool finally returns; its result must be refused.
	time.Sleep(200 * time.Millisecond)
	msgs, _ := agent.NewRepository(pool).ExecutionMessages(ctx, ex.ID)
	results := 0
	for _, m := range msgs {
		if m.Role == agent.RoleTool {
			results++
		}
	}
	if results != 1 {
		t.Fatalf("exactly one result per call, got %d", results)
	}
	<-streamDone
	smu.Lock()
	defer smu.Unlock()
	if len(streamed) == 0 || streamed[len(streamed)-1] != agent.EventDone {
		t.Fatalf("cross-process stream: %v", streamed)
	}
}

// Cancel reaches the process running the execution, with Redis (pub/sub
// signal) and without it (DB flag checked by the lease heartbeat).
func TestAgentCancelAcrossProcesses(t *testing.T) {
	for _, withRedis := range []bool{true, false} {
		name := "without-redis"
		if withRedis {
			name = "with-redis"
		}
		t.Run(name, func(t *testing.T) {
			u := newUser(t)
			p := reqctx.NewPrincipal(u.ID, "", agent.PermUse, "ai:use")
			hang := func(ctx context.Context, _ int, _ ai.Request) (*ai.Response, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			var psA, psB pubsub.PubSub = pubsub.NewHub(nil), pubsub.NewHub(nil)
			if withRedis {
				psA, psB = redisHub(t), redisHub(t)
			}
			a := newAgentProcess(t, psA, &blockingModel{reply: hang}, tools.NewRegistry())
			b := newAgentProcess(t, psB, &blockingModel{reply: hang}, tools.NewRegistry())
			ex, err := a.Chat(ctx, p, agent.ChatRequest{Message: "think", Mode: agent.ModeDirect})
			if err != nil {
				t.Fatal(err)
			}
			repo := agent.NewRepository(pool)
			eventually(t, "running", func() bool {
				e, _ := repo.GetExecution(ctx, ex.ID)
				return e.CurrentStep == "model"
			})
			start := time.Now()
			if _, err := b.Cancel(ctx, p, ex.ID); err != nil {
				t.Fatal(err)
			}
			res := waitFinal(t, b, p, ex.ID)
			if res.Execution.Status != agent.StatusCancelled {
				t.Fatalf("%+v", res.Execution)
			}
			if withRedis && time.Since(start) > 500*time.Millisecond {
				t.Fatalf("pub/sub cancel took %s", time.Since(start))
			}
		})
	}
}

func waitFinal(t *testing.T, svc *agent.Service, p *reqctx.Principal, id uuid.UUID) agent.ChatResponse {
	t.Helper()
	var res agent.ChatResponse
	eventually(t, "execution finished", func() bool {
		r, err := svc.Result(ctx, p, id)
		res = r
		return err == nil && agent.IsTerminal(r.Execution.Status)
	})
	return res
}
