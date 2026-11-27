package ai

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"boilerplate/internal/modules/jobs"
	"boilerplate/internal/platform/cache"
	"boilerplate/internal/platform/metrics"
	"boilerplate/internal/platform/sse"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
	"boilerplate/internal/shared/testutil"
	"boilerplate/internal/shared/tools"
)

// ---- fakes ----

type fakeUsage struct {
	mu   sync.Mutex
	rows []Usage
	used int64
}

func (f *fakeUsage) Insert(_ context.Context, _ *uuid.UUID, _, _, _ string, u Usage, _ float64, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows = append(f.rows, u)
	f.used += int64(u.InputTokens + u.OutputTokens)
	return nil
}

func (f *fakeUsage) TokensSince(context.Context, uuid.UUID, time.Time) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.used, nil
}

func (f *fakeUsage) Summary(context.Context, uuid.UUID, time.Time) (int64, int64, int64, float64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return int64(len(f.rows)), f.used, 0, 0, nil
}

// scripted is a Provider that replays canned responses and records requests.
type scripted struct {
	mu        sync.Mutex
	steps     []func(req Request) (*Response, error)
	requests  []Request
	notReady  error
	streamGap time.Duration
}

func (s *scripted) Name() string  { return "scripted" }
func (s *scripted) Model() string { return "scripted-1" }
func (s *scripted) Ready() error  { return s.notReady }

func (s *scripted) next(req Request) (*Response, error) {
	s.mu.Lock()
	s.requests = append(s.requests, req)
	if len(s.steps) == 0 {
		s.mu.Unlock()
		return &Response{Content: "done", FinishReason: "stop", Usage: Usage{1, 1}}, nil
	}
	step := s.steps[0]
	if len(s.steps) > 1 {
		s.steps = s.steps[1:]
	}
	s.mu.Unlock() // run the step outside the lock so calls can overlap
	return step(req)
}

func (s *scripted) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func (s *scripted) Generate(ctx context.Context, req Request) (*Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.next(req)
}

func (s *scripted) Stream(ctx context.Context, req Request, onDelta func(string)) (*Response, error) {
	resp, err := s.next(req)
	if err != nil {
		return nil, err
	}
	for _, w := range strings.SplitAfter(resp.Content, " ") {
		if s.streamGap > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(s.streamGap):
			}
		}
		if w != "" {
			onDelta(w)
		}
	}
	return resp, nil
}

func (s *scripted) Embed(context.Context, []string) ([][]float32, Usage, error) {
	return nil, Usage{}, errors.New("not used")
}

func text(content string) func(Request) (*Response, error) {
	return func(Request) (*Response, error) {
		return &Response{Content: content, FinishReason: "stop", Usage: Usage{InputTokens: 10, OutputTokens: 5}}, nil
	}
}

func toolCall(name, args string) func(Request) (*Response, error) {
	return func(Request) (*Response, error) {
		return &Response{FinishReason: "tool_calls", Usage: Usage{InputTokens: 7, OutputTokens: 3}, ProviderData: "raw-" + name,
			ToolCalls: []ToolCall{{ID: "call-" + name, Name: name, Arguments: json.RawMessage(args)}}}, nil
	}
}

func fails(status int) func(Request) (*Response, error) {
	return func(Request) (*Response, error) {
		return nil, &ProviderError{Provider: "scripted", Status: status, Message: "boom"}
	}
}

type env struct {
	svc   *Service
	prov  *scripted
	usage *fakeUsage
	reg   *tools.Registry
	user  *reqctx.Principal
}

func newEnv(opt Options, steps ...func(Request) (*Response, error)) env {
	prov := &scripted{steps: steps}
	usage := &fakeUsage{}
	reg := tools.NewRegistry()
	reg.MustRegister(tools.Tool{Name: "add", Description: "adds", Permission: PermUse,
		Schema: json.RawMessage(`{"type":"object","properties":{"a":{"type":"integer"},"b":{"type":"integer"}}}`),
		Handler: func(_ context.Context, args json.RawMessage) (string, error) {
			var in struct{ A, B int }
			if err := json.Unmarshal(args, &in); err != nil {
				return "", err
			}
			return jsonInt(in.A + in.B), nil
		}})
	reg.MustRegister(tools.Tool{Name: "broken", Permission: PermUse,
		Handler: func(context.Context, json.RawMessage) (string, error) { return "", errors.New("disk on fire") }})
	reg.MustRegister(tools.Tool{Name: "admin_only", Permission: "mcp:execute",
		Handler: func(context.Context, json.RawMessage) (string, error) { return "secret", nil }})
	if opt.RetryBase == 0 {
		opt.RetryBase = time.Millisecond
	}
	svc := NewService(prov, NewMock(), reg, usage, cache.NewMemory(), metrics.New(), opt)
	return env{svc, prov, usage, reg, reqctx.NewPrincipal(uuid.New(), "u@example.com", PermUse)}
}

func jsonInt(n int) string { b, _ := json.Marshal(n); return string(b) }

func ask(content string) ChatRequest {
	return ChatRequest{Messages: []ChatMessage{{Role: RoleUser, Content: content}}}
}

func collect(events *[]Event) func(Event) { return func(e Event) { *events = append(*events, e) } }

func types(events []Event) string {
	var out []string
	for _, e := range events {
		out = append(out, e.Type)
	}
	return strings.Join(out, ",")
}

var ctx = context.Background()

// ---- orchestration ----

func TestRunToolLoop(t *testing.T) {
	e := newEnv(Options{}, toolCall("add", `{"a":2,"b":3}`), text("The sum is 5."))
	pre, err := e.svc.Prepare(ctx, e.user, ask("add 2 and 3"))
	if err != nil {
		t.Fatal(err)
	}
	var events []Event
	resp, err := e.svc.Run(ctx, pre, true, collect(&events))
	if err != nil {
		t.Fatal(err)
	}
	if got := types(events); got != "tool_call,tool_result,delta,delta,delta,delta,usage" {
		t.Fatalf("event order: %s", got)
	}
	if resp.Message.Content != "The sum is 5." || resp.FinishReason != "stop" {
		t.Fatalf("%+v", resp)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Content != "5" || resp.ToolCalls[0].IsError {
		t.Fatalf("tool trace: %+v", resp.ToolCalls)
	}
	// Usage is summed over both provider calls and recorded once.
	if resp.Usage.InputTokens != 17 || resp.Usage.OutputTokens != 8 || len(e.usage.rows) != 1 {
		t.Fatalf("usage: %+v rows=%d", resp.Usage, len(e.usage.rows))
	}
	// The second request carries the assistant tool call (with provider data) and the tool result.
	second := e.prov.requests[1].Messages
	if len(second) != 3 || second[1].Role != RoleAssistant || second[1].ProviderData != "raw-add" ||
		second[2].Role != RoleTool || second[2].ToolCallID != "call-add" || second[2].Content != "5" {
		t.Fatalf("history sent to the model: %+v", second)
	}
	// Tools visible to the model are filtered by permission.
	var names []string
	for _, td := range e.prov.requests[0].Tools {
		names = append(names, td.Name)
	}
	if strings.Join(names, ",") != "add,broken" {
		t.Fatalf("tools offered: %v", names)
	}
}

func TestRunToolFailureIsReportedToTheModel(t *testing.T) {
	e := newEnv(Options{}, toolCall("broken", `{}`), text("Sorry, that failed."))
	pre, _ := e.svc.Prepare(ctx, e.user, ask("go"))
	resp, err := e.svc.Run(ctx, pre, false, func(Event) {})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.ToolCalls[0].IsError || !strings.Contains(resp.ToolCalls[0].Content, "disk on fire") {
		t.Fatalf("%+v", resp.ToolCalls[0])
	}
	last := e.prov.requests[1].Messages[2]
	if !last.ToolError || !strings.Contains(last.Content, "disk on fire") {
		t.Fatalf("the model must see the failure: %+v", last)
	}
}

func TestRunRejectsToolsWithoutPermissionAndUnknownTools(t *testing.T) {
	e := newEnv(Options{}, toolCall("admin_only", `{}`), toolCall("ghost", `{}`), text("ok"))
	pre, _ := e.svc.Prepare(ctx, e.user, ask("go"))
	resp, err := e.svc.Run(ctx, pre, false, func(Event) {})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.ToolCalls) != 2 {
		t.Fatalf("%+v", resp.ToolCalls)
	}
	if !resp.ToolCalls[0].IsError || !strings.Contains(resp.ToolCalls[0].Content, "missing permission: mcp:execute") {
		t.Fatalf("a hallucinated call to a forbidden tool must be refused explicitly: %+v", resp.ToolCalls[0])
	}
	if !resp.ToolCalls[1].IsError || !strings.Contains(resp.ToolCalls[1].Content, "not found") {
		t.Fatalf("%+v", resp.ToolCalls[1])
	}
}

func TestRunStopsAtIterationLimit(t *testing.T) {
	e := newEnv(Options{MaxToolIters: 2}, toolCall("add", `{"a":1,"b":1}`)) // the model never stops calling tools
	pre, _ := e.svc.Prepare(ctx, e.user, ask("loop"))
	resp, err := e.svc.Run(ctx, pre, false, func(Event) {})
	if err != nil {
		t.Fatal(err)
	}
	if resp.FinishReason != "tool_limit" || len(resp.ToolCalls) != 2 || e.prov.calls() != 3 {
		t.Fatalf("finish=%s tools=%d calls=%d", resp.FinishReason, len(resp.ToolCalls), e.prov.calls())
	}
}

func TestToolsCanBeDisabled(t *testing.T) {
	e := newEnv(Options{}, text("plain"))
	off := false
	req := ask("hi")
	req.UseTools = &off
	pre, _ := e.svc.Prepare(ctx, e.user, req)
	_, _ = e.svc.Run(ctx, pre, false, func(Event) {})
	if len(e.prov.requests[0].Tools) != 0 {
		t.Fatal("tools must not be offered when use_tools=false")
	}
}

func TestSystemMessagesAreFoldedIntoTheSystemPrompt(t *testing.T) {
	e := newEnv(Options{}, text("ok"))
	req := ChatRequest{Messages: []ChatMessage{{Role: RoleSystem, Content: "Answer in French."}, {Role: RoleUser, Content: "hi"}}}
	pre, _ := e.svc.Prepare(ctx, e.user, req)
	_, _ = e.svc.Run(ctx, pre, false, func(Event) {})
	got := e.prov.requests[0]
	if !strings.Contains(got.System, "Answer in French.") || len(got.Messages) != 1 || got.Messages[0].Role != RoleUser {
		t.Fatalf("%+v", got)
	}
}

// ---- protection: retries, breaker, limits ----

func TestRetriesOnRetryableErrorsOnly(t *testing.T) {
	e := newEnv(Options{MaxRetries: 2}, fails(429), fails(503), text("finally"))
	resp, err := e.svc.Chat(ctx, e.user, ask("hi"))
	if err != nil || resp.Message.Content != "finally" || e.prov.calls() != 3 {
		t.Fatalf("resp=%+v err=%v calls=%d", resp, err, e.prov.calls())
	}
	e = newEnv(Options{MaxRetries: 2}, fails(400), text("never"))
	_, err = e.svc.Chat(ctx, e.user, ask("hi"))
	if !apperr.Is(err, "ai_bad_request") || e.prov.calls() != 1 {
		t.Fatalf("400 must not be retried: err=%v calls=%d", err, e.prov.calls())
	}
	e = newEnv(Options{MaxRetries: 1}, fails(500))
	_, err = e.svc.Chat(ctx, e.user, ask("hi"))
	if !apperr.Is(err, "ai_provider_error") || e.prov.calls() != 2 {
		t.Fatalf("retries must be bounded: err=%v calls=%d", err, e.prov.calls())
	}
	e = newEnv(Options{}, fails(401))
	if _, err = e.svc.Chat(ctx, e.user, ask("hi")); !apperr.Is(err, "ai_auth_failed") {
		t.Fatalf("401: %v", err)
	}
}

func TestStreamIsNotRetriedAfterOutputStarted(t *testing.T) {
	var n atomic.Int32
	e := newEnv(Options{MaxRetries: 3})
	e.prov.steps = nil
	failing := &midStreamFailure{scripted: e.prov, calls: &n}
	svc := NewService(failing, NewMock(), e.reg, e.usage, cache.NewMemory(), nil, Options{MaxRetries: 3, RetryBase: time.Millisecond})
	pre, _ := svc.Prepare(ctx, e.user, ask("hi"))
	var events []Event
	resp, err := svc.Run(ctx, pre, true, collect(&events))
	if !apperr.Is(err, "ai_provider_error") || n.Load() != 1 {
		t.Fatalf("a stream that already produced text must not be replayed: err=%v calls=%d", err, n.Load())
	}
	if resp.Message.Content != "partial " || types(events) != "delta" {
		t.Fatalf("partial output must be kept: %q %s", resp.Message.Content, types(events))
	}
}

type midStreamFailure struct {
	*scripted
	calls *atomic.Int32
}

func (m *midStreamFailure) Stream(_ context.Context, _ Request, onDelta func(string)) (*Response, error) {
	m.calls.Add(1)
	onDelta("partial ")
	return nil, &ProviderError{Provider: "scripted", Status: 502, Message: "connection reset"}
}

func TestCircuitBreakerOpensAndFailsFast(t *testing.T) {
	e := newEnv(Options{}, fails(500))
	for i := 0; i < 5; i++ {
		if _, err := e.svc.Chat(ctx, e.user, ask("hi")); !apperr.Is(err, "ai_provider_error") {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	before := e.prov.calls()
	_, err := e.svc.Chat(ctx, e.user, ask("hi"))
	ae := apperr.From(err)
	if ae.Code != "ai_unavailable" || ae.Status != 503 || ae.RetryAfter == 0 || e.prov.calls() != before {
		t.Fatalf("open breaker must reject without calling the provider: %+v calls=%d", ae, e.prov.calls()-before)
	}
	if e.svc.BreakerState() != "open" {
		t.Fatalf("state=%s", e.svc.BreakerState())
	}
}

func TestClientErrorsDoNotTripTheBreaker(t *testing.T) {
	e := newEnv(Options{}, fails(400))
	for i := 0; i < 10; i++ {
		_, _ = e.svc.Chat(ctx, e.user, ask("hi"))
	}
	if e.svc.BreakerState() != "closed" {
		t.Fatal("4xx must not open the breaker")
	}
}

func TestSemaphoreBoundsConcurrency(t *testing.T) {
	var cur, peak atomic.Int32
	e := newEnv(Options{MaxConcurrent: 2})
	e.prov.steps = []func(Request) (*Response, error){func(Request) (*Response, error) {
		n := cur.Add(1)
		for {
			if p := peak.Load(); n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		cur.Add(-1)
		return &Response{Content: "ok", FinishReason: "stop"}, nil
	}}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = e.svc.Generate(ctx, Request{}) }()
	}
	wg.Wait()
	if peak.Load() != 2 {
		t.Fatalf("peak concurrency = %d, want 2", peak.Load())
	}
}

func TestNotConfiguredAndDailyLimit(t *testing.T) {
	e := newEnv(Options{})
	e.prov.notReady = NotConfigured("openai_compat", "set AI_API_KEY")
	_, err := e.svc.Chat(ctx, e.user, ask("hi"))
	ae := apperr.From(err)
	if ae.Code != "ai_not_configured" || ae.Status != http.StatusServiceUnavailable || !strings.Contains(ae.Message, "AI_API_KEY") {
		t.Fatalf("%+v", ae)
	}
	if e.prov.calls() != 0 {
		t.Fatal("an unconfigured provider must not be called")
	}

	e = newEnv(Options{DailyTokenLimit: 20}, text("a"), text("b"))
	if _, err := e.svc.Chat(ctx, e.user, ask("one")); err != nil { // uses 15 tokens
		t.Fatal(err)
	}
	if _, err := e.svc.Chat(ctx, e.user, ask("two")); err != nil { // 15 < 20, still allowed
		t.Fatal(err)
	}
	_, err = e.svc.Chat(ctx, e.user, ask("three"))
	ae = apperr.From(err)
	if ae.Code != "ai_daily_limit" || ae.Status != 429 || ae.RetryAfter <= 0 {
		t.Fatalf("%+v", ae)
	}
	sum, _ := e.svc.Usage(ctx, e.user)
	if sum.TokensRemaining != 0 || sum.RequestsToday != 2 || sum.Provider != "scripted" {
		t.Fatalf("%+v", sum)
	}
}

func TestResponseCache(t *testing.T) {
	e := newEnv(Options{CacheTTL: time.Minute}, text("cached answer"))
	off := false
	req := ask("same question")
	req.UseTools = &off
	a, _ := e.svc.Chat(ctx, e.user, req)
	b, _ := e.svc.Chat(ctx, e.user, req)
	if a.Message.Content != b.Message.Content || e.prov.calls() != 1 {
		t.Fatalf("identical requests must hit the cache: calls=%d", e.prov.calls())
	}
	if b.Usage.InputTokens != 0 {
		t.Fatal("a cache hit must not be billed")
	}
	other := ask("different question")
	other.UseTools = &off
	_, _ = e.svc.Chat(ctx, e.user, other)
	if e.prov.calls() != 2 {
		t.Fatal("different requests must not share a cache entry")
	}
	_, _ = e.svc.Chat(ctx, e.user, ask("same question")) // tools on: not cacheable
	if e.prov.calls() != 3 {
		t.Fatal("requests with tools must bypass the cache")
	}
}

type fakeRetriever struct{ cites []Citation }

func (f fakeRetriever) Retrieve(context.Context, *reqctx.Principal, string, string, int) ([]Citation, error) {
	return f.cites, nil
}

func TestRAGContextAndCitations(t *testing.T) {
	e := newEnv(Options{}, text("28 days [1]"))
	req := ask("how long is vacation?")
	req.UseRAG = true
	withRAG := reqctx.NewPrincipal(e.user.UserID, e.user.Email, PermUse, PermRAGRead)
	if _, err := e.svc.Prepare(ctx, withRAG, req); !apperr.Is(err, "rag_disabled") {
		t.Fatalf("use_rag without RAG: %v", err)
	}
	e.svc.SetRetriever(fakeRetriever{})
	if _, err := e.svc.Prepare(ctx, e.user, req); !apperr.Is(err, "forbidden") {
		t.Fatalf("use_rag without rag:read: %v", err)
	}
	e.user = reqctx.NewPrincipal(e.user.UserID, e.user.Email, PermUse, PermRAGRead)
	e.svc.SetRetriever(fakeRetriever{[]Citation{{DocumentName: "handbook.md", Content: "Vacation is 28 days.", Snippet: "Vacation is 28 days.", Score: 0.9}}})
	pre, err := e.svc.Prepare(ctx, e.user, req)
	if err != nil {
		t.Fatal(err)
	}
	var events []Event
	resp, _ := e.svc.Run(ctx, pre, true, collect(&events))
	if events[0].Type != EventCitations || len(resp.Citations) != 1 {
		t.Fatalf("citations must be emitted first: %s", types(events))
	}
	sys := e.prov.requests[0].System
	if !strings.Contains(sys, "[1] (handbook.md)") || !strings.Contains(sys, "Vacation is 28 days.") {
		t.Fatalf("context missing from the system prompt:\n%s", sys)
	}
	b, _ := json.Marshal(resp.Citations[0])
	if strings.Contains(string(b), `"Content"`) {
		t.Fatalf("full chunk content must not be serialised: %s", b)
	}
}

func TestBatchJob(t *testing.T) {
	e := newEnv(Options{}, text("A1"), text("A2"))
	if errs := (&BatchRequest{}).Validate(); errs["prompts"] == "" {
		t.Fatal("empty batch accepted")
	}
	results, err := runBatch(t, e, []string{"q1", "q2"})
	if err != nil {
		t.Fatal(err)
	}
	if results != `[{"prompt":"q1","content":"A1"},{"prompt":"q2","content":"A2"}]` {
		t.Fatalf("results: %s", results)
	}
}

// ---- validation ----

func TestChatRequestValidation(t *testing.T) {
	hot := 3.0
	cases := map[string]ChatRequest{
		"empty":              {},
		"bad role":           {Messages: []ChatMessage{{Role: "tool", Content: "x"}}},
		"ends with reply":    {Messages: []ChatMessage{{Role: RoleUser, Content: "x"}, {Role: RoleAssistant, Content: "y"}}},
		"empty last message": {Messages: []ChatMessage{{Role: RoleUser, Content: ""}}},
		"too long":           {Messages: []ChatMessage{{Role: RoleUser, Content: strings.Repeat("x", maxMessageChars+1)}}},
		"temperature":        {Messages: []ChatMessage{{Role: RoleUser, Content: "x"}}, Temperature: &hot},
		"schema":             {Messages: []ChatMessage{{Role: RoleUser, Content: "x"}}, ResponseSchema: json.RawMessage(`[1]`)},
	}
	for name, req := range cases {
		if errs := req.Validate(); len(errs) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
	ok := ask("hello")
	if errs := ok.Validate(); len(errs) != 0 {
		t.Fatalf("valid request rejected: %v", errs)
	}
}

// ---- mock provider ----

func TestMockProvider(t *testing.T) {
	m := &Mock{}
	defs := []ToolDef{{Name: "demo__time"}, {Name: "add"}}
	user := func(s string) []Message { return []Message{{Role: RoleUser, Content: s}} }

	r, _ := m.Generate(ctx, Request{Messages: user("hello")})
	if r.Content != "Mock answer to: hello" || r.Usage.OutputTokens == 0 {
		t.Fatalf("%+v", r)
	}
	r2, _ := m.Generate(ctx, Request{Messages: user("hello")})
	if r2.Content != r.Content {
		t.Fatal("mock must be deterministic")
	}
	r, _ = m.Generate(ctx, Request{Messages: user("Который час?"), Tools: defs})
	if len(r.ToolCalls) != 1 || r.ToolCalls[0].Name != "demo__time" || r.FinishReason != "tool_calls" {
		t.Fatalf("time question must call the time tool: %+v", r)
	}
	r, _ = m.Generate(ctx, Request{Messages: user(`/tool add {"a":1,"b":2}`), Tools: defs})
	if len(r.ToolCalls) != 1 || string(r.ToolCalls[0].Arguments) != `{"a":1,"b":2}` {
		t.Fatalf("%+v", r)
	}
	r, _ = m.Generate(ctx, Request{Messages: user(`/tool nope {}`), Tools: defs})
	if len(r.ToolCalls) != 0 || !strings.Contains(r.Content, "not available") {
		t.Fatalf("%+v", r)
	}
	r, _ = m.Generate(ctx, Request{Messages: append(user("x"), Message{Role: RoleTool, Content: "42"})})
	if r.Content != "Tool result: 42" {
		t.Fatalf("%+v", r)
	}
	if _, err := m.Generate(ctx, Request{Messages: user("/fail")}); err == nil {
		t.Fatal("/fail must fail")
	}
	r, _ = m.Generate(ctx, Request{Messages: user("x"), System: ragPrompt([]Citation{{DocumentName: "a.md", Content: "Cats sleep a lot."}})})
	if !strings.Contains(r.Content, "Cats sleep a lot.") || !strings.Contains(r.Content, "[1]") {
		t.Fatalf("%+v", r)
	}
	r, _ = m.Generate(ctx, Request{Messages: user("two words"), JSONSchema: json.RawMessage(`{"properties":{"label":{"type":"string","enum":["x","y"]},"n":{"type":"integer"},"ok":{"type":"boolean"}}}`)})
	var obj map[string]any
	if json.Unmarshal([]byte(r.Content), &obj) != nil || obj["label"] != "x" || obj["n"] != 2.0 || obj["ok"] != true {
		t.Fatalf("structured output: %s", r.Content)
	}

	var deltas []string
	r, _ = m.Stream(ctx, Request{Messages: user("a b c")}, func(s string) { deltas = append(deltas, s) })
	if strings.Join(deltas, "") != r.Content || len(deltas) < 3 {
		t.Fatalf("stream deltas %v must add up to %q", deltas, r.Content)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := m.Stream(cctx, Request{Messages: user("a b")}, func(string) {}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled stream: %v", err)
	}
}

func cosine(a, b []float32) float64 {
	var dot float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
	}
	return dot
}

func TestMockEmbeddingsAreMeaningful(t *testing.T) {
	m := &Mock{}
	vecs, usage, err := m.Embed(ctx, []string{
		"The vacation policy grants 28 days of paid leave.",
		"How many vacation days do employees get?",
		"Kubernetes pods are scheduled onto nodes.",
		"",
	})
	if err != nil || len(vecs) != 4 || usage.InputTokens == 0 {
		t.Fatal(err)
	}
	for i, v := range vecs {
		if len(v) != mockEmbedDims {
			t.Fatalf("vector %d has %d dims", i, len(v))
		}
		if n := cosine(v, v); n < 0.999 || n > 1.001 {
			t.Fatalf("vector %d is not normalised: %f", i, n)
		}
	}
	related, unrelated := cosine(vecs[0], vecs[1]), cosine(vecs[2], vecs[1])
	if related <= unrelated || related < 0.2 {
		t.Fatalf("related=%.3f must beat unrelated=%.3f", related, unrelated)
	}
	again, _, _ := m.Embed(ctx, []string{"The vacation policy grants 28 days of paid leave."})
	if cosine(again[0], vecs[0]) < 0.999 {
		t.Fatal("embeddings must be deterministic")
	}
}

// ---- HTTP + SSE ----

func (e env) router(p *reqctx.Principal, maxStreams int) http.Handler {
	h := NewHandler(e.svc, nil, sse.NewLimiter(maxStreams, nil))
	pass := func(next http.Handler) http.Handler { return next }
	return testutil.Router(p, func(r chi.Router) { h.Routes(r, pass); h.StreamRoutes(r, pass) })
}

type frame struct {
	Event string
	Data  map[string]any
}

func readFrames(t *testing.T, body *bufio.Scanner) (frames []frame, pings int) {
	t.Helper()
	var cur frame
	for body.Scan() {
		line := body.Text()
		switch {
		case line == ": ping":
			pings++
		case strings.HasPrefix(line, "event: "):
			cur.Event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &cur.Data); err != nil {
				t.Fatalf("data is not JSON: %q", line)
			}
		case line == "" && cur.Event != "":
			frames = append(frames, cur)
			cur = frame{}
		}
	}
	return frames, pings
}

func post(t *testing.T, url, body string) *http.Response {
	t.Helper()
	res, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestHTTPStreamEventFormat(t *testing.T) {
	e := newEnv(Options{}, toolCall("add", `{"a":2,"b":2}`), text("It is 4."))
	srv := httptest.NewServer(e.router(e.user, 3))
	defer srv.Close()
	res := post(t, srv.URL+"/ai/chat/stream", `{"messages":[{"role":"user","content":"2+2?"}]}`)
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") || res.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("status=%d headers=%v", res.StatusCode, res.Header)
	}
	frames, _ := readFrames(t, bufio.NewScanner(res.Body))
	var seq []string
	var textOut string
	for _, f := range frames {
		seq = append(seq, f.Event)
		if f.Event == EventDelta {
			textOut += f.Data["text"].(string)
		}
	}
	if strings.Join(seq, ",") != "tool_call,tool_result,delta,delta,delta,usage,done" {
		t.Fatalf("sequence: %v", seq)
	}
	if textOut != "It is 4." {
		t.Fatalf("text: %q", textOut)
	}
	call, result, usage, done := frames[0].Data, frames[1].Data, frames[5].Data, frames[6].Data
	if call["id"] != "call-add" || call["name"] != "add" || call["arguments"].(map[string]any)["a"] != 2.0 {
		t.Fatalf("tool_call: %v", call)
	}
	if result["id"] != "call-add" || result["content"] != "4" || result["is_error"] != false || result["duration_ms"] == nil {
		t.Fatalf("tool_result: %v", result)
	}
	if usage["model"] != "scripted-1" || usage["input_tokens"] != 17.0 || usage["output_tokens"] != 8.0 {
		t.Fatalf("usage: %v", usage)
	}
	if done["finish_reason"] != "stop" {
		t.Fatalf("done: %v", done)
	}
}

func TestHTTPStreamErrorMidStreamIsAnEvent(t *testing.T) {
	e := newEnv(Options{}, toolCall("add", `{"a":1,"b":1}`), fails(500))
	srv := httptest.NewServer(e.router(e.user, 3))
	defer srv.Close()
	res := post(t, srv.URL+"/ai/chat/stream", `{"messages":[{"role":"user","content":"go"}]}`)
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != 200 {
		t.Fatalf("the stream already started, status must stay 200: %d", res.StatusCode)
	}
	frames, _ := readFrames(t, bufio.NewScanner(res.Body))
	n := len(frames)
	if n < 4 || frames[n-2].Event != EventError || frames[n-1].Event != EventDone {
		t.Fatalf("stream must end with error, done: %+v", frames)
	}
	if frames[n-2].Data["code"] != "ai_provider_error" || frames[n-1].Data["finish_reason"] != "error" {
		t.Fatalf("%v %v", frames[n-2].Data, frames[n-1].Data)
	}
	if strings.Contains(frames[n-2].Data["message"].(string), "boom") {
		t.Fatal("raw provider error text must not leak to the client")
	}
}

func TestHTTPStreamErrorsBeforeStartAreHTTPStatuses(t *testing.T) {
	e := newEnv(Options{})
	h := e.router(e.user, 3)
	rec := testutil.Do(t, h, "POST", "/ai/chat/stream", map[string]any{"messages": []any{}})
	testutil.Want(t, rec, http.StatusUnprocessableEntity)
	rec = testutil.Do(t, h, "POST", "/ai/chat/stream", `{"messages":[{"role":"user","content":"x"}],"response_schema":{"type":"object"}}`)
	testutil.Want(t, rec, http.StatusUnprocessableEntity)

	e.prov.notReady = NotConfigured("anthropic", "set ANTHROPIC_API_KEY")
	for _, path := range []string{"/ai/chat/stream", "/ai/chat"} {
		rec = testutil.Do(t, h, "POST", path, `{"messages":[{"role":"user","content":"x"}]}`)
		testutil.Want(t, rec, http.StatusServiceUnavailable)
		if testutil.ErrorCode(t, rec) != "ai_not_configured" || !strings.Contains(rec.Body.String(), "ANTHROPIC_API_KEY") {
			t.Fatal(rec.Body.String())
		}
		if strings.HasPrefix(rec.Header().Get("Content-Type"), "text/event-stream") {
			t.Fatal("a configuration error must be a JSON error, not a stream")
		}
	}
	// Guards.
	testutil.Want(t, testutil.Do(t, e.router(nil, 3), "POST", "/ai/chat/stream", `{}`), http.StatusUnauthorized)
	noPerm := reqctx.NewPrincipal(uuid.New(), "x@example.com")
	for _, c := range [][2]string{{"POST", "/ai/chat"}, {"POST", "/ai/chat/stream"}, {"GET", "/ai/usage"}, {"GET", "/ai/tools"}, {"POST", "/ai/batch"}} {
		testutil.Want(t, testutil.Do(t, e.router(noPerm, 3), c[0], c[1], `{}`), http.StatusForbidden)
	}
}

func TestHTTPStreamClientDisconnectCancelsProvider(t *testing.T) {
	e := newEnv(Options{}, text(strings.Repeat("word ", 200)))
	e.prov.streamGap = 10 * time.Millisecond
	cancelled := make(chan struct{})
	orig := e.prov.steps[0]
	started := make(chan struct{})
	slow := &watchProvider{scripted: e.prov, started: started, cancelled: cancelled}
	_ = orig
	svc := NewService(slow, NewMock(), e.reg, e.usage, cache.NewMemory(), nil, Options{})
	h := NewHandler(svc, nil, sse.NewLimiter(3, nil))
	pass := func(next http.Handler) http.Handler { return next }
	srv := httptest.NewServer(testutil.Router(e.user, func(r chi.Router) { h.StreamRoutes(r, pass) }))
	defer srv.Close()

	res := post(t, srv.URL+"/ai/chat/stream", `{"messages":[{"role":"user","content":"long"}]}`)
	<-started
	_ = res.Body.Close() // the user pressed Stop / closed the tab
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("the provider request must be cancelled when the client disconnects")
	}
}

type watchProvider struct {
	*scripted
	started, cancelled chan struct{}
}

func (w *watchProvider) Stream(ctx context.Context, _ Request, onDelta func(string)) (*Response, error) {
	onDelta("first ")
	close(w.started)
	<-ctx.Done()
	close(w.cancelled)
	return nil, ctx.Err()
}

func TestHTTPStreamHeartbeatAndPerUserLimit(t *testing.T) {
	old := sse.HeartbeatInterval
	sse.HeartbeatInterval = 15 * time.Millisecond
	defer func() { sse.HeartbeatInterval = old }()

	e := newEnv(Options{}, text("a b c d e f"))
	e.prov.streamGap = 20 * time.Millisecond
	srv := httptest.NewServer(e.router(e.user, 1))
	defer srv.Close()
	body := `{"messages":[{"role":"user","content":"x"}]}`
	first := post(t, srv.URL+"/ai/chat/stream", body)
	defer func() { _ = first.Body.Close() }()
	// While the first stream is open the same user cannot open another.
	second := post(t, srv.URL+"/ai/chat/stream", body)
	_ = second.Body.Close()
	if second.StatusCode != http.StatusTooManyRequests || second.Header.Get("Retry-After") == "" {
		t.Fatalf("second concurrent stream: %d", second.StatusCode)
	}
	frames, pings := readFrames(t, bufio.NewScanner(first.Body))
	if pings == 0 {
		t.Fatal("no heartbeat comments in a slow stream")
	}
	if frames[len(frames)-1].Event != EventDone {
		t.Fatalf("%+v", frames)
	}
	third := post(t, srv.URL+"/ai/chat/stream", body) // slot released
	_ = third.Body.Close()
	if third.StatusCode != 200 {
		t.Fatalf("slot must be released after the stream ends: %d", third.StatusCode)
	}
}

func TestHTTPChatUsageAndTools(t *testing.T) {
	e := newEnv(Options{DailyTokenLimit: 1000}, text("hello"))
	h := e.router(e.user, 3)
	rec := testutil.Do(t, h, "POST", "/ai/chat", `{"messages":[{"role":"user","content":"hi"}]}`)
	testutil.Want(t, rec, http.StatusOK)
	resp := testutil.Decode[ChatResponse](t, rec)
	if resp.Message.Content != "hello" || resp.Message.Role != RoleAssistant || resp.ToolCalls == nil || resp.Citations == nil {
		t.Fatalf("%+v", resp)
	}
	rec = testutil.Do(t, h, "GET", "/ai/usage", nil)
	if sum := testutil.Decode[UsageSummary](t, rec); sum.RequestsToday != 1 || sum.TokensRemaining != 985 || sum.RAGEnabled {
		t.Fatalf("%+v", sum)
	}
	rec = testutil.Do(t, h, "GET", "/ai/tools", nil)
	list := testutil.Decode[struct{ Items []tools.Tool }](t, rec)
	if len(list.Items) != 2 || list.Items[0].Name != "add" || list.Items[0].Source != tools.SourceLocal {
		t.Fatalf("only permitted tools must be listed: %+v", list.Items)
	}
}

var _ = jobs.TaskDemo
