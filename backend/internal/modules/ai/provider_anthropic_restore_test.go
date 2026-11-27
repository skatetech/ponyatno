package ai

import (
	"encoding/json"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// Agent checkpoints store ProviderData as JSON; the restored turn must keep
// thinking blocks (signature included) and tool_use blocks intact.
func TestRestoreAssistantTurnRoundTrip(t *testing.T) {
	orig := anthropic.NewAssistantMessage(
		anthropic.NewThinkingBlock("sig-123", "secret reasoning"),
		anthropic.NewTextBlock("hello"),
		anthropic.NewToolUseBlock("toolu_1", map[string]any{"q": "x"}, "search"),
	)
	b, err := json.Marshal(orig)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := restoreAssistantTurn(b)
	if !ok || got.OfAssistant == nil || len(got.OfAssistant.Content) != 3 {
		t.Fatalf("restore failed: %v %+v", ok, got)
	}
	again, _ := json.Marshal(got)
	if string(again) != string(b) {
		t.Fatalf("round trip differs:\n%s\n%s", b, again)
	}
	if _, ok := restoreAssistantTurn(json.RawMessage(`{"foo":1}`)); ok {
		t.Fatal("garbage must not restore")
	}
}
