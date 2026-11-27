package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"

	"boilerplate/internal/modules/ai"
	"boilerplate/internal/platform/metrics"
	"boilerplate/internal/shared/apperr"
)

// ToolResult is what the runtime records and shows the model.
type ToolResult struct {
	Content    string
	IsError    bool
	Code       string // machine-readable failure reason
	Citations  []ai.Citation
	DurationMS int64
	Source     string
}

// Failure codes the model and the UI can tell apart.
const (
	codeUnknownTool   = "unknown_tool"
	codeForbidden     = "forbidden"
	codeInvalidArgs   = "invalid_arguments"
	codeTimeout       = "timeout"
	codeToolError     = "tool_error"
	codeDenied        = "denied_by_policy"
	codeLoop          = "loop_detected"
	codeLimit         = "tool_limit"
	codeRejected      = "rejected_by_user"
	codeInterrupted   = "interrupted"
	codeArgsChanged   = "arguments_changed"
	codeNotAvailable  = "not_available"
	codeCancelledTool = "cancelled"
	// codeCheckpointFailed means the state was not persisted before the
	// tool could run; the call is skipped to keep at-most-once semantics.
	codeCheckpointFailed = "checkpoint_failed"
)

// Executor runs one tool call safely: lookup, permission, argument
// validation against the JSON Schema, timeout, panic isolation, output
// truncation, logging and metrics. It never returns a Go error: every
// failure becomes a result the model can read and recover from.
type Executor struct {
	reg      *Registry
	maxChars int
	m        *metrics.Metrics

	mu      sync.Mutex
	schemas map[string]*jsonschema.Resolved // key: name + schema hash; nil = not validatable
}

func NewExecutor(reg *Registry, maxChars int, m *metrics.Metrics) *Executor {
	return &Executor{reg: reg, maxChars: maxChars, m: m, schemas: map[string]*jsonschema.Resolved{}}
}

func failed(code, msg string) ToolResult {
	return ToolResult{IsError: true, Code: code, Content: "error: " + msg}
}

// resolved compiles and caches a tool schema. Schemas that do not compile
// (some MCP servers publish loose ones) are skipped rather than blocking the tool.
func (e *Executor) resolved(t Tool) *jsonschema.Resolved {
	sum := sha256.Sum256(t.Schema)
	key := t.Name + ":" + hex.EncodeToString(sum[:8])
	e.mu.Lock()
	defer e.mu.Unlock()
	if rs, ok := e.schemas[key]; ok {
		return rs
	}
	var s jsonschema.Schema
	var rs *jsonschema.Resolved
	if err := json.Unmarshal(t.Schema, &s); err == nil {
		if r, err := s.Resolve(nil); err == nil {
			rs = r
		} else {
			slog.Warn("agent: tool schema does not compile; arguments are not validated", "tool", t.Name, "error", err.Error())
		}
	}
	e.schemas[key] = rs
	return rs
}

// Validate checks that args is a JSON object matching the tool schema.
func (e *Executor) Validate(t Tool, args json.RawMessage) (json.RawMessage, error) {
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage(`{}`)
	}
	var obj map[string]any
	if err := json.Unmarshal(args, &obj); err != nil {
		return nil, errors.New("arguments must be a JSON object")
	}
	if rs := e.resolved(t); rs != nil {
		if err := rs.Validate(obj); err != nil {
			return nil, err
		}
	}
	return args, nil
}

// Execute runs the call. The tool must already be visible to the principal
// (policy + permission); the permission is re-checked here regardless.
func (e *Executor) Execute(ctx context.Context, tc *ToolCtx, call ai.ToolCall) ToolResult {
	start := time.Now()
	t, ok := e.reg.Get(call.Name)
	res := e.execute(ctx, tc, t, ok, call)
	res.DurationMS = time.Since(start).Milliseconds()
	res.Source = t.Source
	res.Content = truncate(res.Content, e.maxChars)

	outcome := "ok"
	if res.IsError {
		outcome = res.Code
	}
	if e.m != nil {
		src := t.Source
		if src == "" {
			src = "unknown"
		}
		e.m.AgentToolCalls.WithLabelValues(src, outcome).Inc()
	}
	// Arguments may carry personal data: log their size, not their content.
	slog.InfoContext(ctx, "agent: tool call", "execution_id", tc.ExecutionID.String(), "tool", call.Name,
		"source", t.Source, "outcome", outcome, "duration_ms", res.DurationMS, "args_bytes", len(call.Arguments),
		"result_chars", len(res.Content))
	return res
}

func (e *Executor) execute(ctx context.Context, tc *ToolCtx, t Tool, ok bool, call ai.ToolCall) (res ToolResult) {
	if !ok {
		return failed(codeUnknownTool, fmt.Sprintf("tool %q does not exist", call.Name))
	}
	if t.Permission != "" && !tc.Principal.Can(t.Permission) {
		return failed(codeForbidden, fmt.Sprintf("the user is not allowed to use %q", call.Name))
	}
	args, err := e.Validate(t, call.Arguments)
	if err != nil {
		return failed(codeInvalidArgs, "invalid arguments for "+call.Name+": "+err.Error()+". Fix them and try again.")
	}
	timeout := t.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("agent: tool panicked", "tool", call.Name, "panic", fmt.Sprint(r))
			res = failed(codeToolError, "the tool crashed")
		}
	}()
	out, err := t.run(cctx, tc, args)
	if err != nil {
		switch {
		case ctx.Err() != nil:
			return failed(codeCancelledTool, "the execution was stopped while the tool was running")
		case errors.Is(cctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
			return failed(codeTimeout, fmt.Sprintf("%s did not finish within %s", call.Name, timeout))
		}
		if ae, ok := errors.AsType[*apperr.Error](err); ok {
			code := codeToolError
			if ae.Code == "forbidden" {
				code = codeForbidden
			}
			return failed(code, ae.Message)
		}
		return failed(codeToolError, err.Error())
	}
	return ToolResult{Content: out.Content, Citations: out.Citations}
}

// argsHash is a stable fingerprint of tool arguments: keys are sorted by
// re-encoding, so formatting differences do not change it.
func argsHash(name string, args json.RawMessage) string {
	canon := canonicalJSON(args)
	sum := sha256.Sum256([]byte(name + "\x00" + canon))
	return hex.EncodeToString(sum[:])
}

func canonicalJSON(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "{}"
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return strings.TrimSpace(string(raw))
	}
	b, _ := json.Marshal(v) // map keys are sorted by encoding/json
	return string(b)
}

func truncate(s string, n int) string {
	if n <= 0 || len(s) <= n {
		return s
	}
	// Cut on a rune boundary.
	cut := n
	for cut > 0 && !utf8RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + fmt.Sprintf("\n…[truncated %d characters]", len(s)-cut)
}

func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }
