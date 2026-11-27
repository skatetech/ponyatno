package ai

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// Anthropic is the native adapter on the official Go SDK (Messages API).
// Notes on the current API that shape this code:
//   - thinking is adaptive and on by default on current models, so we leave
//     `thinking` unset and never send temperature (rejected by current models);
//   - thinking blocks must be replayed unchanged inside a tool loop, so the
//     full assistant turn is kept in Message.ProviderData;
//   - structured output goes through output_config.format;
//   - there is no embeddings endpoint: use AI_EMBED_PROVIDER for embeddings.
type Anthropic struct {
	client anthropic.Client
	apiKey string
	model  string
}

type AnthropicOptions struct {
	APIKey  string
	Model   string
	BaseURL string
}

func NewAnthropic(o AnthropicOptions) *Anthropic {
	opts := []option.RequestOption{
		option.WithAPIKey(o.APIKey),
		option.WithMaxRetries(0), // ai.Service owns retries, backoff and the circuit breaker
	}
	if o.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(o.BaseURL))
	}
	return &Anthropic{client: anthropic.NewClient(opts...), apiKey: o.APIKey, model: o.Model}
}

func (p *Anthropic) Name() string  { return "anthropic" }
func (p *Anthropic) Model() string { return p.model }

func (p *Anthropic) Ready() error {
	if p.apiKey == "" {
		return NotConfigured(p.Name(), "set ANTHROPIC_API_KEY")
	}
	if p.model == "" {
		return NotConfigured(p.Name(), "set ANTHROPIC_MODEL")
	}
	return nil
}

func (p *Anthropic) params(req Request) (anthropic.MessageNewParams, error) {
	maxTokens := int64(req.MaxTokens)
	if maxTokens <= 0 {
		maxTokens = 16000
	}
	params := anthropic.MessageNewParams{Model: p.model, MaxTokens: maxTokens}
	if req.System != "" {
		params.System = []anthropic.TextBlockParam{{Text: req.System}}
	}
	for _, t := range req.Tools {
		var schema struct {
			Properties any      `json:"properties"`
			Required   []string `json:"required"`
		}
		if len(t.Schema) > 0 {
			if err := json.Unmarshal(t.Schema, &schema); err != nil {
				return params, err
			}
		}
		if schema.Properties == nil {
			schema.Properties = map[string]any{}
		}
		tool := anthropic.ToolParam{
			Name:        t.Name,
			Description: anthropic.String(t.Description),
			InputSchema: anthropic.ToolInputSchemaParam{Properties: schema.Properties, Required: schema.Required},
		}
		params.Tools = append(params.Tools, anthropic.ToolUnionParam{OfTool: &tool})
	}
	if len(req.JSONSchema) > 0 {
		var schema map[string]any
		if err := json.Unmarshal(req.JSONSchema, &schema); err != nil {
			return params, err
		}
		params.OutputConfig = anthropic.OutputConfigParam{Format: anthropic.JSONOutputFormatParam{Schema: schema}}
	}

	// Consecutive tool results belong to a single user message.
	var pendingResults []anthropic.ContentBlockParamUnion
	flush := func() {
		if len(pendingResults) > 0 {
			params.Messages = append(params.Messages, anthropic.NewUserMessage(pendingResults...))
			pendingResults = nil
		}
	}
	for _, m := range req.Messages {
		switch m.Role {
		case RoleTool:
			pendingResults = append(pendingResults, anthropic.NewToolResultBlock(m.ToolCallID, m.Content, m.ToolError))
		case RoleAssistant:
			flush()
			if raw, ok := m.ProviderData.(anthropic.MessageParam); ok {
				params.Messages = append(params.Messages, raw) // includes thinking blocks, unchanged
				continue
			}
			// A turn restored from storage (agent checkpoints) arrives as JSON.
			if b, ok := m.ProviderData.(json.RawMessage); ok && len(b) > 0 {
				if raw, ok := restoreAssistantTurn(b); ok {
					params.Messages = append(params.Messages, raw)
					continue
				}
			}
			var blocks []anthropic.ContentBlockParamUnion
			if m.Content != "" {
				blocks = append(blocks, anthropic.NewTextBlock(m.Content))
			}
			for _, tc := range m.ToolCalls {
				var input any = map[string]any{}
				if len(tc.Arguments) > 0 {
					_ = json.Unmarshal(tc.Arguments, &input)
				}
				blocks = append(blocks, anthropic.NewToolUseBlock(tc.ID, input, tc.Name))
			}
			if len(blocks) > 0 {
				params.Messages = append(params.Messages, anthropic.NewAssistantMessage(blocks...))
			}
		case RoleSystem:
			// Chat-level system messages are folded into the top-level system prompt.
			params.System = append(params.System, anthropic.TextBlockParam{Text: m.Content})
		default:
			flush()
			if m.Content != "" {
				params.Messages = append(params.Messages, anthropic.NewUserMessage(anthropic.NewTextBlock(m.Content)))
			}
		}
	}
	flush()
	return params, nil
}

func (p *Anthropic) wrap(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var apierr *anthropic.Error
	if errors.As(err, &apierr) {
		return &ProviderError{Provider: p.Name(), Status: apierr.StatusCode, Message: apierr.Error()}
	}
	return &ProviderError{Provider: p.Name(), Message: err.Error()}
}

func (p *Anthropic) convert(msg *anthropic.Message) *Response {
	out := &Response{
		Model:        msg.Model,
		Usage:        Usage{InputTokens: int(msg.Usage.InputTokens + msg.Usage.CacheReadInputTokens + msg.Usage.CacheCreationInputTokens), OutputTokens: int(msg.Usage.OutputTokens)},
		ProviderData: msg.ToParam(),
	}
	var text strings.Builder
	for _, block := range msg.Content {
		switch b := block.AsAny().(type) {
		case anthropic.TextBlock:
			text.WriteString(b.Text)
		case anthropic.ToolUseBlock:
			args := json.RawMessage(b.JSON.Input.Raw())
			if !json.Valid(args) {
				args = json.RawMessage(`{}`)
			}
			out.ToolCalls = append(out.ToolCalls, ToolCall{ID: b.ID, Name: b.Name, Arguments: args})
		}
	}
	out.Content = text.String()
	switch msg.StopReason {
	case anthropic.StopReasonToolUse:
		out.FinishReason = "tool_calls"
	case anthropic.StopReasonMaxTokens:
		out.FinishReason = "length"
	case anthropic.StopReasonRefusal:
		out.FinishReason = "refusal"
		if out.Content == "" {
			out.Content = "The model declined to answer this request."
		}
	default:
		out.FinishReason = "stop"
	}
	if out.Model == "" {
		out.Model = p.model
	}
	return out
}

func (p *Anthropic) Generate(ctx context.Context, req Request) (*Response, error) {
	if err := p.Ready(); err != nil {
		return nil, err
	}
	params, err := p.params(req)
	if err != nil {
		return nil, err
	}
	msg, err := p.client.Messages.New(ctx, params)
	if err != nil {
		return nil, p.wrap(ctx, err)
	}
	return p.convert(msg), nil
}

func (p *Anthropic) Stream(ctx context.Context, req Request, onDelta func(string)) (*Response, error) {
	if err := p.Ready(); err != nil {
		return nil, err
	}
	params, err := p.params(req)
	if err != nil {
		return nil, err
	}
	stream := p.client.Messages.NewStreaming(ctx, params)
	defer func() { _ = stream.Close() }()
	msg := anthropic.Message{}
	for stream.Next() {
		event := stream.Current()
		if err := msg.Accumulate(event); err != nil {
			return nil, &ProviderError{Provider: p.Name(), Message: err.Error()}
		}
		if ev, ok := event.AsAny().(anthropic.ContentBlockDeltaEvent); ok {
			if delta, ok := ev.Delta.AsAny().(anthropic.TextDelta); ok && delta.Text != "" {
				onDelta(delta.Text)
			}
		}
	}
	if err := stream.Err(); err != nil {
		return nil, p.wrap(ctx, err)
	}
	return p.convert(&msg), nil
}

func (p *Anthropic) Embed(context.Context, []string) ([][]float32, Usage, error) {
	return nil, Usage{}, NotConfigured(p.Name(),
		"Anthropic has no embeddings API; set AI_EMBED_PROVIDER=openai_compat (with AI_API_KEY / AI_EMBED_MODEL) or AI_EMBED_PROVIDER=mock")
}

// restoreAssistantTurn decodes an assistant turn persisted as JSON. Thinking
// blocks must reach the API byte-for-byte, so anything that does not decode
// cleanly falls back to rebuilding the turn from text and tool calls.
func restoreAssistantTurn(b json.RawMessage) (anthropic.MessageParam, bool) {
	var a anthropic.AssistantMessageParam
	if err := json.Unmarshal(b, &a); err != nil || len(a.Content) == 0 {
		return anthropic.MessageParam{}, false
	}
	return anthropic.MessageParam{OfAssistant: &a}, true
}
