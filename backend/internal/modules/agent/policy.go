package agent

import (
	"fmt"
	"path"
)

// Decision of the policy engine for one tool call.
const (
	ActionAllow   = "allow"
	ActionApprove = "approve"
	ActionDeny    = "deny"
)

type Decision struct {
	Action string
	Reason string
}

// Policy is the policy engine: which tools the agent may see, which calls
// need a human, and the loop/limit guards that keep the loop finite. It is
// pure (no I/O) so every rule is unit-testable.
type Policy struct {
	tools  ToolPolicy
	limits Limits
}

func NewPolicy(cfg Config) *Policy { return &Policy{tools: cfg.Tools, limits: cfg.Limits} }

func matchAny(patterns []string, name string) (string, bool) {
	for _, p := range patterns {
		if ok, _ := path.Match(p, name); ok {
			return p, true
		}
	}
	return "", false
}

// Visible reports whether a tool is offered to the model at all. Hidden
// tools are also refused if the model names them anyway.
func (p *Policy) Visible(name string) bool {
	if _, denied := matchAny(p.tools.Deny, name); denied {
		return false
	}
	_, allowed := matchAny(p.tools.Allow, name)
	return allowed
}

// Visible filters a tool list.
func (p *Policy) Filter(list []Tool) []Tool {
	out := make([]Tool, 0, len(list))
	for _, t := range list {
		if p.Visible(t.Name) {
			out = append(out, t)
		}
	}
	return out
}

// Decide classifies one call.
func (p *Policy) Decide(name string) Decision {
	if pat, denied := matchAny(p.tools.Deny, name); denied {
		return Decision{Action: ActionDeny, Reason: fmt.Sprintf("tool %q is blocked by policy (%s)", name, pat)}
	}
	if _, allowed := matchAny(p.tools.Allow, name); !allowed {
		return Decision{Action: ActionDeny, Reason: fmt.Sprintf("tool %q is not allowed for the agent", name)}
	}
	if pat, ok := matchAny(p.tools.RequireApproval, name); ok {
		return Decision{Action: ActionApprove, Reason: fmt.Sprintf("tool matches %q and needs the user's confirmation", pat)}
	}
	return Decision{Action: ActionAllow}
}

// Stop reasons that end the loop with a forced final answer.
const (
	stopIterations = "max_iterations"
	stopToolCalls  = "max_tool_calls"
	stopToolErrors = "max_tool_errors"
	stopLoop       = "loop_detected"
)

// GuardCall applies the loop and tool-count guards before a call runs and
// updates the counters in the checkpoint. A non-empty code means "do not run".
func (p *Policy) GuardCall(cp *Checkpoint, name string, args []byte) (code, msg string) {
	if cp.CallCounts == nil {
		cp.CallCounts = map[string]int{}
	}
	key := argsHash(name, args)[:16]
	cp.CallCounts[key]++
	if cp.CallCounts[key] > p.limits.MaxIdenticalCalls {
		cp.StopReason = stopLoop
		return codeLoop, fmt.Sprintf("%s was already called %d times with the same arguments; not repeated. "+
			"Use the results you have or change the approach.", name, p.limits.MaxIdenticalCalls)
	}
	if cp.ToolCalls >= p.limits.MaxToolCalls {
		cp.StopReason = stopToolCalls
		return codeLimit, fmt.Sprintf("the limit of %d tool calls per task is reached", p.limits.MaxToolCalls)
	}
	cp.ToolCalls++
	return "", ""
}

// AfterResult counts failures and stops the loop when there are too many.
func (p *Policy) AfterResult(cp *Checkpoint, res ToolResult) {
	if res.IsError && res.Code != codeRejected {
		cp.ToolErrors++
		if cp.ToolErrors >= p.limits.MaxToolErrors && cp.StopReason == "" {
			cp.StopReason = stopToolErrors
		}
	}
}

// BeforeModelCall returns the stop reason when the next model call must be
// the final one.
func (p *Policy) BeforeModelCall(cp *Checkpoint) string {
	if cp.StopReason == "" && cp.Iteration >= p.limits.MaxIterations-1 {
		cp.StopReason = stopIterations
	}
	return cp.StopReason
}

// BudgetExceeded checks the per-execution token and cost budgets.
func (p *Policy) BudgetExceeded(e *Execution) (string, bool) {
	if p.limits.MaxTotalTokens > 0 && e.TotalTokens() >= p.limits.MaxTotalTokens {
		return fmt.Sprintf("token budget of %d per task is exhausted", p.limits.MaxTotalTokens), true
	}
	if p.limits.MaxCostUSD > 0 && e.CostUSD >= p.limits.MaxCostUSD {
		return fmt.Sprintf("cost budget of $%.4f per task is exhausted", p.limits.MaxCostUSD), true
	}
	return "", false
}
