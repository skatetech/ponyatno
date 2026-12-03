package assistant

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"boilerplate/internal/modules/agent"
	"boilerplate/internal/modules/audit"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
	"github.com/google/uuid"
)

type confirmationRepo struct {
	Repository
	link sqlcgen.TelegramLink
}

func (r *confirmationRepo) GetLink(context.Context, int64) (sqlcgen.TelegramLink, error) {
	return r.link, nil
}

type confirmationAgent struct {
	AgentRunner
	a         agent.Approval
	decisions int
}

func (a *confirmationAgent) RequestTool(context.Context, *reqctx.Principal, agent.ChatRequest, string, json.RawMessage) (agent.Execution, error) {
	panic("unexpected request")
}
func (a *confirmationAgent) Approval(_ context.Context, p *reqctx.Principal, _ uuid.UUID) (agent.Approval, error) {
	if a.a.UserID != p.UserID {
		return agent.Approval{}, apperr.NotFound("approval")
	}
	return a.a, nil
}
func (a *confirmationAgent) Decide(context.Context, *reqctx.Principal, uuid.UUID, bool, agent.DecisionRequest) (agent.Approval, error) {
	a.decisions++
	return a.a, nil
}

type confirmationPerms struct{ write bool }

func (p confirmationPerms) Effective(context.Context, uuid.UUID) (map[string]struct{}, error) {
	out := map[string]struct{}{agent.PermUse: {}}
	if p.write {
		out[PermWrite] = struct{}{}
	}
	return out, nil
}
func TestCalendarConfirmationRejectsExpiredAndRevokedPermissions(t *testing.T) {
	for _, expired := range []bool{false, true} {
		repo := &confirmationRepo{link: sqlcgen.TelegramLink{UserID: uuid.New(), TelegramUserID: 42}}
		runner := &confirmationAgent{a: agent.Approval{ID: uuid.New(), UserID: repo.link.UserID, ToolName: "calendar_cancel_event", ArgsHash: strings.Repeat("ab", 32), Status: agent.ApprovalPending, ExpiresAt: time.Now().Add(-time.Minute)}}
		svc := NewService(repo, audit.NewMemory())
		svc.SetAgent(runner, confirmationPerms{write: expired})
		hash, _ := hex.DecodeString(runner.a.ArgsHash)
		_, err := svc.DecideCalendar(context.Background(), 42, runner.a.ID, hash[:16], true)
		code := "forbidden"
		if expired {
			code = "agent_approval_expired"
		}
		if !apperr.Is(err, code) || runner.decisions != 0 {
			t.Fatalf("want %s without execution, got %v decisions=%d", code, err, runner.decisions)
		}
	}
}

func TestCalendarConfirmationDisplaysActualYakutskTime(t *testing.T) {
	svc := NewService(nil, audit.NewMemory())
	p := reqctx.NewPrincipal(uuid.New(), "", PermWrite)
	for _, test := range []struct{ end, want string }{
		{`"end":"2030-12-10T04:30:00+01:00",`, "Окончание: 10.12.2030 12:30 (Якутск)"},
		{"", "Окончание: 10.12.2030 12:00 (Якутск)"},
	} {
		a := agent.Approval{ToolName: "calendar_reschedule_event", Arguments: json.RawMessage(`{` + test.end + `"calendar":"work","event_id":"event","start":"2030-12-10T02:00:00Z"}`), ExpiresAt: time.Now().Add(time.Hour)}
		text := svc.calendarConfirmationText(context.Background(), p, a)
		if !strings.Contains(text, "Новое время: 10.12.2030 11:00 (Якутск)") || !strings.Contains(text, test.want) {
			t.Fatalf("misleading confirmation: %s", text)
		}
	}
}
