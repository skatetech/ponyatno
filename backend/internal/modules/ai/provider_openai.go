package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// OpenAICompat talks to any endpoint that implements the OpenAI Chat
// Completions and Embeddings APIs: OpenAI, OpenRouter, Ollama, vLLM, the
// OpenAI-compatible endpoints of Gemini and others. Only AI_BASE_URL,
// AI_API_KEY, AI_MODEL and AI_EMBED_MODEL differ between them.
type OpenAICompat struct {
	baseURL    string
	apiKey     string
	model      string
	embedModel string
	http       *http.Client
	// keyOptional is true for endpoints that need no key (local Ollama etc.).
	keyOptional bool
	routing     *Routing
}

type OpenAIOptions struct {
	BaseURL    string
	APIKey     string
	Model      string
	EmbedModel string
	Timeout    time.Duration
	// Routing is sent as the top-level "provider" object (RouterAI, OpenRouter):
	// it pins the upstream vendor, which is the main lever on price.
	Routing *Routing
}

// Routing mirrors the "provider" request object. Nil means the aggregator's
// default routing.
type Routing struct {
	Order          []string `json:"order,omitempty"`
	AllowFallbacks *bool    `json:"allow_fallbacks,omitempty"`
}

const openAIDefaultBase = "https://api.openai.com/v1"

func NewOpenAICompat(o OpenAIOptions) *OpenAICompat {
	base := strings.TrimRight(o.BaseURL, "/")
	if base == "" {
		base = openAIDefaultBase
	}
	return &OpenAICompat{
		baseURL: base, apiKey: o.APIKey, model: o.Model, embedModel: o.EmbedModel,
		// No client timeout: streams are bounded by the request context instead.
		http:        &http.Client{Transport: http.DefaultTransport},
		keyOptional: base != openAIDefaultBase,
		routing:     o.Routing,
	}
}

func (p *OpenAICompat) Name() string  { return "openai_compat" }
func (p *OpenAICompat) Model() string { return p.model }

func (p *OpenAICompat) Ready() error {
	if p.apiKey == "" && !p.keyOptional {
		return NotConfigured(p.Name(), "set AI_API_KEY (or point AI_BASE_URL at a keyless endpoint such as Ollama)")
	}
	if p.model == "" {
		return NotConfigured(p.Name(), "set AI_MODEL")
	}
	return nil
}

// ---- wire types ----

type oaToolCall struct {
	Index    *int   `json:"index,omitempty"`
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type oaMessage struct {
	Role       string       `json:"role"`
	Content    *string      `json:"content"`
	ToolCalls  []oaToolCall `json:"tool_calls,omitempty"`
	ToolCallID string       `json:"tool_call_id,omitempty"`
}

type oaTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

type oaRequest struct {
	Model               string          `json:"model"`
	Messages            []oaMessage     `json:"messages"`
	Tools               []oaTool        `json:"tools,omitempty"`
	MaxTokens           int             `json:"max_tokens,omitempty"`
	MaxCompletionTokens int             `json:"max_completion_tokens,omitempty"`
	Temperature         *float64        `json:"temperature,omitempty"`
	Stream              bool            `json:"stream,omitempty"`
	StreamOptions       map[string]bool `json:"stream_options,omitempty"`
	ResponseFormat      any             `json:"response_format,omitempty"`
	Provider            *Routing        `json:"provider,omitempty"`
}

type oaUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

type oaResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message      oaMessage `json:"message"`
		Delta        oaMessage `json:"delta"`
		FinishReason string    `json:"finish_reason"`
	} `json:"choices"`
	Usage *oaUsage `json:"usage"`
}

func strPtr(s string) *string { return &s }

func (p *OpenAICompat) build(req Request, stream bool) oaRequest {
	out := oaRequest{Model: p.model, Temperature: req.Temperature, Stream: stream, Provider: p.routing}
	// OpenAI's newer models only accept max_completion_tokens; most compatible
	// servers only know max_tokens.
	if p.baseURL == openAIDefaultBase {
		out.MaxCompletionTokens = req.MaxTokens
	} else {
		out.MaxTokens = req.MaxTokens
	}
	if stream {
		out.StreamOptions = map[string]bool{"include_usage": true}
	}
	if req.System != "" {
		out.Messages = append(out.Messages, oaMessage{Role: RoleSystem, Content: strPtr(req.System)})
	}
	for _, m := range req.Messages {
		om := oaMessage{Role: m.Role, Content: strPtr(m.Content), ToolCallID: m.ToolCallID}
		for _, tc := range m.ToolCalls {
			c := oaToolCall{ID: tc.ID, Type: "function"}
			c.Function.Name = tc.Name
			c.Function.Arguments = string(tc.Arguments)
			if c.Function.Arguments == "" {
				c.Function.Arguments = "{}"
			}
			om.ToolCalls = append(om.ToolCalls, c)
		}
		if len(om.ToolCalls) > 0 && m.Content == "" {
			om.Content = nil
		}
		out.Messages = append(out.Messages, om)
	}
	for _, t := range req.Tools {
		ot := oaTool{Type: "function"}
		ot.Function.Name, ot.Function.Description, ot.Function.Parameters = t.Name, t.Description, t.Schema
		out.Tools = append(out.Tools, ot)
	}
	if len(req.JSONSchema) > 0 {
		out.ResponseFormat = map[string]any{"type": "json_schema",
			"json_schema": map[string]any{"name": "response", "schema": req.JSONSchema}}
	}
	return out
}

func (p *OpenAICompat) post(ctx context.Context, path string, body any) (*http.Response, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	u, err := url.JoinPath(p.baseURL, path)
	if err != nil {
		return nil, err
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	if p.apiKey != "" {
		hreq.Header.Set("Authorization", "Bearer "+p.apiKey)
	}
	res, err := p.http.Do(hreq)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &ProviderError{Provider: p.Name(), Message: err.Error()}
	}
	if res.StatusCode >= 300 {
		defer func() { _ = res.Body.Close() }()
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		msg := strings.TrimSpace(string(raw))
		if json.Unmarshal(raw, &e) == nil && e.Error.Message != "" {
			msg = e.Error.Message
		}
		return nil, &ProviderError{Provider: p.Name(), Status: res.StatusCode, Message: msg}
	}
	return res, nil
}

func finishReason(s string) string {
	switch s {
	case "tool_calls", "function_call":
		return "tool_calls"
	case "length":
		return "length"
	case "content_filter":
		return "refusal"
	default:
		return "stop"
	}
}

func fromOAToolCalls(calls []oaToolCall) []ToolCall {
	out := make([]ToolCall, 0, len(calls))
	for _, c := range calls {
		args := json.RawMessage(c.Function.Arguments)
		if !json.Valid(args) {
			args = json.RawMessage(`{}`)
		}
		out = append(out, ToolCall{ID: c.ID, Name: c.Function.Name, Arguments: args})
	}
	return out
}

func (p *OpenAICompat) Generate(ctx context.Context, req Request) (*Response, error) {
	if err := p.Ready(); err != nil {
		return nil, err
	}
	res, err := p.post(ctx, "chat/completions", p.build(req, false))
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	var body oaResponse
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		return nil, &ProviderError{Provider: p.Name(), Message: "invalid response: " + err.Error()}
	}
	if len(body.Choices) == 0 {
		return nil, &ProviderError{Provider: p.Name(), Status: 502, Message: "response has no choices"}
	}
	c := body.Choices[0]
	out := &Response{Model: body.Model, FinishReason: finishReason(c.FinishReason), ToolCalls: fromOAToolCalls(c.Message.ToolCalls)}
	if c.Message.Content != nil {
		out.Content = *c.Message.Content
	}
	if len(out.ToolCalls) > 0 {
		out.FinishReason = "tool_calls"
	}
	if body.Usage != nil {
		out.Usage = Usage{InputTokens: body.Usage.PromptTokens, OutputTokens: body.Usage.CompletionTokens}
	}
	if out.Model == "" {
		out.Model = p.model
	}
	return out, nil
}

func (p *OpenAICompat) Stream(ctx context.Context, req Request, onDelta func(string)) (*Response, error) {
	if err := p.Ready(); err != nil {
		return nil, err
	}
	res, err := p.post(ctx, "chat/completions", p.build(req, true))
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()

	out := &Response{Model: p.model, FinishReason: "stop"}
	var text strings.Builder
	calls := map[int]*oaToolCall{} // tool calls arrive in fragments keyed by index
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			break
		}
		var chunk oaResponse
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		if chunk.Model != "" {
			out.Model = chunk.Model
		}
		if chunk.Usage != nil {
			out.Usage = Usage{InputTokens: chunk.Usage.PromptTokens, OutputTokens: chunk.Usage.CompletionTokens}
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		c := chunk.Choices[0]
		if c.Delta.Content != nil && *c.Delta.Content != "" {
			text.WriteString(*c.Delta.Content)
			onDelta(*c.Delta.Content)
		}
		for _, tc := range c.Delta.ToolCalls {
			idx := 0
			if tc.Index != nil {
				idx = *tc.Index
			}
			cur := calls[idx]
			if cur == nil {
				cur = &oaToolCall{}
				calls[idx] = cur
			}
			if tc.ID != "" {
				cur.ID = tc.ID
			}
			if tc.Function.Name != "" {
				cur.Function.Name = tc.Function.Name
			}
			cur.Function.Arguments += tc.Function.Arguments
		}
		if c.FinishReason != "" {
			out.FinishReason = finishReason(c.FinishReason)
		}
	}
	if err := sc.Err(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			return nil, &ProviderError{Provider: p.Name(), Message: "stream closed unexpectedly"}
		}
		return nil, &ProviderError{Provider: p.Name(), Message: err.Error()}
	}
	out.Content = text.String()
	idxs := make([]int, 0, len(calls))
	for i := range calls {
		idxs = append(idxs, i)
	}
	sort.Ints(idxs)
	ordered := make([]oaToolCall, 0, len(calls))
	for _, i := range idxs {
		ordered = append(ordered, *calls[i])
	}
	out.ToolCalls = fromOAToolCalls(ordered)
	if len(out.ToolCalls) > 0 {
		out.FinishReason = "tool_calls"
	}
	if out.Usage == (Usage{}) { // endpoint ignored stream_options.include_usage
		out.Usage = Usage{InputTokens: estimateTokens(req), OutputTokens: len(out.Content)/4 + 1}
	}
	return out, nil
}

// estimateTokens is a rough fallback (~4 characters per token).
func estimateTokens(req Request) int {
	n := len(req.System)
	for _, m := range req.Messages {
		n += len(m.Content)
	}
	return n/4 + 1
}

const embedBatch = 64

func (p *OpenAICompat) Embed(ctx context.Context, texts []string) ([][]float32, Usage, error) {
	if err := p.Ready(); err != nil {
		return nil, Usage{}, err
	}
	if p.embedModel == "" {
		return nil, Usage{}, NotConfigured(p.Name(), "set AI_EMBED_MODEL")
	}
	out := make([][]float32, 0, len(texts))
	var usage Usage
	for start := 0; start < len(texts); start += embedBatch {
		batch := texts[start:min(start+embedBatch, len(texts))]
		res, err := p.post(ctx, "embeddings", map[string]any{"model": p.embedModel, "input": batch})
		if err != nil {
			return nil, usage, err
		}
		var body struct {
			Data []struct {
				Index     int       `json:"index"`
				Embedding []float32 `json:"embedding"`
			} `json:"data"`
			Usage *oaUsage `json:"usage"`
		}
		err = json.NewDecoder(res.Body).Decode(&body)
		_ = res.Body.Close()
		if err != nil || len(body.Data) != len(batch) {
			return nil, usage, &ProviderError{Provider: p.Name(), Status: 502, Message: "invalid embeddings response"}
		}
		sort.Slice(body.Data, func(i, j int) bool { return body.Data[i].Index < body.Data[j].Index })
		for _, d := range body.Data {
			out = append(out, d.Embedding)
		}
		if body.Usage != nil {
			usage.InputTokens += body.Usage.PromptTokens
		}
	}
	return out, usage, nil
}
