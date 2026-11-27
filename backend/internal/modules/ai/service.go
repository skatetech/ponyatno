package ai

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/modules/jobs"
	"boilerplate/internal/platform/breaker"
	"boilerplate/internal/platform/cache"
	"boilerplate/internal/platform/metrics"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
	"boilerplate/internal/shared/tools"
)

type UsageRepository interface {
	Insert(ctx context.Context, userID *uuid.UUID, provider, model, kind string, u Usage, cost float64, requestID string) error
	TokensSince(ctx context.Context, userID uuid.UUID, since time.Time) (int64, error)
	Summary(ctx context.Context, userID uuid.UUID, since time.Time) (requests, in, out int64, cost float64, err error)
}

// Retriever is the RAG boundary used by chat (implemented by the rag module).
type Retriever interface {
	Retrieve(ctx context.Context, p *reqctx.Principal, query, collection string, topK int) ([]Citation, error)
}

type Options struct {
	Timeout         time.Duration
	MaxConcurrent   int
	MaxRetries      int
	MaxToolIters    int
	MaxTokens       int
	DailyTokenLimit int64
	CacheTTL        time.Duration
	PriceInPerMTok  float64
	PriceOutPerMTok float64
	RetryBase       time.Duration
}

type Service struct {
	chat  Provider
	embed Provider
	tools *tools.Registry
	usage UsageRepository
	cache cache.Cache
	m     *metrics.Metrics
	opt   Options

	sem          chan struct{} // bounds concurrent provider calls
	chatBreaker  *breaker.Breaker
	embedBreaker *breaker.Breaker
	retriever    Retriever // nil when RAG is disabled
}

func NewService(chat, embed Provider, registry *tools.Registry, usage UsageRepository, c cache.Cache, m *metrics.Metrics, opt Options) *Service {
	if opt.MaxConcurrent <= 0 {
		opt.MaxConcurrent = 8
	}
	if opt.MaxToolIters <= 0 {
		opt.MaxToolIters = 5
	}
	if opt.Timeout <= 0 {
		opt.Timeout = 60 * time.Second
	}
	if opt.RetryBase <= 0 {
		opt.RetryBase = 500 * time.Millisecond
	}
	newBreaker := func() *breaker.Breaker {
		b := breaker.New(5, 20*time.Second)
		// Only failures of the provider itself trip the breaker.
		b.IsFailure = func(err error) bool {
			var pe *ProviderError
			return errors.As(err, &pe) && (pe.Status == 0 || pe.Status >= 500) || errors.Is(err, context.DeadlineExceeded)
		}
		return b
	}
	return &Service{chat: chat, embed: embed, tools: registry, usage: usage, cache: c, m: m, opt: opt,
		sem: make(chan struct{}, opt.MaxConcurrent), chatBreaker: newBreaker(), embedBreaker: newBreaker()}
}

// SetRetriever plugs in RAG (called from wiring when RAG_ENABLED=true).
func (s *Service) SetRetriever(r Retriever) { s.retriever = r }

func (s *Service) ChatProvider() Provider  { return s.chat }
func (s *Service) EmbedProvider() Provider { return s.embed }

// BreakerState is reported by /readyz.
func (s *Service) BreakerState() breaker.State { return s.chatBreaker.State() }

func (s *Service) count(provider, kind, outcome string) {
	if s.m != nil {
		s.m.AIRequests.WithLabelValues(provider, kind, outcome).Inc()
	}
}

// guarded runs one provider call behind the semaphore, the circuit breaker,
// a timeout and retries with exponential backoff.
// canRetry reports whether repeating is still safe (false once output was streamed).
func (s *Service) guarded(ctx context.Context, p Provider, br *breaker.Breaker, kind string, timeout time.Duration,
	canRetry func() bool, fn func(ctx context.Context) error) error {
	if err := p.Ready(); err != nil {
		s.count(p.Name(), kind, "not_configured")
		return err
	}
	if err := br.Allow(); err != nil {
		s.count(p.Name(), kind, "circuit_open")
		return apperr.Unavailable("ai_unavailable", "the AI provider is failing; calls are paused for a few seconds").WithRetryAfter(20)
	}
	// Bounded wait for a slot: under overload fail fast instead of queueing forever.
	wait := time.NewTimer(10 * time.Second)
	defer wait.Stop()
	select {
	case s.sem <- struct{}{}:
	case <-ctx.Done():
		br.Done(nil)
		return ctx.Err()
	case <-wait.C:
		br.Done(nil)
		s.count(p.Name(), kind, "busy")
		return apperr.Unavailable("ai_busy", "too many AI requests in progress, retry shortly").WithRetryAfter(2)
	}
	defer func() { <-s.sem }()

	var err error
	for attempt := 0; ; attempt++ {
		cctx, cancel := context.WithTimeout(ctx, timeout)
		err = fn(cctx)
		cancel()
		if err == nil || attempt >= s.opt.MaxRetries || !retryable(err) || !canRetry() || ctx.Err() != nil {
			break
		}
		delay := s.opt.RetryBase << uint(attempt)
		delay += time.Duration(rand.Int64N(int64(delay)/2 + 1)) // jitter
		slog.Warn("ai: retrying provider call", "provider", p.Name(), "kind", kind, "attempt", attempt+1, "error", err.Error())
		if hook, ok := ctx.Value(retryHookKey{}).(func(int, error)); ok {
			hook(attempt+1, err)
		}
		select {
		case <-ctx.Done():
			err = ctx.Err()
		case <-time.After(delay):
			continue
		}
		break
	}
	br.Done(err)
	switch {
	case err == nil:
		s.count(p.Name(), kind, "ok")
	case errors.Is(err, context.Canceled):
		s.count(p.Name(), kind, "cancelled")
	default:
		s.count(p.Name(), kind, "error")
	}
	return err
}

func always() bool { return true }

// Generate is a single guarded completion without orchestration.
func (s *Service) Generate(ctx context.Context, req Request) (*Response, error) {
	var resp *Response
	err := s.guarded(ctx, s.chat, s.chatBreaker, "generate", s.opt.Timeout, always, func(ctx context.Context) (err error) {
		resp, err = s.chat.Generate(ctx, req)
		return err
	})
	return resp, err
}

type retryHookKey struct{}

// WithRetryHook lets a caller observe provider retries (the agent records
// them as execution events) without changing the call signatures.
func WithRetryHook(ctx context.Context, hook func(attempt int, err error)) context.Context {
	return context.WithValue(ctx, retryHookKey{}, hook)
}

// Step is one guarded model call for callers that run their own loop (the
// agent). With onDelta set the call streams; it is retried only while
// nothing has been emitted. Errors are already API errors.
func (s *Service) Step(ctx context.Context, req Request, onDelta func(text string)) (*Response, error) {
	var resp *Response
	emitted := false
	kind, timeout := "generate", s.opt.Timeout
	if onDelta != nil {
		kind, timeout = "stream", s.opt.Timeout*5
	}
	err := s.guarded(ctx, s.chat, s.chatBreaker, kind, timeout, func() bool { return !emitted }, func(ctx context.Context) (err error) {
		if onDelta == nil {
			resp, err = s.chat.Generate(ctx, req)
			return err
		}
		resp, err = s.chat.Stream(ctx, req, func(d string) {
			emitted = true
			onDelta(d)
		})
		return err
	})
	if err != nil {
		return nil, toAppError(err)
	}
	return resp, nil
}

// RecordUsage accounts tokens spent by an external loop against the same
// per-user daily budget as chat.
func (s *Service) RecordUsage(ctx context.Context, p *reqctx.Principal, model, kind string, u Usage) UsageInfo {
	return s.record(ctx, p, s.chat.Name(), model, kind, u)
}

// MaxTokens is the configured output budget of one model call.
func (s *Service) MaxTokens() int { return s.opt.MaxTokens }

// Embed implements the embedding boundary for RAG.
func (s *Service) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	var out [][]float32
	var usage Usage
	err := s.guarded(ctx, s.embed, s.embedBreaker, "embed", s.opt.Timeout, always, func(ctx context.Context) (err error) {
		out, usage, err = s.embed.Embed(ctx, texts)
		return err
	})
	if err != nil {
		return nil, toAppError(err)
	}
	s.record(ctx, reqctx.PrincipalFrom(ctx), s.embed.Name(), "embedding", "embed", usage)
	return out, nil
}

func (s *Service) cost(u Usage) float64 {
	return float64(u.InputTokens)/1e6*s.opt.PriceInPerMTok + float64(u.OutputTokens)/1e6*s.opt.PriceOutPerMTok
}

func (s *Service) record(ctx context.Context, p *reqctx.Principal, provider, model, kind string, u Usage) UsageInfo {
	info := UsageInfo{Model: model, InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, CostUSD: s.cost(u)}
	if s.m != nil {
		s.m.AITokens.WithLabelValues("input").Add(float64(u.InputTokens))
		s.m.AITokens.WithLabelValues("output").Add(float64(u.OutputTokens))
	}
	var uid *uuid.UUID
	if p != nil {
		uid = &p.UserID
	}
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := s.usage.Insert(bg, uid, provider, model, kind, u, info.CostUSD, reqctx.MetaFrom(ctx).RequestID); err != nil {
		slog.Warn("ai: cannot record usage", "error", err.Error())
	}
	return info
}

func dayStart() time.Time { return time.Now().UTC().Truncate(24 * time.Hour) }

// CheckLimit enforces the per-user daily token budget.
func (s *Service) CheckLimit(ctx context.Context, p *reqctx.Principal) error {
	if s.opt.DailyTokenLimit <= 0 {
		return nil
	}
	used, err := s.usage.TokensSince(ctx, p.UserID, dayStart())
	if err != nil {
		return err
	}
	if used >= s.opt.DailyTokenLimit {
		reset := int(time.Until(dayStart().Add(24*time.Hour)).Seconds()) + 1
		return apperr.New(http.StatusTooManyRequests, "ai_daily_limit",
			fmt.Sprintf("daily AI token limit reached (%d of %d)", used, s.opt.DailyTokenLimit)).WithRetryAfter(reset)
	}
	return nil
}

func (s *Service) Usage(ctx context.Context, p *reqctx.Principal) (UsageSummary, error) {
	reqs, in, out, cost, err := s.usage.Summary(ctx, p.UserID, dayStart())
	if err != nil {
		return UsageSummary{}, err
	}
	remaining := max(s.opt.DailyTokenLimit-in-out, 0)
	return UsageSummary{Provider: s.chat.Name(), Model: s.chat.Model(), EmbedProvider: s.embed.Name(),
		RAGEnabled: s.retriever != nil, RequestsToday: reqs, InputTokensToday: in, OutputTokensToday: out,
		CostUSDToday: cost, DailyTokenLimit: s.opt.DailyTokenLimit, TokensRemaining: remaining}, nil
}

// Tools lists what the principal may use in chat.
func (s *Service) Tools(p *reqctx.Principal) []tools.Tool { return s.tools.ListFor(p) }

const baseSystem = "You are a helpful assistant inside a web application. Answer concisely. " +
	"Use the available tools when they help; never invent tool results."

// Prepared is a validated chat turn ready to run. Everything that can fail
// with a normal HTTP status happens in Prepare, before a stream is opened.
type Prepared struct {
	principal *reqctx.Principal
	req       Request
	Citations []Citation
	cacheKey  string
}

// Prepare checks configuration and limits, retrieves RAG context and builds
// the provider request.
func (s *Service) Prepare(ctx context.Context, p *reqctx.Principal, in ChatRequest) (*Prepared, error) {
	if err := s.chat.Ready(); err != nil {
		return nil, err
	}
	if err := s.CheckLimit(ctx, p); err != nil {
		return nil, err
	}
	pre := &Prepared{principal: p}
	system := []string{baseSystem}
	for _, m := range in.Messages {
		if m.Role == RoleSystem {
			system = append(system, m.Content)
			continue
		}
		pre.req.Messages = append(pre.req.Messages, Message{Role: m.Role, Content: m.Content})
	}
	if in.UseRAG {
		if !p.Can(PermRAGRead) {
			return nil, apperr.MissingPermission(PermRAGRead)
		}
		if s.retriever == nil {
			return nil, apperr.Unavailable("rag_disabled", "RAG is disabled; set RAG_ENABLED=true")
		}
		query := in.Messages[len(in.Messages)-1].Content
		cites, err := s.retriever.Retrieve(ctx, p, query, in.Collection, 0)
		if err != nil {
			return nil, err
		}
		pre.Citations = cites
		system = append(system, ragPrompt(cites))
	}
	if in.toolsEnabled() && len(in.ResponseSchema) == 0 {
		for _, t := range s.tools.ListFor(p) {
			pre.req.Tools = append(pre.req.Tools, ToolDef{Name: t.Name, Description: t.Description, Schema: t.Schema})
		}
	}
	pre.req.System = strings.Join(system, "\n\n")
	pre.req.MaxTokens = s.opt.MaxTokens
	pre.req.Temperature = in.Temperature
	pre.req.JSONSchema = in.ResponseSchema
	// Identical requests without tools or RAG are deterministic enough to cache.
	if s.opt.CacheTTL > 0 && len(pre.req.Tools) == 0 && !in.UseRAG {
		b, _ := json.Marshal(struct {
			P, M string
			R    Request
		}{s.chat.Name(), s.chat.Model(), pre.req})
		sum := sha256.Sum256(b)
		pre.cacheKey = "ai:resp:" + hex.EncodeToString(sum[:])
	}
	return pre, nil
}

// ragPrompt renders retrieved fragments as numbered context.
func ragPrompt(cites []Citation) string {
	if len(cites) == 0 {
		return "No relevant fragments were found in the user's documents. Say so if the question depends on them."
	}
	var b strings.Builder
	b.WriteString("Answer using the fragments from the user's documents below. Cite them as [n]. " +
		"If they do not contain the answer, say so.\n")
	for i, c := range cites {
		fmt.Fprintf(&b, "\n[%d] (%s)\n%s\n", i+1, c.DocumentName, c.Content)
	}
	return b.String()
}

const maxToolResultChars = 20000

// Run executes the loop "model → tool calls → execution → model" and reports
// progress through emit. With stream=true text arrives as delta events.
// It never emits `done`/`error`: the transport layer owns those.
func (s *Service) Run(ctx context.Context, pre *Prepared, stream bool, emit func(Event)) (*ChatResponse, error) {
	p := pre.principal
	if len(pre.Citations) > 0 {
		emit(Event{EventCitations, map[string]any{"items": pre.Citations}})
	}
	out := &ChatResponse{Message: ChatMessage{Role: RoleAssistant}, ToolCalls: []ToolTrace{}, Citations: pre.Citations, FinishReason: "stop"}
	if out.Citations == nil {
		out.Citations = []Citation{}
	}

	if pre.cacheKey != "" && !stream {
		if b, ok := s.cache.Get(ctx, pre.cacheKey); ok {
			var cached ChatResponse
			if json.Unmarshal(b, &cached) == nil {
				s.count(s.chat.Name(), "generate", "cache_hit")
				cached.Usage = UsageInfo{Model: cached.Usage.Model}
				return &cached, nil
			}
		}
	}

	req := pre.req
	req.Messages = append([]Message(nil), pre.req.Messages...)
	var total Usage
	model := s.chat.Model()
	var text strings.Builder
	finish := func(err error) (*ChatResponse, error) {
		out.Message.Content = text.String()
		if total != (Usage{}) {
			kind := "chat"
			if stream {
				kind = "stream"
			}
			out.Usage = s.record(ctx, p, s.chat.Name(), model, kind, total)
			emit(Event{EventUsage, out.Usage})
		} else {
			out.Usage = UsageInfo{Model: model}
		}
		if err != nil {
			return out, toAppError(err)
		}
		if pre.cacheKey != "" && !stream && out.FinishReason == "stop" {
			if b, merr := json.Marshal(out); merr == nil {
				s.cache.Set(ctx, pre.cacheKey, b, s.opt.CacheTTL)
			}
		}
		return out, nil
	}

	for iter := 0; ; iter++ {
		var resp *Response
		emitted := false
		kind, timeout := "generate", s.opt.Timeout
		if stream {
			kind, timeout = "stream", s.opt.Timeout*5 // a stream may legitimately run longer
		}
		err := s.guarded(ctx, s.chat, s.chatBreaker, kind, timeout, func() bool { return !emitted }, func(ctx context.Context) (err error) {
			if !stream {
				resp, err = s.chat.Generate(ctx, req)
				return err
			}
			resp, err = s.chat.Stream(ctx, req, func(delta string) {
				emitted = true
				text.WriteString(delta)
				emit(Event{EventDelta, map[string]string{"text": delta}})
			})
			return err
		})
		if err != nil {
			return finish(err)
		}
		total = total.Add(resp.Usage)
		if resp.Model != "" {
			model = resp.Model
		}
		if !stream {
			text.WriteString(resp.Content)
		}
		if len(resp.ToolCalls) == 0 {
			if resp.FinishReason == "length" {
				out.FinishReason = "length"
			}
			return finish(nil)
		}
		if iter >= s.opt.MaxToolIters {
			out.FinishReason = "tool_limit"
			return finish(nil)
		}
		req.Messages = append(req.Messages, Message{Role: RoleAssistant, Content: resp.Content,
			ToolCalls: resp.ToolCalls, ProviderData: resp.ProviderData})
		for _, call := range resp.ToolCalls {
			if err := ctx.Err(); err != nil {
				return finish(err)
			}
			args := call.Arguments
			if len(args) == 0 {
				args = json.RawMessage(`{}`)
			}
			emit(Event{EventToolCall, map[string]any{"id": call.ID, "name": call.Name, "arguments": args}})
			start := time.Now()
			content, terr := s.tools.Call(ctx, p, call.Name, args)
			trace := ToolTrace{ID: call.ID, Name: call.Name, Arguments: args, Content: content, DurationMS: time.Since(start).Milliseconds()}
			if terr != nil {
				// The model sees the failure and can recover; the user sees it in the UI.
				trace.IsError, trace.Content = true, "error: "+apperr.From(terr).Message
				if _, ok := errors.AsType[*apperr.Error](terr); !ok {
					trace.Content = "error: " + terr.Error()
				}
			}
			trace.Content = truncate(trace.Content, maxToolResultChars)
			out.ToolCalls = append(out.ToolCalls, trace)
			emit(Event{EventToolResult, map[string]any{"id": trace.ID, "name": trace.Name,
				"content": trace.Content, "is_error": trace.IsError, "duration_ms": trace.DurationMS}})
			req.Messages = append(req.Messages, Message{Role: RoleTool, ToolCallID: call.ID, Content: trace.Content, ToolError: trace.IsError})
		}
	}
}

// Chat is Prepare + Run for the non-streaming endpoint.
func (s *Service) Chat(ctx context.Context, p *reqctx.Principal, in ChatRequest) (*ChatResponse, error) {
	pre, err := s.Prepare(ctx, p, in)
	if err != nil {
		return nil, err
	}
	out, err := s.Run(ctx, pre, false, func(Event) {})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ---- batch generation as a background job ----

type batchPayload struct {
	UserID  uuid.UUID `json:"user_id"`
	Prompts []string  `json:"prompts"`
	System  string    `json:"system"`
}

type batchItem struct {
	Prompt  string `json:"prompt"`
	Content string `json:"content"`
}

// RegisterJobs wires the long-running AI task into the queue.
func (s *Service) RegisterJobs(j *jobs.Service) {
	j.Register(TaskBatch, func(ctx context.Context, run *jobs.Run) (any, error) {
		var in batchPayload
		if err := run.Decode(&in); err != nil {
			return nil, err
		}
		p := &reqctx.Principal{UserID: in.UserID}
		ctx = reqctx.WithPrincipal(ctx, p)
		results := make([]batchItem, 0, len(in.Prompts))
		var total Usage
		for i, prompt := range in.Prompts {
			resp, err := s.Generate(ctx, Request{System: in.System, MaxTokens: s.opt.MaxTokens,
				Messages: []Message{{Role: RoleUser, Content: prompt}}})
			if err != nil {
				return nil, toAppError(err)
			}
			total = total.Add(resp.Usage)
			results = append(results, batchItem{Prompt: prompt, Content: resp.Content})
			run.Progress((i+1)*100/len(in.Prompts), fmt.Sprintf("%d of %d prompts", i+1, len(in.Prompts)))
		}
		usage := s.record(ctx, p, s.chat.Name(), s.chat.Model(), "batch", total)
		return map[string]any{"results": results, "usage": usage}, nil
	})
}

// StartBatch validates limits and enqueues the batch job.
func (s *Service) StartBatch(ctx context.Context, j *jobs.Service, p *reqctx.Principal, in BatchRequest) (jobs.Job, error) {
	if err := s.chat.Ready(); err != nil {
		return jobs.Job{}, err
	}
	if err := s.CheckLimit(ctx, p); err != nil {
		return jobs.Job{}, err
	}
	return j.Enqueue(ctx, &p.UserID, TaskBatch, batchPayload{UserID: p.UserID, Prompts: in.Prompts, System: in.System})
}
