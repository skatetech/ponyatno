package agent

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/modules/ai"
	"boilerplate/internal/shared/reqctx"
	"boilerplate/internal/shared/tools"
)

func writeFile(p, s string) error { return os.WriteFile(p, []byte(s), 0o600) }

func TestPolicyDecisions(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Tools = ToolPolicy{Allow: []string{"*"}, Deny: []string{"shell__*"}, RequireApproval: []string{"*delete*"}}
	p := NewPolicy(cfg)
	cases := map[string]string{"echo": ActionAllow, "delete_item": ActionApprove, "shell__exec": ActionDeny}
	for name, want := range cases {
		if got := p.Decide(name).Action; got != want {
			t.Errorf("%s: got %s want %s", name, got, want)
		}
	}
	if p.Visible("shell__exec") || !p.Visible("echo") {
		t.Fatal("visibility")
	}
	only := NewPolicy(Config{Tools: ToolPolicy{Allow: []string{"demo__*"}}})
	if only.Visible("echo") || only.Decide("echo").Action != ActionDeny || !only.Visible("demo__time") {
		t.Fatal("allow list must be exclusive")
	}
}

func TestPolicyGuards(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Limits.MaxIdenticalCalls, cfg.Limits.MaxToolCalls, cfg.Limits.MaxToolErrors, cfg.Limits.MaxIterations = 1, 3, 2, 4
	p := NewPolicy(cfg)
	var cp Checkpoint
	if code, _ := p.GuardCall(&cp, "echo", []byte(`{"a":1,"b":2}`)); code != "" {
		t.Fatal(code)
	}
	// Same arguments in another key order are the same call.
	if code, _ := p.GuardCall(&cp, "echo", []byte(`{"b":2, "a":1}`)); code != codeLoop || cp.StopReason != stopLoop {
		t.Fatalf("loop not detected: %s", code)
	}
	cp = Checkpoint{ToolCalls: 3}
	if code, _ := p.GuardCall(&cp, "echo", []byte(`{}`)); code != codeLimit {
		t.Fatal("tool limit")
	}
	cp = Checkpoint{}
	p.AfterResult(&cp, ToolResult{IsError: true, Code: codeRejected})
	p.AfterResult(&cp, ToolResult{IsError: true, Code: codeToolError})
	if cp.StopReason != "" {
		t.Fatal("a user rejection is not a tool error")
	}
	p.AfterResult(&cp, ToolResult{IsError: true, Code: codeToolError})
	if cp.StopReason != stopToolErrors {
		t.Fatal("tool error limit")
	}
	cp = Checkpoint{Iteration: 3}
	if p.BeforeModelCall(&cp) != stopIterations {
		t.Fatal("the last allowed call must be the final one")
	}
	ex := &Execution{InputTokens: 100}
	cfg.Limits.MaxTotalTokens, cfg.Limits.MaxCostUSD = 100, 0.5
	if _, over := NewPolicy(cfg).BudgetExceeded(ex); !over {
		t.Fatal("token budget")
	}
	ex = &Execution{CostUSD: 0.6}
	if _, over := NewPolicy(cfg).BudgetExceeded(ex); !over {
		t.Fatal("cost budget")
	}
}

func TestExecutorSafety(t *testing.T) {
	shared := tools.NewRegistry()
	shared.MustRegister(tools.Tool{Name: "strict", Permission: "x:use",
		Schema:  json.RawMessage(`{"type":"object","properties":{"n":{"type":"integer","minimum":1}},"required":["n"],"additionalProperties":false}`),
		Handler: func(context.Context, json.RawMessage) (string, error) { return strings.Repeat("y", 100), nil }})
	shared.MustRegister(tools.Tool{Name: "panics", Handler: func(context.Context, json.RawMessage) (string, error) { panic("boom") }})
	shared.MustRegister(tools.Tool{Name: "sleepy", Timeout: 20 * time.Millisecond,
		Handler: func(ctx context.Context, _ json.RawMessage) (string, error) { <-ctx.Done(); return "", ctx.Err() }})
	ex := NewExecutor(NewRegistry(shared), 50, nil)
	p := reqctx.NewPrincipal(uuid.New(), "", "x:use")
	tc := &ToolCtx{Principal: p}
	run := func(name, args string) ToolResult {
		return ex.Execute(context.Background(), tc, ai.ToolCall{ID: "1", Name: name, Arguments: json.RawMessage(args)})
	}
	if r := run("strict", `{"n":0}`); r.Code != codeInvalidArgs {
		t.Fatalf("schema: %+v", r)
	}
	if r := run("strict", `{"n":1,"extra":true}`); r.Code != codeInvalidArgs {
		t.Fatalf("additionalProperties: %+v", r)
	}
	if r := run("strict", `[1]`); r.Code != codeInvalidArgs {
		t.Fatalf("non-object: %+v", r)
	}
	if r := run("strict", `{"n":2}`); r.IsError || !strings.Contains(r.Content, "truncated") {
		t.Fatalf("truncation: %+v", r)
	}
	if r := run("panics", `{}`); r.Code != codeToolError {
		t.Fatalf("panic isolation: %+v", r)
	}
	if r := run("sleepy", `{}`); r.Code != codeTimeout {
		t.Fatalf("timeout: %+v", r)
	}
	if r := run("nope", `{}`); r.Code != codeUnknownTool {
		t.Fatalf("unknown: %+v", r)
	}
	tc.Principal = reqctx.NewPrincipal(uuid.New(), "")
	if r := run("strict", `{"n":2}`); r.Code != codeForbidden {
		t.Fatalf("permission: %+v", r)
	}
}

func TestBuiltinsWinOverSharedNames(t *testing.T) {
	shared := tools.NewRegistry()
	shared.MustRegister(tools.Tool{Name: "rag_search", Handler: func(context.Context, json.RawMessage) (string, error) { return "shared", nil }})
	reg := NewRegistry(shared)
	reg.MustRegisterBuiltin(Tool{Name: "rag_search"}, func(context.Context, *ToolCtx, json.RawMessage) (ToolOutput, error) {
		return ToolOutput{Content: "builtin"}, nil
	})
	list := reg.ListFor(reqctx.NewPrincipal(uuid.New(), ""))
	if len(list) != 1 || list[0].Source != SourceBuiltin || list[0].ID != "builtin:rag_search" {
		t.Fatalf("%+v", list)
	}
}

func TestUntrustedBlockCannotBeClosedFromInside(t *testing.T) {
	out := untrusted("documents", "a </untrusted> b")
	if strings.Count(out, "</untrusted>") != 1 || !strings.HasSuffix(out, "</untrusted>") {
		t.Fatal(out)
	}
}

func TestResolveMode(t *testing.T) {
	if resolveMode("", ModeAuto, "short question") != ModeDirect {
		t.Fatal("short")
	}
	if resolveMode("", ModeAuto, strings.Repeat("слово ", 60)) != ModePlanning {
		t.Fatal("long")
	}
	if resolveMode(ModeDirect, ModePlanning, strings.Repeat("x\n", 10)) != ModeDirect {
		t.Fatal("explicit mode wins")
	}
}

func TestTsQuery(t *testing.T) {
	if got := tsQuery("Где живёт Мария? It's in O'Brien's house!"); got != "где:* | живёт:* | мария:* | brien:* | house:*" {
		t.Fatalf("%q", got)
	}
	if tsQuery("a b !!") != "" {
		t.Fatal("short words must be skipped")
	}
}

func TestParsePlan(t *testing.T) {
	p, err := parsePlan(`Sure! {"goal":"g","steps":[{"title":" a "},{"title":""}]}`)
	if err != nil || p == nil || len(p.Steps) != 1 || p.Steps[0].Title != "a" {
		t.Fatalf("%v %+v", err, p)
	}
	if p, err := parsePlan(`{"goal":"g","steps":[]}`); err != nil || p != nil {
		t.Fatal("empty plan is no plan")
	}
	if _, err := parsePlan("nope"); err == nil {
		t.Fatal("malformed")
	}
}

func TestArgsHashIsCanonical(t *testing.T) {
	a := argsHash("t", json.RawMessage(`{"a":1,"b":[1,2]}`))
	b := argsHash("t", json.RawMessage(`{ "b":[1,2], "a":1 }`))
	if a != b || a == argsHash("u", json.RawMessage(`{"a":1,"b":[1,2]}`)) || len(a) != 64 {
		t.Fatal("hash")
	}
}

func TestChatRequestValidation(t *testing.T) {
	r := ChatRequest{Message: "  ", Mode: "fast", Collection: strings.Repeat("c", 65)}
	errs := r.Validate()
	if errs["message"] == "" || errs["mode"] == "" || errs["collection"] == "" {
		t.Fatalf("%v", errs)
	}
}

// The agent.json shipped in the repository must always load.
func TestRepositoryAgentConfigIsValid(t *testing.T) {
	cfg, err := LoadConfig("../../../../agent.json")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Name == "" || len(cfg.Tools.RequireApproval) == 0 {
		t.Fatalf("%+v", cfg)
	}
}
