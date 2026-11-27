package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/platform/breaker"
	"boilerplate/internal/platform/metrics"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
	"boilerplate/internal/shared/tools"
)

const (
	StatusConnected  = "connected"
	StatusConnecting = "connecting"
	StatusError      = "error"
	StatusDisabled   = "disabled"
)

// Dialer opens a session to a server. The default uses the official SDK
// transports; tests inject in-memory transports.
type Dialer func(ctx context.Context, cfg ServerConfig) (*sdk.ClientSession, error)

type server struct {
	cfg     ServerConfig
	breaker *breaker.Breaker

	mu          sync.RWMutex
	status      string
	err         string
	session     *sdk.ClientSession
	tools       []*sdk.Tool
	connectedAt *time.Time
}

func (s *server) set(status, errMsg string) {
	s.mu.Lock()
	s.status, s.err = status, errMsg
	if status != StatusConnected {
		s.session, s.tools = nil, nil
	}
	s.mu.Unlock()
}

type Service struct {
	servers  map[string]*server
	order    []string
	registry *tools.Registry
	audit    audit.Recorder
	metrics  *metrics.Metrics
	dial     Dialer
	// Backoff bounds for reconnects.
	MinBackoff, MaxBackoff time.Duration
}

func NewService(cfgs []ServerConfig, registry *tools.Registry, rec audit.Recorder, m *metrics.Metrics) *Service {
	s := &Service{servers: map[string]*server{}, registry: registry, audit: rec, metrics: m,
		dial: defaultDial, MinBackoff: time.Second, MaxBackoff: time.Minute}
	for _, c := range cfgs {
		st := StatusConnecting
		if c.Disabled {
			st = StatusDisabled
		}
		s.servers[c.Name] = &server{cfg: c, status: st, breaker: breaker.New(5, 15*time.Second)}
		s.order = append(s.order, c.Name)
	}
	return s
}

// SetDialer replaces the transport factory (tests).
func (s *Service) SetDialer(d Dialer) { s.dial = d }

var clientInfo = &sdk.Implementation{Name: "boilerplate", Version: "0.1.0"}

type headerTransport struct {
	headers map[string]string
	base    http.RoundTripper
}

func (h headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range h.headers {
		r.Header.Set(k, v)
	}
	return h.base.RoundTrip(r)
}

func defaultDial(ctx context.Context, cfg ServerConfig) (*sdk.ClientSession, error) {
	client := sdk.NewClient(clientInfo, nil)
	switch cfg.Transport {
	case TransportStdio:
		cmd := exec.Command(cfg.Command, cfg.Args...)
		cmd.Env = os.Environ()
		for k, v := range cfg.Env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		cmd.Stderr = os.Stderr
		return client.Connect(ctx, &sdk.CommandTransport{Command: cmd}, nil)
	case TransportHTTP:
		t := &sdk.StreamableClientTransport{Endpoint: cfg.URL}
		if len(cfg.Headers) > 0 {
			t.HTTPClient = &http.Client{Transport: headerTransport{headers: cfg.Headers, base: http.DefaultTransport}}
		}
		return client.Connect(ctx, t, nil)
	}
	return nil, fmt.Errorf("unsupported transport %q", cfg.Transport)
}

// Run connects to every enabled server and keeps the connections alive with
// exponential backoff. A failing server never blocks the others or the app.
func (s *Service) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, name := range s.order {
		srv := s.servers[name]
		if srv.cfg.Disabled {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.supervise(ctx, srv)
		}()
	}
	wg.Wait()
}

func (s *Service) supervise(ctx context.Context, srv *server) {
	backoff := s.MinBackoff
	for ctx.Err() == nil {
		srv.set(StatusConnecting, "")
		err := s.connect(ctx, srv)
		if err == nil {
			backoff = s.MinBackoff
			srv.mu.RLock()
			session := srv.session
			srv.mu.RUnlock()
			// Blocks until the server goes away or we shut down.
			done := make(chan error, 1)
			go func() { done <- session.Wait() }()
			select {
			case <-ctx.Done():
				_ = session.Close()
				s.registry.UnregisterPrefix(srv.cfg.Name + Separator)
				srv.set(StatusError, "shutting down")
				return
			case werr := <-done:
				err = errors.New("connection closed")
				if werr != nil {
					err = werr
				}
			}
		}
		if ctx.Err() != nil {
			return
		}
		s.registry.UnregisterPrefix(srv.cfg.Name + Separator)
		srv.set(StatusError, err.Error())
		slog.Warn("mcp: server unavailable, will retry", "server", srv.cfg.Name, "error", err.Error(), "retry_in", backoff.String())
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff *= 2; backoff > s.MaxBackoff {
			backoff = s.MaxBackoff
		}
	}
}

// connect opens a session, discovers tools and registers the allowed ones.
func (s *Service) connect(ctx context.Context, srv *server) error {
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	session, err := s.dial(cctx, srv.cfg)
	if err != nil {
		return err
	}
	var discovered []*sdk.Tool
	for tool, err := range session.Tools(cctx, nil) {
		if err != nil {
			_ = session.Close()
			return fmt.Errorf("list tools: %w", err)
		}
		discovered = append(discovered, tool)
	}
	sort.Slice(discovered, func(i, j int) bool { return discovered[i].Name < discovered[j].Name })
	registered := 0
	for _, t := range discovered {
		if !srv.cfg.allows(t.Name) {
			continue // discovered but not whitelisted: visible in the admin UI, never executable
		}
		name := srv.cfg.Name + Separator + t.Name
		schema, _ := json.Marshal(t.InputSchema)
		toolName := t.Name
		err := s.registry.Register(tools.Tool{
			Name: name, Description: t.Description, Source: tools.SourceMCP, Permission: srv.cfg.Permission,
			Schema: schema, Timeout: srv.cfg.Timeout() + time.Second,
			Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
				res, err := s.execute(ctx, srv, toolName, args)
				if err != nil {
					return "", err
				}
				if res.IsError {
					return "", errors.New(res.Content)
				}
				return res.Content, nil
			},
		})
		if err != nil {
			slog.Warn("mcp: tool skipped", "server", srv.cfg.Name, "tool", t.Name, "error", err.Error())
			continue
		}
		registered++
	}
	now := time.Now().UTC()
	srv.mu.Lock()
	srv.status, srv.err, srv.session, srv.tools, srv.connectedAt = StatusConnected, "", session, discovered, &now
	srv.mu.Unlock()
	slog.Info("mcp: server connected", "server", srv.cfg.Name, "tools", len(discovered), "allowed", registered)
	return nil
}

type CallResult struct {
	Content    string `json:"content"`
	IsError    bool   `json:"is_error"`
	DurationMS int64  `json:"duration_ms"`
}

// execute calls a tool on a connected server with a timeout and records the
// call in the audit log (who, which tool, arguments, duration, outcome).
// Callers have already checked the user's permission.
func (s *Service) execute(ctx context.Context, srv *server, tool string, args json.RawMessage) (CallResult, error) {
	if !srv.cfg.allows(tool) {
		s.finish(ctx, srv, "blocked", audit.Event{Action: "mcp.tool_call", ResourceType: "mcp_tool",
			ResourceID: srv.cfg.Name + Separator + tool, Result: audit.Failure,
			Metadata: map[string]any{"server": srv.cfg.Name, "tool": tool, "error": "not in allowedTools"}})
		return CallResult{}, apperr.Forbidden(fmt.Sprintf("tool %q of MCP server %q is not in allowedTools", tool, srv.cfg.Name))
	}
	srv.mu.RLock()
	session := srv.session
	srv.mu.RUnlock()
	name := srv.cfg.Name + Separator + tool
	if session == nil {
		return CallResult{}, apperr.Unavailable("mcp_unavailable", fmt.Sprintf("MCP server %q is not connected", srv.cfg.Name)).WithRetryAfter(5)
	}
	var parsed map[string]any
	if len(args) > 0 {
		if err := json.Unmarshal(args, &parsed); err != nil {
			return CallResult{}, apperr.BadRequest("tool arguments must be a JSON object")
		}
	}
	if err := srv.breaker.Allow(); err != nil {
		return CallResult{}, apperr.Unavailable("mcp_unavailable", fmt.Sprintf("MCP server %q is failing; calls are paused", srv.cfg.Name)).WithRetryAfter(15)
	}
	cctx, cancel := context.WithTimeout(ctx, srv.cfg.Timeout())
	defer cancel()
	start := time.Now()
	res, err := session.CallTool(cctx, &sdk.CallToolParams{Name: tool, Arguments: parsed})
	dur := time.Since(start)
	// A tool reporting isError is a working server: only transport failures count.
	srv.breaker.Done(err)

	out := CallResult{DurationMS: dur.Milliseconds()}
	event := audit.Event{Action: "mcp.tool_call", ResourceType: "mcp_tool", ResourceID: name,
		Metadata: map[string]any{"server": srv.cfg.Name, "tool": tool, "arguments": parsed, "duration_ms": out.DurationMS}}
	outcome := "ok"
	switch {
	case err != nil:
		outcome = "error"
		event.Result = audit.Failure
		event.Metadata["error"] = err.Error()
		s.finish(ctx, srv, outcome, event)
		if errors.Is(cctx.Err(), context.DeadlineExceeded) {
			return out, apperr.New(http.StatusGatewayTimeout, "mcp_timeout", fmt.Sprintf("MCP tool %q timed out after %s", name, srv.cfg.Timeout()))
		}
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, apperr.New(http.StatusBadGateway, "mcp_error", fmt.Sprintf("MCP tool %q failed: %s", name, err.Error()))
	case res.IsError:
		outcome = "tool_error"
		event.Result = audit.Failure
	}
	out.Content, out.IsError = renderContent(res), res.IsError
	event.Metadata["result"] = truncate(out.Content, 500)
	s.finish(ctx, srv, outcome, event)
	return out, nil
}

func (s *Service) finish(ctx context.Context, srv *server, outcome string, e audit.Event) {
	if s.metrics != nil {
		s.metrics.MCPCalls.WithLabelValues(srv.cfg.Name, outcome).Inc()
	}
	s.audit.Record(ctx, e)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func renderContent(res *sdk.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if t, ok := c.(*sdk.TextContent); ok {
			parts = append(parts, t.Text)
		} else {
			parts = append(parts, "[non-text content omitted]")
		}
	}
	if len(parts) == 0 && res.StructuredContent != nil {
		if b, err := json.Marshal(res.StructuredContent); err == nil {
			return string(b)
		}
	}
	return strings.Join(parts, "\n")
}

// Call is the direct API path: POST /mcp/tools/{name}/call.
func (s *Service) Call(ctx context.Context, p *reqctx.Principal, fullName string, args json.RawMessage) (CallResult, error) {
	serverName, tool, ok := strings.Cut(fullName, Separator)
	srv := s.servers[serverName]
	if !ok || srv == nil || srv.cfg.Disabled {
		return CallResult{}, apperr.NotFound("MCP tool " + fullName)
	}
	if !p.Can(srv.cfg.Permission) {
		return CallResult{}, apperr.MissingPermission(srv.cfg.Permission)
	}
	srv.mu.RLock()
	known := srv.session == nil // while disconnected we cannot tell; let execute report it
	for _, t := range srv.tools {
		if t.Name == tool {
			known = true
		}
	}
	srv.mu.RUnlock()
	if !known {
		return CallResult{}, apperr.NotFound("MCP tool " + fullName)
	}
	return s.execute(ctx, srv, tool, args)
}

type ServerInfo struct {
	Name         string     `json:"name"`
	Transport    string     `json:"transport"`
	Status       string     `json:"status"`
	Error        string     `json:"error"`
	ToolCount    int        `json:"tool_count"`
	AllowedTools []string   `json:"allowed_tools"`
	Permission   string     `json:"permission"`
	ConnectedAt  *time.Time `json:"connected_at"`
}

func (s *Service) Servers() []ServerInfo {
	out := make([]ServerInfo, 0, len(s.order))
	for _, name := range s.order {
		srv := s.servers[name]
		srv.mu.RLock()
		allowed := srv.cfg.AllowedTools
		if allowed == nil {
			allowed = []string{}
		}
		out = append(out, ServerInfo{Name: name, Transport: srv.cfg.Transport, Status: srv.status, Error: srv.err,
			ToolCount: len(srv.tools), AllowedTools: allowed, Permission: srv.cfg.Permission, ConnectedAt: srv.connectedAt})
		srv.mu.RUnlock()
	}
	return out
}

type ToolInfo struct {
	Name        string          `json:"name"`
	Server      string          `json:"server"`
	Tool        string          `json:"tool"`
	Description string          `json:"description"`
	Allowed     bool            `json:"allowed"`
	Permission  string          `json:"permission"`
	InputSchema json.RawMessage `json:"input_schema"`
}

// Tools lists every discovered tool, including the ones not whitelisted.
func (s *Service) Tools() []ToolInfo {
	out := []ToolInfo{}
	for _, name := range s.order {
		srv := s.servers[name]
		srv.mu.RLock()
		for _, t := range srv.tools {
			schema, _ := json.Marshal(t.InputSchema)
			out = append(out, ToolInfo{Name: name + Separator + t.Name, Server: name, Tool: t.Name, Description: t.Description,
				Allowed: srv.cfg.allows(t.Name), Permission: srv.cfg.Permission, InputSchema: schema})
		}
		srv.mu.RUnlock()
	}
	return out
}

// Unhealthy returns the enabled servers that are not connected (for /readyz).
func (s *Service) Unhealthy() []string {
	var out []string
	for _, info := range s.Servers() {
		if info.Status != StatusConnected && info.Status != StatusDisabled {
			out = append(out, info.Name)
		}
	}
	return out
}
