package observability

import (
	"context"
	"testing"

	"boilerplate/internal/modules/ai"
	"boilerplate/internal/platform/config"
)

type fakeInner struct{}

func (fakeInner) Name() string  { return "fake" }
func (fakeInner) Model() string { return "fake-1" }
func (fakeInner) Ready() error  { return nil }
func (fakeInner) Generate(context.Context, ai.Request) (*ai.Response, error) {
	return &ai.Response{Content: "out", Model: "fake-1", Usage: ai.Usage{InputTokens: 100, OutputTokens: 50}}, nil
}
func (fakeInner) Stream(_ context.Context, _ ai.Request, onDelta func(string)) (*ai.Response, error) {
	onDelta("out")
	return &ai.Response{Content: "out", Model: "fake-1", Usage: ai.Usage{InputTokens: 100, OutputTokens: 50}}, nil
}
func (fakeInner) Embed(context.Context, []string) ([][]float32, ai.Usage, error) {
	return [][]float32{{1, 0}}, ai.Usage{InputTokens: 7}, nil
}

func drain(rec *Recorder) []Trace {
	var out []Trace
	for {
		select {
		case t := <-rec.ch:
			out = append(out, t)
		default:
			return out
		}
	}
}

func TestProviderSkipsUnmarkedCalls(t *testing.T) {
	rec := NewRecorder(nil, config.LangfuseConfig{})
	p := WrapProvider(fakeInner{}, rec, 1, 2)
	req := ai.Request{Messages: []ai.Message{{Role: ai.RoleUser, Content: "привет"}}}
	if _, err := p.Generate(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if got := drain(rec); len(got) != 0 {
		t.Fatalf("unmarked chat must not be traced (PII safety), got %d", len(got))
	}
}

func TestProviderRecordsMarkedCalls(t *testing.T) {
	rec := NewRecorder(nil, config.LangfuseConfig{})
	p := WrapProvider(fakeInner{}, rec, 1.0, 2.0)
	ctx := WithTrace(context.Background(), "appeal-1", "appeal")
	req := ai.Request{Messages: []ai.Message{{Role: ai.RoleUser, Content: "жалоба"}}}
	if _, err := p.Generate(ctx, req); err != nil {
		t.Fatal(err)
	}
	traces := drain(rec)
	if len(traces) != 1 {
		t.Fatalf("expected 1 trace, got %d", len(traces))
	}
	tr := traces[0]
	if tr.TraceID != "appeal-1" || tr.Kind != "generate" || tr.InputTokens != 100 || tr.OutputTokens != 50 {
		t.Fatalf("trace mismatch: %+v", tr)
	}
	want := 100.0/1e6*1.0 + 50.0/1e6*2.0
	if tr.CostUSD != want {
		t.Fatalf("cost = %v, want %v", tr.CostUSD, want)
	}
	if tr.Input != "жалоба" || tr.Output != "out" {
		t.Fatalf("input/output not captured: %+v", tr)
	}
}

func TestProviderRecordsEmbed(t *testing.T) {
	rec := NewRecorder(nil, config.LangfuseConfig{})
	p := WrapProvider(fakeInner{}, rec, 0, 0)
	ctx := WithTrace(context.Background(), "appeal-2", "appeal")
	if _, _, err := p.Embed(ctx, []string{"запрос"}); err != nil {
		t.Fatal(err)
	}
	traces := drain(rec)
	if len(traces) != 1 || traces[0].Kind != "embed" || traces[0].InputTokens != 7 {
		t.Fatalf("embed trace: %+v", traces)
	}
}

func TestLangfuseGatedByConfig(t *testing.T) {
	if NewRecorder(nil, config.LangfuseConfig{}).LangfuseEnabled() {
		t.Fatal("Langfuse must be off without keys")
	}
	cfg := config.LangfuseConfig{Host: "http://langfuse:3000", PublicKey: "pk", SecretKey: "sk"}
	if !NewRecorder(nil, cfg).LangfuseEnabled() {
		t.Fatal("Langfuse must be on with full config")
	}
}

func TestTruncate(t *testing.T) {
	long := make([]rune, 2000)
	for i := range long {
		long[i] = 'а'
	}
	got := truncate(string(long), 1000)
	if len([]rune(got)) != 1001 { // 1000 + ellipsis
		t.Fatalf("truncate length = %d", len([]rune(got)))
	}
}
