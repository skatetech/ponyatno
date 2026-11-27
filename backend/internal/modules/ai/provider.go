// Package ai is the provider-neutral AI layer: one Service on top of the
// Provider interface, with tool-calling orchestration, usage accounting and
// load protection.
package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"boilerplate/internal/shared/apperr"
)

const (
	RoleSystem    = "system"
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
)

// Message is one turn. Tool calling is part of the conversation: an assistant
// message may carry ToolCalls, and a `tool` message answers one of them.
type Message struct {
	Role       string
	Content    string
	ToolCalls  []ToolCall
	ToolCallID string // for Role == tool
	ToolError  bool   // for Role == tool
	// ProviderData is an opaque copy of the provider's own representation of an
	// assistant turn (e.g. thinking blocks). Adapters replay it unchanged.
	ProviderData any
}

type ToolCall struct {
	ID        string
	Name      string
	Arguments json.RawMessage
}

type ToolDef struct {
	Name        string
	Description string
	Schema      json.RawMessage
}

type Request struct {
	System      string
	Messages    []Message
	Tools       []ToolDef
	MaxTokens   int
	Temperature *float64
	// JSONSchema requests structured output that validates against the schema.
	JSONSchema json.RawMessage
}

type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

func (u Usage) Add(o Usage) Usage {
	return Usage{InputTokens: u.InputTokens + o.InputTokens, OutputTokens: u.OutputTokens + o.OutputTokens}
}

type Response struct {
	Content      string
	ToolCalls    []ToolCall
	Usage        Usage
	Model        string
	FinishReason string // stop | tool_calls | length | refusal
	ProviderData any
}

// Provider is the boundary to an AI vendor. Adding a vendor = implementing
// these methods and adding a case to NewProvider.
type Provider interface {
	Name() string
	Model() string
	// Ready returns nil when the provider can be called, or an explanation of
	// what configuration is missing.
	Ready() error
	Generate(ctx context.Context, req Request) (*Response, error)
	// Stream calls onDelta for every text fragment and returns the complete response.
	Stream(ctx context.Context, req Request, onDelta func(text string)) (*Response, error)
	Embed(ctx context.Context, texts []string) ([][]float32, Usage, error)
}

// ProviderError is a failed call to the vendor API.
type ProviderError struct {
	Provider string
	Status   int // HTTP status, 0 for transport errors
	Message  string
}

func (e *ProviderError) Error() string {
	return fmt.Sprintf("%s: HTTP %d: %s", e.Provider, e.Status, e.Message)
}

// Retryable reports whether the request may succeed if repeated.
func (e *ProviderError) Retryable() bool {
	return e.Status == 0 || e.Status == http.StatusRequestTimeout || e.Status == http.StatusConflict ||
		e.Status == http.StatusTooManyRequests || e.Status >= 500
}

// retryable classifies any error from a provider call.
func retryable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var pe *ProviderError
	if errors.As(err, &pe) {
		return pe.Retryable()
	}
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return false // configuration or validation problem
	}
	return true // transport error
}

// NotConfigured builds the 503 returned when a provider lacks credentials.
func NotConfigured(provider, hint string) *apperr.Error {
	return apperr.Unavailable("ai_not_configured",
		fmt.Sprintf("AI provider %q is not configured: %s", provider, hint))
}

// toAppError converts provider failures into API errors with safe messages.
func toAppError(err error) error {
	if err == nil {
		return nil
	}
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return apperr.New(http.StatusGatewayTimeout, "ai_timeout", "the AI provider did not answer in time").WithCause(err)
	}
	var pe *ProviderError
	if errors.As(err, &pe) {
		switch {
		case pe.Status == http.StatusUnauthorized || pe.Status == http.StatusForbidden:
			return apperr.Unavailable("ai_auth_failed", "the AI provider rejected the credentials; check the API key").WithCause(err)
		case pe.Status == http.StatusTooManyRequests:
			return apperr.Unavailable("ai_rate_limited", "the AI provider is rate limiting us, retry shortly").WithRetryAfter(10).WithCause(err)
		case pe.Status >= 400 && pe.Status < 500:
			return apperr.New(http.StatusBadGateway, "ai_bad_request", "the AI provider rejected the request: "+truncate(pe.Message, 300)).WithCause(err)
		}
	}
	return apperr.New(http.StatusBadGateway, "ai_provider_error", "the AI provider failed, retry shortly").WithCause(err)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
