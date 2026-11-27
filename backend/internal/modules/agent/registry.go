package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/modules/ai"
	"boilerplate/internal/shared/reqctx"
	"boilerplate/internal/shared/tools"
)

// SourceBuiltin marks tools that live inside the agent (RAG search, memory).
// Local and MCP tools keep the sources of the shared registry.
const SourceBuiltin = "builtin"

// ToolCtx is what a built-in tool knows about the call besides its arguments.
type ToolCtx struct {
	Principal      *reqctx.Principal
	ExecutionID    uuid.UUID
	ConversationID uuid.UUID
	Options        Options
	// Emit records an execution event (e.g. a memory change) for the UI.
	Emit func(typ string, data any)
}

// ToolOutput is a tool result; Citations are shown to the user as sources.
type ToolOutput struct {
	Content   string
	Citations []ai.Citation
}

type BuiltinHandler func(ctx context.Context, tc *ToolCtx, args json.RawMessage) (ToolOutput, error)

// Tool is the single tool interface of the agent. Built-in, local Go and MCP
// tools look the same to the runtime: ID, name, description, JSON Schema,
// permission, timeout and a handler.
type Tool struct {
	ID          string
	Name        string
	Description string
	Source      string
	Permission  string
	Schema      json.RawMessage
	Timeout     time.Duration
	run         BuiltinHandler
}

func (t Tool) def() ai.ToolDef {
	return ai.ToolDef{Name: t.Name, Description: t.Description, Schema: t.Schema}
}

// Registry merges the agent's built-in tools with the application-wide
// registry (local tools + MCP tools discovered at runtime). It does not copy
// the shared registry: MCP tools that appear or disappear are seen on the
// next call.
type Registry struct {
	shared   *tools.Registry
	mu       sync.RWMutex
	builtins map[string]Tool
}

func NewRegistry(shared *tools.Registry) *Registry {
	return &Registry{shared: shared, builtins: map[string]Tool{}}
}

var toolNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// RegisterBuiltin adds an agent-only tool. Built-ins win over shared tools
// with the same name so the agent's own semantics cannot be shadowed.
func (r *Registry) RegisterBuiltin(t Tool, h BuiltinHandler) error {
	if !toolNameRe.MatchString(t.Name) {
		return fmt.Errorf("agent: invalid tool name %q", t.Name)
	}
	if h == nil {
		return fmt.Errorf("agent: tool %q has no handler", t.Name)
	}
	if len(t.Schema) == 0 {
		t.Schema = json.RawMessage(`{"type":"object","properties":{}}`)
	}
	if t.Timeout == 0 {
		t.Timeout = 15 * time.Second
	}
	t.Source, t.ID, t.run = SourceBuiltin, SourceBuiltin+":"+t.Name, h
	r.mu.Lock()
	r.builtins[t.Name] = t
	r.mu.Unlock()
	return nil
}

func (r *Registry) MustRegisterBuiltin(t Tool, h BuiltinHandler) {
	if err := r.RegisterBuiltin(t, h); err != nil {
		panic(err)
	}
}

func (r *Registry) wrapShared(st tools.Tool) Tool {
	name := st.Name
	return Tool{ID: st.Source + ":" + st.Name, Name: st.Name, Description: st.Description, Source: st.Source,
		Permission: st.Permission, Schema: st.Schema, Timeout: st.Timeout,
		run: func(ctx context.Context, tc *ToolCtx, args json.RawMessage) (ToolOutput, error) {
			// The shared registry re-checks the permission and applies its own
			// timeout; MCP tools are audited inside the MCP module.
			out, err := r.shared.Call(ctx, tc.Principal, name, args)
			return ToolOutput{Content: out}, err
		}}
}

// Get returns a tool by name regardless of permissions (the executor checks them).
func (r *Registry) Get(name string) (Tool, bool) {
	r.mu.RLock()
	t, ok := r.builtins[name]
	r.mu.RUnlock()
	if ok {
		return t, true
	}
	if r.shared == nil {
		return Tool{}, false
	}
	st, ok := r.shared.Get(name)
	if !ok {
		return Tool{}, false
	}
	return r.wrapShared(st), true
}

// ListFor returns every tool the principal may call, sorted by name so the
// tool list sent to the model is deterministic.
func (r *Registry) ListFor(p *reqctx.Principal) []Tool {
	seen := map[string]bool{}
	var out []Tool
	r.mu.RLock()
	for _, t := range r.builtins {
		if t.Permission == "" || p.Can(t.Permission) {
			out = append(out, t)
		}
		seen[t.Name] = true
	}
	r.mu.RUnlock()
	if r.shared != nil {
		for _, st := range r.shared.ListFor(p) {
			if !seen[st.Name] {
				out = append(out, r.wrapShared(st))
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
