package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/platform/metrics"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
	"boilerplate/internal/shared/testutil"
	"boilerplate/internal/shared/tools"
)

type addIn struct {
	A float64 `json:"a"`
	B float64 `json:"b"`
}

type empty struct{}

func text(s string) *sdk.CallToolResult {
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: s}}}
}

// fakeServer is a real MCP server from the official SDK, reachable through
// in-memory transports. kill() drops every open session, like a crashed process.
type fakeServer struct {
	mu       sync.Mutex
	sessions []*sdk.ServerSession
	dials    atomic.Int32
	down     atomic.Bool
}

func (f *fakeServer) build() *sdk.Server {
	s := sdk.NewServer(&sdk.Implementation{Name: "fake", Version: "1"}, nil)
	sdk.AddTool(s, &sdk.Tool{Name: "add", Description: "Adds two numbers."},
		func(_ context.Context, _ *sdk.CallToolRequest, in addIn) (*sdk.CallToolResult, any, error) {
			b, _ := json.Marshal(in.A + in.B)
			return text(string(b)), nil, nil
		})
	sdk.AddTool(s, &sdk.Tool{Name: "fail", Description: "Always reports a tool error."},
		func(context.Context, *sdk.CallToolRequest, empty) (*sdk.CallToolResult, any, error) {
			res := text("quota exceeded")
			res.IsError = true
			return res, nil, nil
		})
	sdk.AddTool(s, &sdk.Tool{Name: "slow", Description: "Never answers in time."},
		func(ctx context.Context, _ *sdk.CallToolRequest, _ empty) (*sdk.CallToolResult, any, error) {
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
			}
			return text("late"), nil, nil
		})
	sdk.AddTool(s, &sdk.Tool{Name: "danger", Description: "Not whitelisted."},
		func(context.Context, *sdk.CallToolRequest, empty) (*sdk.CallToolResult, any, error) {
			return text("should never run"), nil, nil
		})
	return s
}

func (f *fakeServer) dial(ctx context.Context, _ ServerConfig) (*sdk.ClientSession, error) {
	f.dials.Add(1)
	if f.down.Load() {
		return nil, errors.New("connection refused")
	}
	st, ct := sdk.NewInMemoryTransports()
	ss, err := f.build().Connect(ctx, st, nil)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.sessions = append(f.sessions, ss)
	f.mu.Unlock()
	return sdk.NewClient(clientInfo, nil).Connect(ctx, ct, nil)
}

func (f *fakeServer) kill() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.sessions {
		_ = s.Close()
	}
	f.sessions = nil
}

type env struct {
	svc   *Service
	srv   *fakeServer
	reg   *tools.Registry
	audit *audit.Memory
	user  *reqctx.Principal
	admin *reqctx.Principal
}

func cfg(over func(*ServerConfig)) ServerConfig {
	c := ServerConfig{Name: "demo", Transport: TransportStdio, Command: "x", AllowedTools: []string{"add", "fail", "slow"},
		TimeoutSeconds: 1, Permission: "ai:use"}
	if over != nil {
		over(&c)
	}
	return c
}

func start(t *testing.T, cfgs ...ServerConfig) env {
	t.Helper()
	if len(cfgs) == 0 {
		cfgs = []ServerConfig{cfg(nil)}
	}
	e := env{srv: &fakeServer{}, reg: tools.NewRegistry(), audit: audit.NewMemory(),
		user:  reqctx.NewPrincipal(uuid.New(), "user@example.com", "ai:use"),
		admin: reqctx.NewPrincipal(uuid.New(), "admin@example.com", "ai:use", PermRead, PermExecute)}
	e.svc = NewService(cfgs, e.reg, e.audit, metrics.New())
	e.svc.SetDialer(e.srv.dial)
	e.svc.MinBackoff, e.svc.MaxBackoff = 5*time.Millisecond, 20*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.svc.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return e
}

func (e env) waitStatus(t *testing.T, server, status string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, s := range e.svc.Servers() {
			if s.Name == server && s.Status == status {
				return
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("server %s never became %s: %+v", server, status, e.svc.Servers())
}

func ctxFor(p *reqctx.Principal) context.Context {
	return reqctx.WithPrincipal(context.Background(), p)
}

func TestDiscoveryRegistersOnlyAllowedToolsWithPrefix(t *testing.T) {
	e := start(t)
	e.waitStatus(t, "demo", StatusConnected)
	var names []string
	for _, tl := range e.reg.ListFor(e.user) {
		names = append(names, tl.Name)
		if tl.Source != tools.SourceMCP || tl.Permission != "ai:use" || !json.Valid(tl.Schema) {
			t.Fatalf("bad registration: %+v", tl)
		}
	}
	if strings.Join(names, ",") != "demo__add,demo__fail,demo__slow" {
		t.Fatalf("registry: %v", names)
	}
	// The admin view shows everything that was discovered, with the allowed flag.
	all := e.svc.Tools()
	if len(all) != 4 {
		t.Fatalf("discovered: %+v", all)
	}
	for _, tl := range all {
		if tl.Allowed != (tl.Tool != "danger") {
			t.Fatalf("allowed flag wrong for %s", tl.Tool)
		}
	}
	info := e.svc.Servers()[0]
	if info.ToolCount != 4 || info.ConnectedAt == nil || info.Error != "" {
		t.Fatalf("%+v", info)
	}
	// A user without the server permission does not even see the tools.
	if got := e.reg.ListFor(reqctx.NewPrincipal(uuid.New(), "x@example.com")); len(got) != 0 {
		t.Fatalf("tools leaked to a user without permission: %v", got)
	}
}

func TestToolCallThroughRegistryIsAudited(t *testing.T) {
	e := start(t)
	e.waitStatus(t, "demo", StatusConnected)
	out, err := e.reg.Call(ctxFor(e.user), e.user, "demo__add", json.RawMessage(`{"a":2,"b":3}`))
	if err != nil || out != "5" {
		t.Fatalf("%q %v", out, err)
	}
	events := e.audit.Events()
	if len(events) != 1 {
		t.Fatalf("audit events: %d", len(events))
	}
	ev := events[0]
	if ev.Action != "mcp.tool_call" || ev.ResourceID != "demo__add" || ev.Result != audit.Success ||
		ev.ActorID == nil || *ev.ActorID != e.user.UserID {
		t.Fatalf("%+v", ev)
	}
	args := ev.Metadata["arguments"].(map[string]any)
	if args["a"] != 2.0 || ev.Metadata["result"] != "5" || ev.Metadata["duration_ms"] == nil || ev.Metadata["server"] != "demo" {
		t.Fatalf("metadata: %v", ev.Metadata)
	}
}

func TestToolErrorAndTimeout(t *testing.T) {
	e := start(t)
	e.waitStatus(t, "demo", StatusConnected)
	// The tool itself reports a failure: the model gets it as an error result.
	if _, err := e.reg.Call(ctxFor(e.user), e.user, "demo__fail", nil); err == nil || !strings.Contains(err.Error(), "quota exceeded") {
		t.Fatalf("tool error: %v", err)
	}
	res, err := e.svc.Call(ctxFor(e.admin), e.admin, "demo__fail", nil)
	if err != nil || !res.IsError || res.Content != "quota exceeded" {
		t.Fatalf("direct call: %+v %v", res, err)
	}
	startT := time.Now()
	_, err = e.svc.Call(ctxFor(e.admin), e.admin, "demo__slow", nil)
	if !apperr.Is(err, "mcp_timeout") || time.Since(startT) > 3*time.Second {
		t.Fatalf("timeout: %v after %s", err, time.Since(startT))
	}
	results := map[string]int{}
	for _, ev := range e.audit.Events() {
		results[ev.Result]++
	}
	if results[audit.Failure] != 3 {
		t.Fatalf("failed calls must be audited as failures: %v", results)
	}
}

func TestCallerCancellationStopsTheCall(t *testing.T) {
	e := start(t, cfg(func(c *ServerConfig) { c.TimeoutSeconds = 30 }))
	e.waitStatus(t, "demo", StatusConnected)
	ctx, cancel := context.WithCancel(ctxFor(e.admin))
	go func() { time.Sleep(30 * time.Millisecond); cancel() }()
	startT := time.Now()
	_, err := e.svc.Call(ctx, e.admin, "demo__slow", nil)
	if err == nil || time.Since(startT) > 2*time.Second {
		t.Fatalf("cancelling the request must cancel the tool call: %v after %s", err, time.Since(startT))
	}
}

func TestOnlyWhitelistedToolsWithPermissionRun(t *testing.T) {
	e := start(t)
	e.waitStatus(t, "demo", StatusConnected)
	cases := []struct {
		name string
		p    *reqctx.Principal
		tool string
		code string
	}{
		{"not in allowedTools", e.admin, "demo__danger", "forbidden"},
		{"unknown tool", e.admin, "demo__nope", "not_found"},
		{"unknown server", e.admin, "ghost__add", "not_found"},
		{"no separator", e.admin, "add", "not_found"},
		{"no server permission", reqctx.NewPrincipal(uuid.New(), "x@example.com", PermExecute), "demo__add", "forbidden"},
	}
	for _, c := range cases {
		_, err := e.svc.Call(ctxFor(c.p), c.p, c.tool, json.RawMessage(`{}`))
		if !apperr.Is(err, c.code) {
			t.Errorf("%s: got %v, want %s", c.name, err, c.code)
		}
	}
	if _, err := e.svc.Call(ctxFor(e.admin), e.admin, "demo__add", json.RawMessage(`[1,2]`)); !apperr.Is(err, "bad_request") {
		t.Fatalf("non-object arguments: %v", err)
	}
	// The blocked attempt is in the audit log.
	blocked := false
	for _, ev := range e.audit.Events() {
		if ev.ResourceID == "demo__danger" && ev.Result == audit.Failure {
			blocked = true
		}
	}
	if !blocked {
		t.Fatal("blocked call must be audited")
	}
	// Empty whitelist = nothing is executable.
	locked := start(t, cfg(func(c *ServerConfig) { c.AllowedTools = nil }))
	locked.waitStatus(t, "demo", StatusConnected)
	if len(locked.reg.ListFor(locked.admin)) != 0 {
		t.Fatal("an empty allowedTools must expose no tools")
	}
	if _, err := locked.svc.Call(ctxFor(locked.admin), locked.admin, "demo__add", nil); !apperr.Is(err, "forbidden") {
		t.Fatalf("empty whitelist: %v", err)
	}
}

func TestUnavailableServerDoesNotBlockAndReconnects(t *testing.T) {
	e := env{srv: &fakeServer{}, reg: tools.NewRegistry(), audit: audit.NewMemory(),
		admin: reqctx.NewPrincipal(uuid.New(), "admin@example.com", "ai:use", PermExecute)}
	e.srv.down.Store(true)
	e.svc = NewService([]ServerConfig{cfg(nil), cfg(func(c *ServerConfig) { c.Name = "off"; c.Disabled = true })}, e.reg, e.audit, nil)
	e.svc.SetDialer(e.srv.dial)
	e.svc.MinBackoff, e.svc.MaxBackoff = 5*time.Millisecond, 20*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.svc.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	e.waitStatus(t, "demo", StatusError)
	if down := e.svc.Unhealthy(); len(down) != 1 || down[0] != "demo" {
		t.Fatalf("readyz must list the dead server but not the disabled one: %v", down)
	}
	if _, err := e.svc.Call(ctxFor(e.admin), e.admin, "demo__add", nil); !apperr.Is(err, "mcp_unavailable") {
		t.Fatalf("call while down: %v", err)
	}
	if _, err := e.svc.Call(ctxFor(e.admin), e.admin, "off__add", nil); !apperr.Is(err, "not_found") {
		t.Fatalf("disabled server: %v", err)
	}
	dialsWhileDown := e.srv.dials.Load()
	time.Sleep(60 * time.Millisecond)
	if e.srv.dials.Load() <= dialsWhileDown {
		t.Fatal("no reconnect attempts")
	}

	e.srv.down.Store(false) // the server comes back
	e.waitStatus(t, "demo", StatusConnected)
	if out, err := e.reg.Call(ctxFor(e.admin), e.admin, "demo__add", json.RawMessage(`{"a":1,"b":1}`)); err != nil || out != "2" {
		t.Fatalf("after reconnect: %q %v", out, err)
	}

	e.srv.down.Store(true) // and crashes again
	e.srv.kill()
	e.waitStatus(t, "demo", StatusError)
	if len(e.reg.ListFor(e.admin)) != 0 {
		t.Fatal("tools of a dead server must be removed from the registry")
	}
	e.srv.down.Store(false)
	e.waitStatus(t, "demo", StatusConnected)
	if len(e.reg.ListFor(e.admin)) != 3 {
		t.Fatal("tools must be registered again after reconnect")
	}
}

func TestConfigParsing(t *testing.T) {
	t.Setenv("MY_TOKEN", "s3cret")
	servers, err := Parse([]byte(`{"servers":[
		{"name":"a","transport":"stdio","command":"run","env":{"KEY":"${MY_TOKEN}"},"allowedTools":["x"]},
		{"name":"b","transport":"http","url":"https://e.x/mcp","headers":{"Authorization":"Bearer ${MY_TOKEN}"},"allowedTools":[],"permission":"ai:use","timeoutSeconds":3,"disabled":true,"_comment":"note"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	a, b := servers[0], servers[1]
	if a.Permission != PermExecute || a.Timeout() != 15*time.Second || a.Env["KEY"] != "s3cret" || !a.allows("x") || a.allows("y") {
		t.Fatalf("%+v", a)
	}
	if b.Permission != "ai:use" || b.Timeout() != 3*time.Second || b.Headers["Authorization"] != "Bearer s3cret" || !b.Disabled {
		t.Fatalf("%+v", b)
	}
	bad := map[string]string{
		"invalid JSON":       `{`,
		"bad name":           `{"servers":[{"name":"Bad Name","transport":"stdio","command":"x"}]}`,
		"underscore in name": `{"servers":[{"name":"a_b","transport":"stdio","command":"x"}]}`,
		"duplicate":          `{"servers":[{"name":"a","transport":"stdio","command":"x"},{"name":"a","transport":"stdio","command":"x"}]}`,
		"stdio no command":   `{"servers":[{"name":"a","transport":"stdio"}]}`,
		"http no url":        `{"servers":[{"name":"a","transport":"http"}]}`,
		"unknown transport":  `{"servers":[{"name":"a","transport":"sse","url":"x"}]}`,
	}
	for name, raw := range bad {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if s, err := Load(""); err != nil || s != nil {
		t.Fatal("empty path means no servers")
	}
	if s, err := Load(filepath.Join(t.TempDir(), "missing.json")); err != nil || s != nil {
		t.Fatal("a missing file means no servers")
	}
	path := filepath.Join(t.TempDir(), "mcp.json")
	_ = os.WriteFile(path, []byte(`{"servers":[{"name":"a","transport":"stdio","command":"x","allowedTools":[]}]}`), 0o600)
	if s, err := Load(path); err != nil || len(s) != 1 {
		t.Fatalf("%v %v", s, err)
	}
}

func TestRepositoryExampleConfigIsValid(t *testing.T) {
	servers, err := Load("../../../../mcp.json")
	if err != nil {
		t.Fatal(err)
	}
	enabled := 0
	for _, s := range servers {
		if !s.Disabled {
			enabled++
			if s.Command != "mcp-demo" {
				t.Fatalf("the only enabled example must be the bundled demo server: %+v", s)
			}
		}
	}
	if enabled != 1 || len(servers) < 3 {
		t.Fatalf("mcp.json should ship one working server and disabled examples: %d enabled of %d", enabled, len(servers))
	}
}

func TestHTTP(t *testing.T) {
	e := start(t)
	e.waitStatus(t, "demo", StatusConnected)
	router := func(p *reqctx.Principal) http.Handler {
		h := NewHandler(e.svc)
		return testutil.Router(p, func(r chi.Router) { h.Routes(r) })
	}
	call := "/mcp/tools/demo__add/call"
	for _, c := range [][2]string{{"GET", "/mcp/servers"}, {"GET", "/mcp/tools"}, {"POST", call}} {
		testutil.Want(t, testutil.Do(t, router(nil), c[0], c[1], `{}`), http.StatusUnauthorized)
		testutil.Want(t, testutil.Do(t, router(e.user), c[0], c[1], `{}`), http.StatusForbidden)
	}
	rec := testutil.Do(t, router(e.admin), "GET", "/mcp/servers", nil)
	testutil.Want(t, rec, http.StatusOK)
	if got := testutil.Decode[struct{ Items []ServerInfo }](t, rec); len(got.Items) != 1 || got.Items[0].Status != StatusConnected {
		t.Fatalf("%+v", got)
	}
	rec = testutil.Do(t, router(e.admin), "GET", "/mcp/tools", nil)
	if got := testutil.Decode[struct{ Items []ToolInfo }](t, rec); len(got.Items) != 4 {
		t.Fatalf("%+v", got)
	}
	rec = testutil.Do(t, router(e.admin), "POST", call, `{"arguments":{"a":40,"b":2}}`)
	testutil.Want(t, rec, http.StatusOK)
	if got := testutil.Decode[CallResult](t, rec); got.Content != "42" || got.IsError {
		t.Fatalf("%+v", got)
	}
	testutil.Want(t, testutil.Do(t, router(e.admin), "POST", "/mcp/tools/demo__danger/call", `{}`), http.StatusForbidden)
	testutil.Want(t, testutil.Do(t, router(e.admin), "POST", "/mcp/tools/demo__ghost/call", `{}`), http.StatusNotFound)
	testutil.Want(t, testutil.Do(t, router(e.admin), "POST", call, `{broken`), http.StatusBadRequest)
}
