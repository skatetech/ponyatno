// Package observability records LLM calls of the appeal pipeline as traces.
// Every call is stored locally (llm_traces) for the dashboard drill-down; when
// Langfuse is configured it is also exported there. Recording is asynchronous
// and never blocks or fails the LLM path (ADR 0006-style degradation).
package observability

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"boilerplate/internal/modules/ai"
	"boilerplate/internal/platform/breaker"
	"boilerplate/internal/platform/config"
)

// Trace is one recorded model call.
type Trace struct {
	ID           uuid.UUID `json:"id"`
	TraceID      string    `json:"trace_id"` // appeal id grouping the pipeline calls
	Name         string    `json:"name"`
	Model        string    `json:"model"`
	Kind         string    `json:"kind"` // generate | stream | embed
	InputTokens  int       `json:"input_tokens"`
	OutputTokens int       `json:"output_tokens"`
	CostUSD      float64   `json:"cost_usd"`
	LatencyMS    int64     `json:"latency_ms"`
	Input        string    `json:"input"`
	Output       string    `json:"output"`
	CreatedAt    time.Time `json:"created_at"`
}

type traceKey struct{}

type traceMeta struct{ traceID, name string }

// WithTrace marks a context as belonging to an appeal pipeline run. Only
// marked calls are recorded, so general chat (which may carry unmasked personal
// data) is never captured.
func WithTrace(ctx context.Context, traceID, name string) context.Context {
	return context.WithValue(ctx, traceKey{}, traceMeta{traceID: traceID, name: name})
}

func metaFrom(ctx context.Context) (traceMeta, bool) {
	m, ok := ctx.Value(traceKey{}).(traceMeta)
	return m, ok && m.traceID != ""
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// ---- local store ----

type pgSink struct{ pool *pgxpool.Pool }

func (s *pgSink) record(ctx context.Context, t Trace) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO llm_traces (id, trace_id, name, model, kind, input_tokens, output_tokens, cost_usd, latency_ms, input, output, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		t.ID, t.TraceID, t.Name, t.Model, t.Kind, t.InputTokens, t.OutputTokens, t.CostUSD, t.LatencyMS, t.Input, t.Output, t.CreatedAt)
	return err
}

// ---- Langfuse export ----

type langfuseSink struct {
	host string
	auth string
	http *http.Client
	br   *breaker.Breaker
}

func newLangfuseSink(cfg config.LangfuseConfig) *langfuseSink {
	return &langfuseSink{
		host: strings.TrimRight(cfg.Host, "/"),
		auth: "Basic " + base64.StdEncoding.EncodeToString([]byte(cfg.PublicKey+":"+cfg.SecretKey)),
		http: &http.Client{Timeout: 10 * time.Second},
		br:   breaker.New(5, 30*time.Second),
	}
}

func (s *langfuseSink) record(ctx context.Context, t Trace) error {
	if err := s.br.Allow(); err != nil {
		return err
	}
	ts := t.CreatedAt.UTC().Format(time.RFC3339Nano)
	end := t.CreatedAt.Add(time.Duration(t.LatencyMS) * time.Millisecond).UTC().Format(time.RFC3339Nano)
	batch := []map[string]any{
		{"id": uuid.NewString(), "type": "trace-create", "timestamp": ts,
			"body": map[string]any{"id": t.TraceID, "name": "appeal", "timestamp": ts}},
		{"id": uuid.NewString(), "type": "generation-create", "timestamp": ts,
			"body": map[string]any{
				"id": t.ID.String(), "traceId": t.TraceID, "name": t.Name, "model": t.Model,
				"startTime": ts, "endTime": end,
				"input": t.Input, "output": t.Output,
				"usage":    map[string]any{"input": t.InputTokens, "output": t.OutputTokens, "unit": "TOKENS"},
				"metadata": map[string]any{"kind": t.Kind, "cost_usd": t.CostUSD, "latency_ms": t.LatencyMS},
			}},
	}
	body, _ := json.Marshal(map[string]any{"batch": batch})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.host+"/api/public/ingestion", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", s.auth)
	resp, err := s.http.Do(req)
	if err != nil {
		s.br.Done(err)
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		err = fmt.Errorf("langfuse ingestion HTTP %d", resp.StatusCode)
	}
	s.br.Done(err)
	return err
}

// ---- recorder ----

// Recorder fans traces out to the local store and (optionally) Langfuse from a
// background goroutine. Emit is non-blocking: a full buffer drops the trace
// rather than slowing the model call.
type Recorder struct {
	pg *pgSink
	lf *langfuseSink
	ch chan Trace
}

func NewRecorder(pool *pgxpool.Pool, cfg config.LangfuseConfig) *Recorder {
	r := &Recorder{pg: &pgSink{pool: pool}, ch: make(chan Trace, 256)}
	if cfg.Enabled() {
		r.lf = newLangfuseSink(cfg)
	}
	return r
}

func (r *Recorder) LangfuseEnabled() bool { return r.lf != nil }

// Traces returns the recorded calls of one appeal, oldest first.
func (r *Recorder) Traces(ctx context.Context, traceID string) ([]Trace, error) {
	rows, err := r.pg.pool.Query(ctx, `
		SELECT id, trace_id, name, model, kind, input_tokens, output_tokens, cost_usd, latency_ms, input, output, created_at
		FROM llm_traces WHERE trace_id = $1 ORDER BY created_at, id`, traceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Trace{}
	for rows.Next() {
		var t Trace
		if err := rows.Scan(&t.ID, &t.TraceID, &t.Name, &t.Model, &t.Kind, &t.InputTokens, &t.OutputTokens,
			&t.CostUSD, &t.LatencyMS, &t.Input, &t.Output, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeleteTraces removes the recorded calls of an appeal (data retention).
func (r *Recorder) DeleteTraces(ctx context.Context, traceID string) error {
	_, err := r.pg.pool.Exec(ctx, `DELETE FROM llm_traces WHERE trace_id = $1`, traceID)
	return err
}

func (r *Recorder) emit(t Trace) {
	select {
	case r.ch <- t:
	default:
		slog.Warn("observability: trace buffer full, dropping trace")
	}
}

// Run drains the buffer until ctx ends.
func (r *Recorder) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-r.ch:
			c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			if err := r.pg.record(c, t); err != nil {
				slog.Warn("observability: cannot store trace", "error", err.Error())
			}
			if r.lf != nil {
				if err := r.lf.record(c, t); err != nil {
					slog.Debug("observability: langfuse export failed", "error", err.Error())
				}
			}
			cancel()
		}
	}
}

// ---- provider decorator ----

// Provider wraps an ai.Provider and records each call of a marked (appeal)
// context. Unmarked calls pass through untouched.
type Provider struct {
	inner    ai.Provider
	rec      *Recorder
	priceIn  float64
	priceOut float64
}

func WrapProvider(inner ai.Provider, rec *Recorder, priceIn, priceOut float64) *Provider {
	return &Provider{inner: inner, rec: rec, priceIn: priceIn, priceOut: priceOut}
}

func (p *Provider) Name() string  { return p.inner.Name() }
func (p *Provider) Model() string { return p.inner.Model() }
func (p *Provider) Ready() error  { return p.inner.Ready() }

func (p *Provider) cost(u ai.Usage) float64 {
	return float64(u.InputTokens)/1e6*p.priceIn + float64(u.OutputTokens)/1e6*p.priceOut
}

func (p *Provider) trace(ctx context.Context, kind, input, output string, u ai.Usage, start time.Time, model string) {
	m, ok := metaFrom(ctx)
	if !ok {
		return
	}
	if model == "" {
		model = p.inner.Model()
	}
	name := m.name + ":" + kind
	p.rec.emit(Trace{
		ID: uuid.New(), TraceID: m.traceID, Name: name, Model: model, Kind: kind,
		InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, CostUSD: p.cost(u),
		LatencyMS: time.Since(start).Milliseconds(), Input: truncate(input, 1000), Output: truncate(output, 1000),
		CreatedAt: start.UTC(),
	})
}

func (p *Provider) Generate(ctx context.Context, req ai.Request) (*ai.Response, error) {
	start := time.Now()
	resp, err := p.inner.Generate(ctx, req)
	if err == nil && resp != nil {
		p.trace(ctx, "generate", lastUser(req), resp.Content, resp.Usage, start, resp.Model)
	}
	return resp, err
}

func (p *Provider) Stream(ctx context.Context, req ai.Request, onDelta func(string)) (*ai.Response, error) {
	start := time.Now()
	resp, err := p.inner.Stream(ctx, req, onDelta)
	if err == nil && resp != nil {
		p.trace(ctx, "stream", lastUser(req), resp.Content, resp.Usage, start, resp.Model)
	}
	return resp, err
}

func (p *Provider) Embed(ctx context.Context, texts []string) ([][]float32, ai.Usage, error) {
	start := time.Now()
	out, usage, err := p.inner.Embed(ctx, texts)
	if err == nil {
		p.trace(ctx, "embed", strings.Join(texts, " "), "", usage, start, "")
	}
	return out, usage, err
}

func lastUser(req ai.Request) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == ai.RoleUser {
			return req.Messages[i].Content
		}
	}
	return req.System
}
