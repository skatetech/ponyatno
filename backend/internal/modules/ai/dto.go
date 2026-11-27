package ai

import (
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"github.com/google/uuid"

	"boilerplate/internal/shared/perm"
)

const (
	PermUse = "ai:use"
	// PermRAGRead is owned by the rag module; chat checks it for use_rag.
	PermRAGRead = "rag:read"

	TaskBatch = "ai.batch"

	maxMessages     = 100
	maxMessageChars = 32000
	maxBatchPrompts = 20
)

var Permissions = []perm.Def{
	{Name: PermUse, Description: "Use the AI chat and generation", DefaultRoles: perm.ForUser},
}

type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ChatRequest struct {
	Messages       []ChatMessage   `json:"messages"`
	UseRAG         bool            `json:"use_rag"`
	Collection     string          `json:"collection"`
	UseTools       *bool           `json:"use_tools"` // default true
	Temperature    *float64        `json:"temperature"`
	ResponseSchema json.RawMessage `json:"response_schema"`
}

func (r *ChatRequest) Validate() map[string]string {
	errs := map[string]string{}
	if len(r.Messages) == 0 {
		errs["messages"] = "at least one message is required"
	} else if len(r.Messages) > maxMessages {
		errs["messages"] = fmt.Sprintf("at most %d messages", maxMessages)
	}
	for i, m := range r.Messages {
		switch m.Role {
		case RoleUser, RoleAssistant, RoleSystem:
		default:
			errs["messages"] = fmt.Sprintf("message %d: role must be user, assistant or system", i)
		}
		if utf8.RuneCountInString(m.Content) > maxMessageChars {
			errs["messages"] = fmt.Sprintf("message %d is longer than %d characters", i, maxMessageChars)
		}
	}
	if n := len(r.Messages); n > 0 && len(errs) == 0 {
		if last := r.Messages[n-1]; last.Role != RoleUser || last.Content == "" {
			errs["messages"] = "the last message must be a non-empty user message"
		}
	}
	if r.Temperature != nil && (*r.Temperature < 0 || *r.Temperature > 2) {
		errs["temperature"] = "must be between 0 and 2"
	}
	if len(r.ResponseSchema) > 0 {
		var obj map[string]any
		if json.Unmarshal(r.ResponseSchema, &obj) != nil {
			errs["response_schema"] = "must be a JSON Schema object"
		}
	}
	return errs
}

func (r *ChatRequest) toolsEnabled() bool { return r.UseTools == nil || *r.UseTools }

// Citation points at a document fragment used as context.
type Citation struct {
	DocumentID   uuid.UUID `json:"document_id"`
	DocumentName string    `json:"document_name"`
	ChunkID      uuid.UUID `json:"chunk_id"`
	ChunkIndex   int       `json:"chunk_index"`
	Snippet      string    `json:"snippet"`
	Score        float64   `json:"score"`
	// Content is the full fragment for the prompt; not exposed to clients.
	Content string `json:"-"`
}

type UsageInfo struct {
	Model        string  `json:"model"`
	InputTokens  int     `json:"input_tokens"`
	OutputTokens int     `json:"output_tokens"`
	CostUSD      float64 `json:"cost_usd"`
}

// ToolTrace is one executed tool call.
type ToolTrace struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Arguments  json.RawMessage `json:"arguments"`
	Content    string          `json:"content"`
	IsError    bool            `json:"is_error"`
	DurationMS int64           `json:"duration_ms"`
}

type ChatResponse struct {
	Message      ChatMessage `json:"message"`
	ToolCalls    []ToolTrace `json:"tool_calls"`
	Citations    []Citation  `json:"citations"`
	Usage        UsageInfo   `json:"usage"`
	FinishReason string      `json:"finish_reason"`
}

// SSE event names of POST /ai/chat/stream (see ADR 0009).
const (
	EventDelta      = "delta"
	EventToolCall   = "tool_call"
	EventToolResult = "tool_result"
	EventCitations  = "citations"
	EventUsage      = "usage"
	EventError      = "error"
	EventDone       = "done"
)

type Event struct {
	Type string
	Data any
}

type BatchRequest struct {
	Prompts []string `json:"prompts"`
	System  string   `json:"system"`
}

func (r *BatchRequest) Validate() map[string]string {
	if len(r.Prompts) == 0 || len(r.Prompts) > maxBatchPrompts {
		return map[string]string{"prompts": fmt.Sprintf("provide 1-%d prompts", maxBatchPrompts)}
	}
	for i, p := range r.Prompts {
		if p == "" || utf8.RuneCountInString(p) > maxMessageChars {
			return map[string]string{"prompts": fmt.Sprintf("prompt %d is empty or too long", i)}
		}
	}
	return nil
}

type UsageSummary struct {
	Provider          string  `json:"provider"`
	Model             string  `json:"model"`
	EmbedProvider     string  `json:"embed_provider"`
	RAGEnabled        bool    `json:"rag_enabled"`
	RequestsToday     int64   `json:"requests_today"`
	InputTokensToday  int64   `json:"input_tokens_today"`
	OutputTokensToday int64   `json:"output_tokens_today"`
	CostUSDToday      float64 `json:"cost_usd_today"`
	DailyTokenLimit   int64   `json:"daily_token_limit"`
	TokensRemaining   int64   `json:"tokens_remaining"`
}
