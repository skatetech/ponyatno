package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"
)

// Config is everything that adapts the agent to a business case. Changing
// it (agent.json, AGENT_CONFIG) never requires touching the runtime.
type Config struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	SystemPrompt string   `json:"system_prompt"`
	Instructions []string `json:"instructions"`
	// DefaultMode is used when a request does not set one: auto | direct | planning.
	DefaultMode string       `json:"default_mode"`
	Limits      Limits       `json:"limits"`
	RAG         RAGConfig    `json:"rag"`
	Memory      MemoryConfig `json:"memory"`
	Tools       ToolPolicy   `json:"tools"`
	// Comment is ignored; JSON has no comments.
	Comment string `json:"_comment,omitempty"`
}

type Limits struct {
	// MaxIterations bounds model calls per execution (the reasoning loop).
	MaxIterations int `json:"max_iterations"`
	// MaxToolCalls bounds tool executions per execution.
	MaxToolCalls int `json:"max_tool_calls"`
	// MaxIdenticalCalls: the same tool with the same arguments more often
	// than this is treated as a loop and not executed.
	MaxIdenticalCalls int `json:"max_identical_calls"`
	// MaxToolErrors: after this many failed tool calls the agent must answer.
	MaxToolErrors int `json:"max_tool_errors"`
	// ExecutionTimeoutSeconds is active time (waiting for approval excluded).
	ExecutionTimeoutSeconds int `json:"execution_timeout_seconds"`
	// MaxTokens is the output budget of one model call (0 = AI_MAX_TOKENS).
	MaxTokens int `json:"max_tokens"`
	// MaxTotalTokens bounds input+output tokens of one execution.
	MaxTotalTokens int64 `json:"max_total_tokens"`
	// MaxCostUSD bounds the cost of one execution (0 = no limit; needs AI_PRICE_*).
	MaxCostUSD float64 `json:"max_cost_usd"`
	// MaxContextTokens is the context window budget the context manager fills.
	MaxContextTokens int `json:"max_context_tokens"`
	// ToolResultMaxChars truncates tool output before it reaches the model.
	ToolResultMaxChars int `json:"tool_result_max_chars"`
	// MaxRecoveries: how many times an abandoned execution is resumed.
	MaxRecoveries int `json:"max_recoveries"`
	// ApprovalTTLSeconds: unanswered approvals expire (treated as rejected).
	ApprovalTTLSeconds int `json:"approval_ttl_seconds"`
	// MaxActivePerUser bounds concurrently running executions of one user.
	MaxActivePerUser int `json:"max_active_per_user"`
	// SummarizeHistory folds history that no longer fits into a summary.
	SummarizeHistory *bool `json:"summarize_history,omitempty"`
}

func (l Limits) ExecutionTimeout() time.Duration {
	return time.Duration(l.ExecutionTimeoutSeconds) * time.Second
}

func (l Limits) ApprovalTTL() time.Duration { return time.Duration(l.ApprovalTTLSeconds) * time.Second }

func (l Limits) Summarize() bool { return l.SummarizeHistory == nil || *l.SummarizeHistory }

type RAGConfig struct {
	// Default for requests that do not set use_rag.
	Default bool `json:"default"`
	TopK    int  `json:"top_k"`
}

type MemoryConfig struct {
	Enabled bool `json:"enabled"`
	// MaxItems per user; saving more asks the model to update or forget.
	MaxItems int `json:"max_items"`
	// InjectTopK relevant memories go into the context of every execution.
	InjectTopK int `json:"inject_top_k"`
	// DefaultTTLDays applies when the model gives none (0 = no expiry).
	DefaultTTLDays int `json:"default_ttl_days"`
}

// ToolPolicy decides which tools the agent sees and which need a human.
// Patterns are globs over tool names (`*`, `?`, `[...]`), e.g. "demo__*".
type ToolPolicy struct {
	Allow           []string `json:"allow"`
	Deny            []string `json:"deny"`
	RequireApproval []string `json:"require_approval"`
}

const defaultSystemPrompt = "You are a capable assistant embedded in a web application. " +
	"Solve the user's task step by step, using the available tools when they help. " +
	"Never invent tool results, documents or facts about the user. " +
	"If a tool fails, decide whether another approach can work; do not repeat the same failing call. " +
	"Answer in the language of the user's message, concisely."

// DefaultConfig is used when AGENT_CONFIG is not set.
func DefaultConfig() Config {
	return Config{
		Name:         "Ассистент",
		Description:  "Универсальный агент: отвечает, планирует, вызывает инструменты, ищет в документах и помнит важное.",
		SystemPrompt: defaultSystemPrompt,
		DefaultMode:  ModeAuto,
		Limits: Limits{
			MaxIterations: 8, MaxToolCalls: 16, MaxIdenticalCalls: 2, MaxToolErrors: 4,
			ExecutionTimeoutSeconds: 300, MaxTotalTokens: 120000, MaxContextTokens: 16000,
			ToolResultMaxChars: 8000, MaxRecoveries: 2, ApprovalTTLSeconds: 3600, MaxActivePerUser: 2,
		},
		RAG:    RAGConfig{Default: false, TopK: 4},
		Memory: MemoryConfig{Enabled: true, MaxItems: 200, InjectTopK: 6},
		Tools: ToolPolicy{
			Allow:           []string{"*"},
			RequireApproval: []string{"memory_forget", "*delete*", "*remove*", "*write*", "*send*", "calendar_reschedule_event", "calendar_cancel_event"},
		},
	}
}

// LoadConfig reads agent.json over the defaults: fields absent from the file
// keep their default. An empty path means defaults only.
func LoadConfig(p string) (Config, error) {
	cfg := DefaultConfig()
	if p == "" {
		return cfg, cfg.validate()
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, fmt.Errorf("file %s does not exist", p)
		}
		return cfg, err
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("parse %s: %w", p, err)
	}
	return cfg, cfg.validate()
}

func (c *Config) validate() error {
	var errs []string
	fail := func(format string, a ...any) { errs = append(errs, fmt.Sprintf(format, a...)) }
	if strings.TrimSpace(c.SystemPrompt) == "" {
		fail("system_prompt must not be empty")
	}
	switch c.DefaultMode {
	case ModeAuto, ModeDirect, ModePlanning:
	default:
		fail("default_mode must be auto, direct or planning")
	}
	l := &c.Limits
	positive := map[string]int{
		"max_iterations": l.MaxIterations, "max_tool_calls": l.MaxToolCalls, "max_identical_calls": l.MaxIdenticalCalls,
		"max_tool_errors": l.MaxToolErrors, "execution_timeout_seconds": l.ExecutionTimeoutSeconds,
		"max_context_tokens": l.MaxContextTokens, "tool_result_max_chars": l.ToolResultMaxChars,
		"approval_ttl_seconds": l.ApprovalTTLSeconds, "max_active_per_user": l.MaxActivePerUser,
	}
	for k, v := range positive {
		if v <= 0 {
			fail("limits.%s must be positive", k)
		}
	}
	if l.MaxIterations > 50 {
		fail("limits.max_iterations must be at most 50")
	}
	if l.MaxRecoveries < 0 || l.MaxTokens < 0 || l.MaxTotalTokens < 0 || l.MaxCostUSD < 0 {
		fail("limits must not be negative")
	}
	if l.MaxContextTokens < 2000 {
		fail("limits.max_context_tokens must be at least 2000")
	}
	if c.RAG.TopK <= 0 || c.RAG.TopK > 20 {
		fail("rag.top_k must be 1-20")
	}
	if c.Memory.Enabled && (c.Memory.MaxItems <= 0 || c.Memory.InjectTopK < 0) {
		fail("memory.max_items must be positive and memory.inject_top_k non-negative")
	}
	for _, group := range [][]string{c.Tools.Allow, c.Tools.Deny, c.Tools.RequireApproval} {
		for _, pat := range group {
			if _, err := path.Match(pat, "x"); err != nil {
				fail("invalid tool pattern %q", pat)
			}
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}
