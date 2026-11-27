package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// Mock is a deterministic provider with no network access. It is the default
// (AI_PROVIDER=mock), so the whole product works without any API key, and it
// backs tests and load scenarios.
//
// Behaviour:
//   - "/tool <name> <json>" in the last user message calls that tool;
//   - a question about the time calls a tool whose name ends in "time", if any;
//   - after a tool result it answers with that result;
//   - with RAG context in the system prompt it quotes the best fragment;
//   - "/fail" returns a provider error, "/slow" streams slowly (for stop tests);
//   - with JSONSchema set it returns a minimal object matching the schema.
type Mock struct {
	// Delay between streamed words; 0 in tests.
	Delay time.Duration
}

func NewMock() *Mock { return &Mock{Delay: 15 * time.Millisecond} }

func (m *Mock) Name() string  { return "mock" }
func (m *Mock) Model() string { return "mock-1" }
func (m *Mock) Ready() error  { return nil }

const mockEmbedDims = 256

var (
	toolCmdRe = regexp.MustCompile(`(?s)^/tool\s+(\S+)\s*(\{.*\})?\s*$`)
	timeRe    = regexp.MustCompile(`(?i)(what time|current time|time is it|который час|сколько времени|текущее время)`)
)

func countTokens(s string) int { return len(strings.Fields(s)) + 1 }

func (m *Mock) usage(req Request, out string) Usage {
	in := countTokens(req.System)
	for _, msg := range req.Messages {
		in += countTokens(msg.Content)
	}
	return Usage{InputTokens: in, OutputTokens: countTokens(out)}
}

func lastUser(req Request) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == RoleUser {
			return strings.TrimSpace(req.Messages[i].Content)
		}
	}
	return ""
}

func (m *Mock) plan(req Request) (*Response, error) {
	user := lastUser(req)
	if strings.HasPrefix(user, "/fail") {
		return nil, &ProviderError{Provider: "mock", Status: 500, Message: "simulated provider failure"}
	}
	if len(req.JSONSchema) > 0 {
		out := mockJSON(req.JSONSchema, user)
		return &Response{Content: out, Model: m.Model(), FinishReason: "stop", Usage: m.usage(req, out)}, nil
	}
	// A tool result just arrived: answer with it.
	if n := len(req.Messages); n > 0 && req.Messages[n-1].Role == RoleTool {
		var parts []string
		for i := n - 1; i >= 0 && req.Messages[i].Role == RoleTool; i-- {
			prefix := "Tool result"
			if req.Messages[i].ToolError {
				prefix = "Tool failed"
			}
			parts = append([]string{fmt.Sprintf("%s: %s", prefix, req.Messages[i].Content)}, parts...)
		}
		out := strings.Join(parts, "\n")
		return &Response{Content: out, Model: m.Model(), FinishReason: "stop", Usage: m.usage(req, out)}, nil
	}
	call := func(name string, args json.RawMessage) *Response {
		return &Response{Model: m.Model(), FinishReason: "tool_calls", Usage: m.usage(req, name),
			ToolCalls: []ToolCall{{ID: "call_" + shortHash(name+string(args)+fmt.Sprint(len(req.Messages))), Name: name, Arguments: args}}}
	}
	if mt := toolCmdRe.FindStringSubmatch(user); mt != nil {
		args := json.RawMessage(`{}`)
		if mt[2] != "" && json.Valid([]byte(mt[2])) {
			args = json.RawMessage(mt[2])
		}
		for _, t := range req.Tools {
			if t.Name == mt[1] {
				return call(t.Name, args), nil
			}
		}
		out := fmt.Sprintf("Tool %q is not available to you.", mt[1])
		return &Response{Content: out, Model: m.Model(), FinishReason: "stop", Usage: m.usage(req, out)}, nil
	}
	if timeRe.MatchString(user) {
		for _, t := range req.Tools {
			if strings.HasSuffix(t.Name, "time") {
				return call(t.Name, json.RawMessage(`{}`)), nil
			}
		}
	}
	out := "Mock answer to: " + user
	if ctxText := ragContext(req.System); ctxText != "" {
		out = "According to your documents: " + ctxText
	}
	return &Response{Content: out, Model: m.Model(), FinishReason: "stop", Usage: m.usage(req, out)}, nil
}

// ragContext extracts the first fragment the RAG layer put into the system prompt.
func ragContext(system string) string {
	const marker = "[1] "
	i := strings.Index(system, marker)
	if i < 0 {
		return ""
	}
	rest := system[i+len(marker):]
	if j := strings.Index(rest, "\n[2] "); j >= 0 {
		rest = rest[:j]
	}
	if j := strings.Index(rest, "\n</"); j >= 0 { // end of a tagged block (agent context)
		rest = rest[:j]
	}
	if j := strings.Index(rest, "\n"); j >= 0 { // skip the "(document name)" header line
		rest = rest[j+1:]
	}
	return truncate(strings.TrimSpace(rest), 400) + " [1]"
}

func (m *Mock) Generate(ctx context.Context, req Request) (*Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return m.plan(req)
}

func (m *Mock) Stream(ctx context.Context, req Request, onDelta func(string)) (*Response, error) {
	resp, err := m.plan(req)
	if err != nil {
		return nil, err
	}
	delay := m.Delay
	if strings.HasPrefix(lastUser(req), "/slow") {
		delay = 300 * time.Millisecond
	}
	words := strings.SplitAfter(resp.Content, " ")
	for i, w := range words {
		if delay > 0 && i > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(delay):
			}
		} else if err := ctx.Err(); err != nil {
			return nil, err
		}
		if w != "" {
			onDelta(w)
		}
	}
	return resp, nil
}

// Embed builds bag-of-words vectors with feature hashing: texts that share
// words get a high cosine similarity, so RAG behaves sensibly without a model.
func (m *Mock) Embed(ctx context.Context, texts []string) ([][]float32, Usage, error) {
	if err := ctx.Err(); err != nil {
		return nil, Usage{}, err
	}
	out := make([][]float32, len(texts))
	var usage Usage
	for i, t := range texts {
		out[i] = hashEmbed(t)
		usage.InputTokens += countTokens(t)
	}
	return out, usage, nil
}

func hashEmbed(text string) []float32 {
	v := make([]float32, mockEmbedDims)
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for _, w := range words {
		if len(w) < 3 {
			continue // skip most stop words
		}
		if r := []rune(w); len(r) > 6 {
			w = string(r[:6]) // crude stemming: "documents" ~ "document"
		}
		h := fnv.New32a()
		_, _ = h.Write([]byte(w))
		v[h.Sum32()%mockEmbedDims]++
	}
	var norm float64
	for _, x := range v {
		norm += float64(x) * float64(x)
	}
	if norm == 0 {
		v[0] = 1
		return v
	}
	n := float32(math.Sqrt(norm))
	for i := range v {
		v[i] /= n
	}
	return v
}

func shortHash(s string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(s))
	return fmt.Sprintf("%08x", h.Sum32())
}

// mockJSON produces an object with every property of the schema filled in.
func mockJSON(schema json.RawMessage, text string) string {
	var s struct {
		Properties map[string]struct {
			Type string   `json:"type"`
			Enum []string `json:"enum"`
		} `json:"properties"`
	}
	_ = json.Unmarshal(schema, &s)
	out := map[string]any{}
	for name, p := range s.Properties {
		switch {
		case len(p.Enum) > 0:
			out[name] = p.Enum[0]
		case p.Type == "integer" || p.Type == "number":
			out[name] = len(strings.Fields(text))
		case p.Type == "boolean":
			out[name] = true
		case p.Type == "array":
			out[name] = []any{}
		case p.Type == "object":
			out[name] = map[string]any{}
		default:
			out[name] = truncate(text, 80)
		}
	}
	b, _ := json.Marshal(out)
	return string(b)
}
