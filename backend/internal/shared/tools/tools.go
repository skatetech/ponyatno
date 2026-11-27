// Package tools is the single registry of tools the model may call. Local Go
// functions and MCP tools are registered the same way and are indistinguishable
// to the model.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
)

const (
	SourceLocal = "local"
	SourceMCP   = "mcp"
)

// Handler executes a tool. args is the raw JSON object produced by the model.
// A returned error is shown to the model as a failed tool result.
type Handler func(ctx context.Context, args json.RawMessage) (string, error)

type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Source      string          `json:"source"`
	Permission  string          `json:"permission"`   // required to see and call the tool
	Schema      json.RawMessage `json:"input_schema"` // JSON Schema of the arguments (type: object)
	Handler     Handler         `json:"-"`
	Timeout     time.Duration   `json:"-"`
}

// nameRe is the intersection of what OpenAI-compatible and Anthropic APIs accept.
var nameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

var emptySchema = json.RawMessage(`{"type":"object","properties":{}}`)

type Registry struct {
	mu    sync.RWMutex
	tools map[string]Tool
}

func NewRegistry() *Registry { return &Registry{tools: map[string]Tool{}} }

// Register adds or replaces a tool.
func (r *Registry) Register(t Tool) error {
	if !nameRe.MatchString(t.Name) {
		return fmt.Errorf("tools: invalid tool name %q (allowed: letters, digits, _ and -, up to 64)", t.Name)
	}
	if t.Handler == nil {
		return fmt.Errorf("tools: tool %q has no handler", t.Name)
	}
	if len(t.Schema) == 0 {
		t.Schema = emptySchema
	}
	if t.Source == "" {
		t.Source = SourceLocal
	}
	if t.Timeout == 0 {
		t.Timeout = 30 * time.Second
	}
	r.mu.Lock()
	r.tools[t.Name] = t
	r.mu.Unlock()
	return nil
}

// MustRegister panics on an invalid definition (programmer error at startup).
func (r *Registry) MustRegister(t Tool) {
	if err := r.Register(t); err != nil {
		panic(err)
	}
}

// UnregisterPrefix removes every tool whose name starts with prefix
// (used when an MCP server disconnects).
func (r *Registry) UnregisterPrefix(prefix string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for name := range r.tools {
		if strings.HasPrefix(name, prefix) {
			delete(r.tools, name)
		}
	}
}

func (r *Registry) Get(name string) (Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

// ListFor returns the tools the principal is allowed to use, sorted by name
// so the tool list sent to the model is deterministic.
func (r *Registry) ListFor(p *reqctx.Principal) []Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Tool, 0, len(r.tools))
	for _, t := range r.tools {
		if t.Permission == "" || p.Can(t.Permission) {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Call runs a tool on behalf of the principal with a per-call timeout.
// Unknown tools and missing permissions are explicit errors.
func (r *Registry) Call(ctx context.Context, p *reqctx.Principal, name string, args json.RawMessage) (string, error) {
	t, ok := r.Get(name)
	if !ok {
		return "", apperr.NotFound("tool " + name)
	}
	if t.Permission != "" && !p.Can(t.Permission) {
		return "", apperr.MissingPermission(t.Permission)
	}
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage(`{}`)
	}
	if !json.Valid(args) {
		return "", apperr.BadRequest("tool arguments are not valid JSON")
	}
	ctx, cancel := context.WithTimeout(ctx, t.Timeout)
	defer cancel()
	return t.Handler(ctx, args)
}
