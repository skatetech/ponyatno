package agent

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"boilerplate/internal/platform/sse"
	"boilerplate/internal/shared/pagination"
	"boilerplate/internal/shared/reqctx"
	"boilerplate/internal/shared/testutil"
)

func (e *env) router(p *reqctx.Principal) http.Handler {
	h := NewHandler(e.svc, sse.NewLimiter(3, nil))
	noLimit := func(next http.Handler) http.Handler { return next }
	return testutil.Router(p, func(r chi.Router) {
		h.Routes(r)
		h.StreamRoutes(r, noLimit)
	})
}

func TestHandlerChatAndOwnership(t *testing.T) {
	e := newEnv(t, envOpt{})
	alice := e.router(e.alice)

	rec := testutil.Do(t, alice, http.MethodPost, "/agent/chat", map[string]any{"message": "hello", "mode": "direct"})
	testutil.Want(t, rec, http.StatusOK)
	resp := testutil.Decode[ChatResponse](t, rec)
	if resp.Execution.Status != StatusCompleted || resp.Message == nil || resp.Message.Content != "Mock answer to: hello" {
		t.Fatalf("%+v", resp)
	}
	cid, xid := resp.ConversationID.String(), resp.Execution.ID.String()

	for _, path := range []string{"/agent/conversations/" + cid, "/agent/executions/" + xid} {
		testutil.Want(t, testutil.Do(t, alice, http.MethodGet, path, nil), http.StatusOK)
		// Foreign resources look like they do not exist.
		rec := testutil.Do(t, e.router(e.bob), http.MethodGet, path, nil)
		testutil.Want(t, rec, http.StatusNotFound)
	}
	testutil.Want(t, testutil.Do(t, e.router(e.bob), http.MethodPost, "/agent/executions/"+xid+"/cancel", nil), http.StatusNotFound)
	testutil.Want(t, testutil.Do(t, e.router(e.bob), http.MethodGet, "/agent/executions/"+xid+"/events", nil), http.StatusNotFound)
	testutil.Want(t, testutil.Do(t, e.router(e.bob), http.MethodDelete, "/agent/conversations/"+cid, nil), http.StatusNotFound)

	list := testutil.Decode[pagination.Response[Conversation]](t, testutil.Do(t, alice, http.MethodGet, "/agent/conversations", nil))
	if list.Meta.Total != 1 || list.Items[0].ID.String() != cid {
		t.Fatalf("%+v", list)
	}
	bobs := testutil.Decode[pagination.Response[Conversation]](t, testutil.Do(t, e.router(e.bob), http.MethodGet, "/agent/conversations", nil))
	if bobs.Meta.Total != 0 {
		t.Fatal("conversations leaked across users")
	}
	testutil.Want(t, testutil.Do(t, alice, http.MethodDelete, "/agent/conversations/"+cid, nil), http.StatusNoContent)
}

func TestHandlerValidationAndAuth(t *testing.T) {
	e := newEnv(t, envOpt{})
	alice := e.router(e.alice)

	rec := testutil.Do(t, alice, http.MethodPost, "/agent/chat", map[string]any{"message": "  ", "mode": "turbo"})
	testutil.Want(t, rec, http.StatusUnprocessableEntity)
	if testutil.ErrorCode(t, rec) != "validation_failed" {
		t.Fatal(rec.Body.String())
	}
	testutil.Want(t, testutil.Do(t, alice, http.MethodPost, "/agent/chat", "{bad"), http.StatusBadRequest)
	testutil.Want(t, testutil.Do(t, alice, http.MethodGet, "/agent/executions/not-a-uuid", nil), http.StatusBadRequest)
	testutil.Want(t, testutil.Do(t, alice, http.MethodPost, "/agent/approvals/"+uuid.NewString()+"/approve",
		map[string]any{"args_hash": "short"}), http.StatusUnprocessableEntity)
	testutil.Want(t, testutil.Do(t, alice, http.MethodGet, "/agent/approvals?status=weird", nil), http.StatusUnprocessableEntity)

	// Anonymous: 401 from the permission guard.
	anon := e.router(nil)
	for _, path := range []string{"/agent/conversations", "/agent/config", "/agent/memory", "/agent/approvals"} {
		testutil.Want(t, testutil.Do(t, anon, http.MethodGet, path, nil), http.StatusUnauthorized)
	}
	testutil.Want(t, testutil.Do(t, anon, http.MethodPost, "/agent/chat", map[string]any{"message": "hi"}), http.StatusUnauthorized)

	// Authenticated without agent:use: 403.
	noPerm := e.router(reqctx.NewPrincipal(uuid.New(), "x@example.com", "ai:use"))
	testutil.Want(t, testutil.Do(t, noPerm, http.MethodGet, "/agent/conversations", nil), http.StatusForbidden)
	testutil.Want(t, testutil.Do(t, noPerm, http.MethodPost, "/agent/chat/stream", map[string]any{"message": "hi"}), http.StatusForbidden)
}

func TestHandlerApprovalFlow(t *testing.T) {
	e := newEnv(t, envOpt{model: approvalModel()})
	alice := e.router(e.alice)
	rec := testutil.Do(t, alice, http.MethodPost, "/agent/chat", map[string]any{"message": "delete it", "mode": "direct"})
	testutil.Want(t, rec, http.StatusOK)
	resp := testutil.Decode[ChatResponse](t, rec)
	if resp.Execution.Status != StatusWaitingForApproval || len(resp.Approvals) != 1 {
		t.Fatalf("%+v", resp)
	}
	a := resp.Approvals[0]
	pending := testutil.Decode[pagination.Response[Approval]](t, testutil.Do(t, alice, http.MethodGet, "/agent/approvals", nil))
	if pending.Meta.Total != 1 {
		t.Fatalf("%+v", pending)
	}
	testutil.Want(t, testutil.Do(t, e.router(e.bob), http.MethodPost, "/agent/approvals/"+a.ID.String()+"/approve",
		map[string]any{"args_hash": a.ArgsHash}), http.StatusNotFound)
	rec = testutil.Do(t, alice, http.MethodPost, "/agent/approvals/"+a.ID.String()+"/approve",
		map[string]any{"args_hash": strings.Repeat("a", 64)})
	testutil.Want(t, rec, http.StatusConflict)
	testutil.Want(t, testutil.Do(t, alice, http.MethodPost, "/agent/approvals/"+a.ID.String()+"/approve",
		map[string]any{"args_hash": a.ArgsHash}), http.StatusOK)
	final := e.wait(e.alice, resp.Execution.ID)
	if final.Execution.Status != StatusCompleted {
		t.Fatalf("%+v", final.Execution)
	}
}

func TestHandlerMemoryAndConfig(t *testing.T) {
	e := newEnv(t, envOpt{})
	m, _, err := e.svc.mem.Save(bgCtx, e.alice, nil, "preference", "Любит краткие ответы", 0)
	if err != nil {
		t.Fatal(err)
	}
	alice := e.router(e.alice)
	list := testutil.Decode[pagination.Response[Memory]](t, testutil.Do(t, alice, http.MethodGet, "/agent/memory?q=краткие", nil))
	if list.Meta.Total != 1 {
		t.Fatalf("%+v", list)
	}
	testutil.Want(t, testutil.Do(t, e.router(e.bob), http.MethodDelete, "/agent/memory/"+m.ID.String(), nil), http.StatusNotFound)
	testutil.Want(t, testutil.Do(t, alice, http.MethodDelete, "/agent/memory/"+m.ID.String(), nil), http.StatusNoContent)

	cfg := testutil.Decode[ConfigView](t, testutil.Do(t, alice, http.MethodGet, "/agent/config", nil))
	if cfg.Name == "" || len(cfg.Tools) == 0 || cfg.Limits.MaxIterations == 0 {
		t.Fatalf("%+v", cfg)
	}
	rec := testutil.Do(t, alice, http.MethodPost, "/agent/conversations", map[string]any{"title": "План"})
	testutil.Want(t, rec, http.StatusCreated)
	if c := testutil.Decode[Conversation](t, rec); c.Title != "План" {
		t.Fatalf("%+v", c)
	}
}

func TestHandlerMemoryReview(t *testing.T) {
	e := newEnv(t, envOpt{})
	prop, _, err := e.svc.mem.Propose(bgCtx, e.alice, nil, "preference", "Любит краткие ответы", 0)
	if err != nil {
		t.Fatal(err)
	}
	if prop.Status != MemoryPending || prop.Origin != MemoryOriginAgent {
		t.Fatalf("%+v", prop)
	}
	alice := e.router(e.alice)

	// Anonymous: 401; authenticated without agent:use: 403.
	review := "/agent/memory/" + prop.ID.String() + "/approve"
	testutil.Want(t, testutil.Do(t, e.router(nil), http.MethodPost, review, nil), http.StatusUnauthorized)
	noPerm := e.router(reqctx.NewPrincipal(uuid.New(), "x@example.com", "ai:use"))
	testutil.Want(t, testutil.Do(t, noPerm, http.MethodPost, review, nil), http.StatusForbidden)

	testutil.Want(t, testutil.Do(t, alice, http.MethodPost, "/agent/memory/not-a-uuid/approve", nil), http.StatusBadRequest)
	// Foreign resources look like they do not exist.
	testutil.Want(t, testutil.Do(t, e.router(e.bob), http.MethodPost, review, nil), http.StatusNotFound)
	testutil.Want(t, testutil.Do(t, e.router(e.bob), http.MethodPost, "/agent/memory/"+prop.ID.String()+"/reject", nil), http.StatusNotFound)
	// The pending entry is visible to its owner but not searched until approved.
	list := testutil.Decode[pagination.Response[Memory]](t, testutil.Do(t, alice, http.MethodGet, "/agent/memory", nil))
	if list.Meta.Total != 1 || len(list.Items) != 1 || list.Items[0].Status != MemoryPending {
		t.Fatalf("%+v", list)
	}

	rec := testutil.Do(t, alice, http.MethodPost, review, nil)
	testutil.Want(t, rec, http.StatusOK)
	approved := testutil.Decode[Memory](t, rec)
	if approved.ID != prop.ID || approved.Status != MemoryActive || approved.Origin != MemoryOriginAgent || approved.ReviewedAt == nil {
		t.Fatalf("%+v", approved)
	}
	// Reviewing twice is a conflict, not a silent no-op.
	rec = testutil.Do(t, alice, http.MethodPost, review, nil)
	testutil.Want(t, rec, http.StatusConflict)
	if code := testutil.ErrorCode(t, rec); code != "agent_memory_not_pending" {
		t.Fatalf("%s", code)
	}
	testutil.Want(t, testutil.Do(t, alice, http.MethodPost, "/agent/memory/"+prop.ID.String()+"/reject", nil), http.StatusConflict)

	// Rejection keeps the entry for the audit trail and marks it rejected.
	rej, _, err := e.svc.mem.Propose(bgCtx, e.alice, nil, "fact", "Работает над шаблоном", 0)
	if err != nil {
		t.Fatal(err)
	}
	rec = testutil.Do(t, alice, http.MethodPost, "/agent/memory/"+rej.ID.String()+"/reject", nil)
	testutil.Want(t, rec, http.StatusOK)
	rejected := testutil.Decode[Memory](t, rec)
	if rejected.ID != rej.ID || rejected.Status != MemoryRejected || rejected.ReviewedAt == nil {
		t.Fatalf("%+v", rejected)
	}
	testutil.Want(t, testutil.Do(t, alice, http.MethodPost, "/agent/memory/"+rej.ID.String()+"/reject", nil), http.StatusConflict)
}

func TestHandlerStream(t *testing.T) {
	e := newEnv(t, envOpt{model: approvalModel()})
	srv := httptest.NewServer(e.router(e.alice))
	defer srv.Close()

	read := func(res *http.Response) []string {
		var names []string
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			if name, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
				names = append(names, name)
			}
		}
		return names
	}
	res, err := http.Post(srv.URL+"/agent/chat/stream", "application/json", strings.NewReader(`{"message":"delete it","mode":"direct"}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("status %d", res.StatusCode)
	}
	names := read(res)
	_ = res.Body.Close()
	// The stream ends when the execution parks for approval.
	want := []string{EventStatus, EventToolCall, EventApprovalRequired, EventPaused}
	for _, w := range want {
		if !strings.Contains(strings.Join(names, ","), w) {
			t.Fatalf("missing %s in %v", w, names)
		}
	}
	if names[len(names)-1] != EventPaused {
		t.Fatalf("stream must end with paused: %v", names)
	}

	// Approve, then reattach to the same execution and read to the end.
	approvals, _, _ := e.svc.ListApprovals(bgCtx, e.alice, ApprovalPending, pagination.Params{Page: 1, PerPage: 10})
	a := approvals[0]
	if _, err := e.svc.Decide(bgCtx, e.alice, a.ID, true, DecisionRequest{ArgsHash: a.ArgsHash}); err != nil {
		t.Fatal(err)
	}
	res, err = http.Get(srv.URL + "/agent/executions/" + a.ExecutionID.String() + "/events")
	if err != nil {
		t.Fatal(err)
	}
	names = read(res)
	_ = res.Body.Close()
	if names[len(names)-1] != EventDone || !strings.Contains(strings.Join(names, ","), EventToolResult) {
		t.Fatalf("reattached stream: %v", names)
	}
}

func TestResetOwnMemory(t *testing.T) {
	e := newEnv(t, envOpt{})
	for _, p := range []*reqctx.Principal{e.alice, e.bob} {
		if _, _, err := e.svc.mem.Save(bgCtx, p, nil, "fact", "Учит испанский язык", 0); err != nil {
			t.Fatal(err)
		}
		if _, _, err := e.svc.mem.Propose(bgCtx, p, nil, "fact", "Изучает французский язык", 0); err != nil {
			t.Fatal(err)
		}
	}
	path := "/agent/memory"
	testutil.Want(t, testutil.Do(t, e.router(nil), "DELETE", path, nil), 401)
	testutil.Want(t, testutil.Do(t, e.router(reqctx.NewPrincipal(uuid.New(), "user@test.com")), "DELETE", path, nil), 403)
	for range 2 {
		testutil.Want(t, testutil.Do(t, e.router(e.alice), "DELETE", path, nil), 204)
	}
	for p, want := range map[*reqctx.Principal]int{e.alice: 0, e.bob: 2} {
		page := testutil.Decode[pagination.Response[Memory]](t, testutil.Do(t, e.router(p), "GET", path, nil))
		if len(page.Items) != want {
			t.Fatalf("remaining entries: got %d, want %d", len(page.Items), want)
		}
	}
}
