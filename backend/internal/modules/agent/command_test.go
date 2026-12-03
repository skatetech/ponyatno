package agent

import (
	"context"
	"encoding/json"
	"testing"

	"boilerplate/internal/modules/ai"
	"boilerplate/internal/shared/apperr"
)

func TestRequestToolWaitsForApprovalWithoutModelChoosingAction(t *testing.T) {
	model := &scripted{reply: func(context.Context, int, ai.Request) (*ai.Response, error) { return answer("готово"), nil }}
	e := newEnv(t, envOpt{model: model})
	ex, err := e.svc.RequestTool(bgCtx, e.alice, ChatRequest{Message: "/delete item"}, "delete_item", json.RawMessage(`{"id":"42"}`))
	if err != nil {
		t.Fatal(err)
	}
	parked := e.wait(e.alice, ex.ID)
	if parked.Execution.Status != StatusWaitingForApproval || len(parked.Approvals) != 1 || e.calledTimes("delete_item") != 0 || len(model.requests()) != 0 {
		t.Fatalf("action/model ran before confirmation: %+v", parked)
	}
	a := parked.Approvals[0]
	if _, err := e.svc.Approval(bgCtx, e.bob, a.ID); !apperr.Is(err, "not_found") {
		t.Fatalf("foreign approval visible: %v", err)
	}
	if _, err := e.svc.Decide(bgCtx, e.alice, a.ID, true, DecisionRequest{ArgsHash: a.ArgsHash}); err != nil {
		t.Fatal(err)
	}
	result := e.wait(e.alice, ex.ID)
	if result.Execution.Status != StatusCompleted || e.calledTimes("delete_item") != 1 {
		t.Fatalf("action not completed exactly once: %+v", result)
	}
}

func TestRequestToolRejectsUnprotectedAndForbiddenTools(t *testing.T) {
	e := newEnv(t, envOpt{})
	if _, err := e.svc.RequestTool(bgCtx, e.alice, ChatRequest{Message: "echo"}, "echo", json.RawMessage(`{"text":"x"}`)); !apperr.Is(err, "bad_request") {
		t.Fatalf("non-approval tool: %v", err)
	}
	if _, err := e.svc.RequestTool(bgCtx, e.alice, ChatRequest{Message: "secret"}, "admin_only", json.RawMessage(`{}`)); !apperr.Is(err, "forbidden") {
		t.Fatalf("forbidden tool: %v", err)
	}
}
