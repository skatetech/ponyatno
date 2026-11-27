package ai

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"boilerplate/internal/platform/config"
	"boilerplate/internal/shared/apperr"
)

// ---- OpenAI-compatible ----

func openAIServer(t *testing.T, handler func(w http.ResponseWriter, path string, body map[string]any)) (*OpenAICompat, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{"error":{"message":"Incorrect API key provided"}}`)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		handler(w, r.URL.Path, body)
	}))
	t.Cleanup(srv.Close)
	return NewOpenAICompat(OpenAIOptions{BaseURL: srv.URL + "/v1", APIKey: "sk-test", Model: "test-model", EmbedModel: "embed-model"}), srv
}

func TestOpenAIGenerateRequestAndResponse(t *testing.T) {
	var got map[string]any
	p, _ := openAIServer(t, func(w http.ResponseWriter, path string, body map[string]any) {
		got = body
		if path != "/v1/chat/completions" {
			t.Errorf("path %s", path)
		}
		_, _ = io.WriteString(w, `{"model":"test-model-2026","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":null,
			"tool_calls":[{"id":"c1","type":"function","function":{"name":"add","arguments":"{\"a\":1}"}}]}}],"usage":{"prompt_tokens":11,"completion_tokens":7}}`)
	})
	temp := 0.2
	resp, err := p.Generate(ctx, Request{
		System: "be brief", MaxTokens: 100, Temperature: &temp,
		Tools:      []ToolDef{{Name: "add", Description: "adds", Schema: json.RawMessage(`{"type":"object"}`)}},
		JSONSchema: json.RawMessage(`{"type":"object"}`),
		Messages: []Message{
			{Role: RoleUser, Content: "hi"},
			{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "c0", Name: "add", Arguments: json.RawMessage(`{"a":0}`)}}},
			{Role: RoleTool, ToolCallID: "c0", Content: "0"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.FinishReason != "tool_calls" || len(resp.ToolCalls) != 1 || string(resp.ToolCalls[0].Arguments) != `{"a":1}` ||
		resp.Usage != (Usage{11, 7}) || resp.Model != "test-model-2026" {
		t.Fatalf("%+v", resp)
	}
	msgs := got["messages"].([]any)
	if len(msgs) != 4 || msgs[0].(map[string]any)["role"] != "system" {
		t.Fatalf("messages: %v", msgs)
	}
	assistant := msgs[2].(map[string]any)
	call := assistant["tool_calls"].([]any)[0].(map[string]any)
	if assistant["content"] != nil || call["id"] != "c0" || call["function"].(map[string]any)["arguments"] != `{"a":0}` {
		t.Fatalf("assistant tool call: %v", assistant)
	}
	if tool := msgs[3].(map[string]any); tool["role"] != "tool" || tool["tool_call_id"] != "c0" {
		t.Fatalf("tool message: %v", tool)
	}
	if got["model"] != "test-model" || got["max_tokens"] != 100.0 || got["temperature"] != 0.2 || got["max_completion_tokens"] != nil {
		t.Fatalf("params: %v", got)
	}
	if rf := got["response_format"].(map[string]any); rf["type"] != "json_schema" {
		t.Fatalf("response_format: %v", rf)
	}
	if fn := got["tools"].([]any)[0].(map[string]any)["function"].(map[string]any); fn["name"] != "add" {
		t.Fatalf("tools: %v", got["tools"])
	}
}

func TestOpenAIStreamAssemblesTextAndFragmentedToolCalls(t *testing.T) {
	p, _ := openAIServer(t, func(w http.ResponseWriter, _ string, body map[string]any) {
		if body["stream"] != true || body["stream_options"].(map[string]any)["include_usage"] != true {
			t.Errorf("stream flags: %v", body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, chunk := range []string{
			`{"choices":[{"delta":{"role":"assistant","content":"Hel"}}]}`,
			`{"choices":[{"delta":{"content":"lo"}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"add","arguments":"{\"a\""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":":1}"}},{"index":1,"id":"c2","function":{"name":"sub","arguments":"{}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":9}}`,
		} {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
		_, _ = io.WriteString(w, ": keep-alive\n\ndata: [DONE]\n\n")
	})
	var deltas []string
	resp, err := p.Stream(ctx, Request{Messages: []Message{{Role: RoleUser, Content: "hi"}}}, func(s string) { deltas = append(deltas, s) })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(deltas, "|") != "Hel|lo" || resp.Content != "Hello" {
		t.Fatalf("deltas=%v content=%q", deltas, resp.Content)
	}
	if len(resp.ToolCalls) != 2 || resp.ToolCalls[0].ID != "c1" || string(resp.ToolCalls[0].Arguments) != `{"a":1}` || resp.ToolCalls[1].Name != "sub" {
		t.Fatalf("tool calls: %+v", resp.ToolCalls)
	}
	if resp.Usage != (Usage{20, 9}) || resp.FinishReason != "tool_calls" {
		t.Fatalf("%+v", resp)
	}
}

func TestOpenAIStreamWithoutUsageEstimates(t *testing.T) {
	p, _ := openAIServer(t, func(w http.ResponseWriter, _ string, _ map[string]any) {
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi there\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	})
	resp, err := p.Stream(ctx, Request{Messages: []Message{{Role: RoleUser, Content: "hello"}}}, func(string) {})
	if err != nil || resp.Usage.InputTokens == 0 || resp.Usage.OutputTokens == 0 {
		t.Fatalf("usage must be estimated when the endpoint omits it: %+v %v", resp, err)
	}
}

func TestOpenAIErrorsAndRetryClassification(t *testing.T) {
	status := 429
	p, _ := openAIServer(t, func(w http.ResponseWriter, _ string, _ map[string]any) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"error":{"message":"slow down"}}`)
	})
	for code, wantRetry := range map[int]bool{429: true, 500: true, 503: true, 400: false, 404: false} {
		status = code
		_, err := p.Generate(ctx, Request{Messages: []Message{{Role: RoleUser, Content: "x"}}})
		var pe *ProviderError
		ok := errors.As(err, &pe)
		if !ok || pe.Status != code || pe.Message != "slow down" || retryable(err) != wantRetry {
			t.Errorf("status %d: err=%v retryable=%v", code, err, retryable(err))
		}
	}
	// Wrong key → 401 → a clear message for the operator, no retry.
	bad := NewOpenAICompat(OpenAIOptions{BaseURL: p.baseURL, APIKey: "wrong", Model: "m"})
	_, err := bad.Generate(ctx, Request{Messages: []Message{{Role: RoleUser, Content: "x"}}})
	if retryable(err) || !apperr.Is(toAppError(err), "ai_auth_failed") {
		t.Fatalf("401: %v", err)
	}
	// Unreachable host → transport error → retryable.
	down := NewOpenAICompat(OpenAIOptions{BaseURL: "http://127.0.0.1:1/v1", APIKey: "k", Model: "m"})
	if _, err := down.Generate(ctx, Request{}); !retryable(err) {
		t.Fatalf("transport errors must be retryable: %v", err)
	}
}

func TestOpenAIEmbedBatchesAndKeepsOrder(t *testing.T) {
	calls := 0
	p, _ := openAIServer(t, func(w http.ResponseWriter, path string, body map[string]any) {
		calls++
		if path != "/v1/embeddings" || body["model"] != "embed-model" {
			t.Errorf("%s %v", path, body["model"])
		}
		input := body["input"].([]any)
		var data []string
		for i := len(input) - 1; i >= 0; i-- { // respond out of order on purpose
			data = append(data, fmt.Sprintf(`{"index":%d,"embedding":[%d,0.5]}`, i, len(input[i].(string))))
		}
		_, _ = fmt.Fprintf(w, `{"data":[%s],"usage":{"prompt_tokens":%d}}`, strings.Join(data, ","), len(input))
	})
	texts := make([]string, 70)
	for i := range texts {
		texts[i] = strings.Repeat("x", i+1)
	}
	vecs, usage, err := p.Embed(ctx, texts)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || len(vecs) != 70 || usage.InputTokens != 70 {
		t.Fatalf("calls=%d vecs=%d usage=%+v", calls, len(vecs), usage)
	}
	for i, v := range vecs {
		if int(v[0]) != i+1 {
			t.Fatalf("vector %d belongs to another text (%v)", i, v[0])
		}
	}
}

func TestOpenAIReadiness(t *testing.T) {
	noKey := NewOpenAICompat(OpenAIOptions{Model: "gpt"})
	err := noKey.Ready()
	if !apperr.Is(err, "ai_not_configured") || !strings.Contains(err.Error(), "AI_API_KEY") {
		t.Fatalf("OpenAI without a key: %v", err)
	}
	if _, gerr := noKey.Generate(ctx, Request{}); !apperr.Is(gerr, "ai_not_configured") {
		t.Fatalf("calls must be refused before any network I/O: %v", gerr)
	}
	ollama := NewOpenAICompat(OpenAIOptions{BaseURL: "http://localhost:11434/v1", Model: "llama3"})
	if err := ollama.Ready(); err != nil {
		t.Fatalf("a custom endpoint may be keyless (Ollama): %v", err)
	}
	if err := NewOpenAICompat(OpenAIOptions{APIKey: "k"}).Ready(); !apperr.Is(err, "ai_not_configured") {
		t.Fatalf("missing model: %v", err)
	}
	if _, _, err := NewOpenAICompat(OpenAIOptions{APIKey: "k", Model: "m"}).Embed(ctx, []string{"x"}); !apperr.Is(err, "ai_not_configured") {
		t.Fatalf("missing embed model: %v", err)
	}
	// OpenAI itself wants max_completion_tokens.
	official := NewOpenAICompat(OpenAIOptions{APIKey: "k", Model: "m"})
	if b := official.build(Request{MaxTokens: 5}, false); b.MaxCompletionTokens != 5 || b.MaxTokens != 0 {
		t.Fatalf("%+v", b)
	}
}

// ---- Anthropic (official SDK against a fake Messages API) ----

func anthropicServer(t *testing.T, handler func(w http.ResponseWriter, body map[string]any)) *Anthropic {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// SDK versions differ in which header carries the key; accept both.
		authed := r.Header.Get("X-Api-Key") == "sk-ant-test" || r.Header.Get("Authorization") == "Bearer sk-ant-test"
		if r.URL.Path != "/v1/messages" || !authed {
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		handler(w, body)
	}))
	t.Cleanup(srv.Close)
	return NewAnthropic(AnthropicOptions{APIKey: "sk-ant-test", Model: "claude-opus-5-5", BaseURL: srv.URL})
}

func TestAnthropicGenerateToolUseRoundTrip(t *testing.T) {
	var bodies []map[string]any
	p := anthropicServer(t, func(w http.ResponseWriter, body map[string]any) {
		bodies = append(bodies, body)
		w.Header().Set("Content-Type", "application/json")
		if len(bodies) == 1 {
			_, _ = io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5","stop_reason":"tool_use",
				"content":[{"type":"thinking","thinking":"","signature":"sig-abc"},{"type":"text","text":"Let me add."},
				{"type":"tool_use","id":"toolu_1","name":"add","input":{"a":2,"b":3}}],
				"usage":{"input_tokens":30,"output_tokens":12,"cache_read_input_tokens":5,"cache_creation_input_tokens":0}}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"msg_2","type":"message","role":"assistant","model":"claude-opus-5-5","stop_reason":"end_turn",
			"content":[{"type":"text","text":"The sum is 5."}],"usage":{"input_tokens":50,"output_tokens":6}}`)
	})
	temp := 0.7
	req := Request{
		System: "be brief", MaxTokens: 256, Temperature: &temp,
		Tools:    []ToolDef{{Name: "add", Description: "adds", Schema: json.RawMessage(`{"type":"object","properties":{"a":{"type":"integer"}},"required":["a"]}`)}},
		Messages: []Message{{Role: RoleUser, Content: "2+3?"}},
	}
	first, err := p.Generate(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if first.FinishReason != "tool_calls" || first.Content != "Let me add." || len(first.ToolCalls) != 1 ||
		first.ToolCalls[0].ID != "toolu_1" || string(first.ToolCalls[0].Arguments) != `{"a":2,"b":3}` {
		t.Fatalf("%+v", first)
	}
	if first.Usage != (Usage{InputTokens: 35, OutputTokens: 12}) {
		t.Fatalf("cached tokens count as input: %+v", first.Usage)
	}
	sent := bodies[0]
	if sent["model"] != "claude-opus-5-5" || sent["max_tokens"] != 256.0 {
		t.Fatalf("params: %v", sent)
	}
	if _, has := sent["temperature"]; has {
		t.Fatal("temperature must not be sent: current models reject sampling parameters")
	}
	if _, has := sent["thinking"]; has {
		t.Fatal("thinking must be left to the model default (adaptive)")
	}
	tool := sent["tools"].([]any)[0].(map[string]any)
	if tool["name"] != "add" || tool["input_schema"].(map[string]any)["required"].([]any)[0] != "a" {
		t.Fatalf("tool: %v", tool)
	}

	// Second turn: the assistant turn is replayed unchanged, tool results go in one user message.
	req.Messages = append(req.Messages,
		Message{Role: RoleAssistant, Content: first.Content, ToolCalls: first.ToolCalls, ProviderData: first.ProviderData},
		Message{Role: RoleTool, ToolCallID: "toolu_1", Content: "5"},
		Message{Role: RoleTool, ToolCallID: "toolu_2", Content: "oops", ToolError: true},
	)
	second, err := p.Generate(ctx, req)
	if err != nil || second.Content != "The sum is 5." || second.FinishReason != "stop" {
		t.Fatalf("%+v %v", second, err)
	}
	msgs := bodies[1]["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("want user, assistant, user(tool results); got %d messages", len(msgs))
	}
	blocks := msgs[1].(map[string]any)["content"].([]any)
	if blocks[0].(map[string]any)["type"] != "thinking" || blocks[0].(map[string]any)["signature"] != "sig-abc" {
		t.Fatalf("thinking block must be passed back unchanged: %v", blocks[0])
	}
	results := msgs[2].(map[string]any)["content"].([]any)
	if msgs[2].(map[string]any)["role"] != "user" || len(results) != 2 {
		t.Fatalf("tool results: %v", msgs[2])
	}
	r0, r1 := results[0].(map[string]any), results[1].(map[string]any)
	if r0["type"] != "tool_result" || r0["tool_use_id"] != "toolu_1" || r1["is_error"] != true {
		t.Fatalf("%v %v", r0, r1)
	}
}

func TestAnthropicStructuredOutputAndRefusal(t *testing.T) {
	var sent map[string]any
	p := anthropicServer(t, func(w http.ResponseWriter, body map[string]any) {
		sent = body
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"m","type":"message","role":"assistant","model":"claude-opus-5-5","stop_reason":"refusal",
			"stop_details":{"type":"refusal","category":"cyber","explanation":"declined"},"content":[],"usage":{"input_tokens":1,"output_tokens":0}}`)
	})
	resp, err := p.Generate(ctx, Request{Messages: []Message{{Role: RoleUser, Content: "x"}},
		JSONSchema: json.RawMessage(`{"type":"object","properties":{"label":{"type":"string"}}}`)})
	if err != nil {
		t.Fatal(err)
	}
	format := sent["output_config"].(map[string]any)["format"].(map[string]any)
	if format["type"] != "json_schema" || format["schema"].(map[string]any)["type"] != "object" {
		t.Fatalf("structured output must use output_config.format: %v", sent["output_config"])
	}
	if resp.FinishReason != "refusal" || resp.Content == "" {
		t.Fatalf("a refusal must be surfaced, not returned as an empty answer: %+v", resp)
	}
}

func TestAnthropicStream(t *testing.T) {
	p := anthropicServer(t, func(w http.ResponseWriter, body map[string]any) {
		if body["stream"] != true {
			t.Errorf("stream flag missing: %v", body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, ev := range [][2]string{
			{"message_start", `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"usage":{"input_tokens":25,"output_tokens":1}}}`},
			{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
			{"ping", `{"type":"ping"}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" world"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":0}`},
			{"content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_9","name":"add","input":{}}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"a\":"}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"1}"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":1}`},
			{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":15}}`},
			{"message_stop", `{"type":"message_stop"}`},
		} {
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev[0], ev[1])
		}
	})
	var deltas []string
	resp, err := p.Stream(ctx, Request{Messages: []Message{{Role: RoleUser, Content: "hi"}}}, func(s string) { deltas = append(deltas, s) })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(deltas, "|") != "Hello| world" || resp.Content != "Hello world" {
		t.Fatalf("deltas=%v content=%q", deltas, resp.Content)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].ID != "toolu_9" || string(resp.ToolCalls[0].Arguments) != `{"a":1}` || resp.FinishReason != "tool_calls" {
		t.Fatalf("%+v", resp)
	}
	if resp.Usage.InputTokens != 25 || resp.Usage.OutputTokens != 15 {
		t.Fatalf("usage: %+v", resp.Usage)
	}
}

func TestAnthropicErrorsAndReadiness(t *testing.T) {
	status := 529
	calls := 0
	p := anthropicServer(t, func(w http.ResponseWriter, _ map[string]any) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`)
	})
	_, err := p.Generate(ctx, Request{Messages: []Message{{Role: RoleUser, Content: "x"}}})
	var pe *ProviderError
	ok := errors.As(err, &pe)
	if !ok || pe.Status != 529 || !retryable(err) {
		t.Fatalf("overloaded must be a retryable provider error: %v", err)
	}
	if calls != 1 {
		t.Fatalf("the SDK must not retry on its own (the service owns retries): %d calls", calls)
	}
	status = 400
	if _, err := p.Generate(ctx, Request{Messages: []Message{{Role: RoleUser, Content: "x"}}}); retryable(err) {
		t.Fatalf("400 must not be retried: %v", err)
	}
	noKey := NewAnthropic(AnthropicOptions{Model: "claude-opus-5-5"})
	if err := noKey.Ready(); !apperr.Is(err, "ai_not_configured") || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Fatalf("%v", err)
	}
	if _, _, err := p.Embed(ctx, []string{"x"}); !apperr.Is(err, "ai_not_configured") || !strings.Contains(err.Error(), "AI_EMBED_PROVIDER") {
		t.Fatalf("embeddings must explain the alternative: %v", err)
	}
}

func TestFactory(t *testing.T) {
	chat, embed, err := NewProviders(config.AIConfig{Provider: "mock", EmbedProvider: "mock"})
	if err != nil || chat.Name() != "mock" || embed.Name() != "mock" || chat.Ready() != nil {
		t.Fatal(err)
	}
	chat, embed, err = NewProviders(config.AIConfig{Provider: "anthropic", EmbedProvider: "openai_compat", AnthropicModel: "claude-opus-5-5"})
	if err != nil || chat.Name() != "anthropic" || embed.Name() != "openai_compat" {
		t.Fatal(err)
	}
	if chat.Ready() == nil {
		t.Fatal("a provider without a key is built but not ready, so the app can still start")
	}
	if _, _, err := NewProviders(config.AIConfig{Provider: "nope", EmbedProvider: "mock"}); err == nil {
		t.Fatal("unknown provider accepted")
	}
	if _, _, err := NewProviders(config.AIConfig{Provider: "mock", EmbedProvider: "nope"}); err == nil {
		t.Fatal("unknown embed provider accepted")
	}
}

func TestOpenAIRoutingObjectIsSent(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	no := false
	p := NewOpenAICompat(OpenAIOptions{BaseURL: srv.URL + "/v1", APIKey: "k", Model: "m",
		Routing: &Routing{Order: []string{"sail", "river"}, AllowFallbacks: &no}})
	if _, err := p.Generate(t.Context(), Request{Messages: []Message{{Role: RoleUser, Content: "hi"}}}); err != nil {
		t.Fatal(err)
	}
	pr, _ := got["provider"].(map[string]any)
	if pr == nil || pr["allow_fallbacks"] != false || len(pr["order"].([]any)) != 2 {
		t.Fatalf("provider object: %v", got["provider"])
	}

	plain := NewOpenAICompat(OpenAIOptions{BaseURL: srv.URL + "/v1", APIKey: "k", Model: "m"})
	got = nil
	_, _ = plain.Generate(t.Context(), Request{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
	if _, ok := got["provider"]; ok {
		t.Fatal("provider must be omitted when routing is not configured")
	}
}
