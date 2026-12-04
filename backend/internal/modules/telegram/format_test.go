package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestFormatMessage(t *testing.T) {
	tests := []struct {
		name, input, want string
		entities          []messageEntity
	}{
		{"mail", "- **Stepik** — курс\n- **GitHub** — проверки", "- Stepik — курс\n- GitHub — проверки", []messageEntity{{"bold", 2, 6}, {"bold", 18, 6}}},
		{"emoji", "📬 **Почта**", "📬 Почта", []messageEntity{{"bold", 3, 5}}},
		{"inline code", "Открой `a_b@example.com`", "Открой a_b@example.com", []messageEntity{{"code", 7, 15}}},
		{"fenced code", "```go\nx := 1\n```", "x := 1\n", []messageEntity{{"pre", 0, 7}}},
		{"html", "**<b>& текст</b>**", "<b>& текст</b>", []messageEntity{{"bold", 0, 14}}},
		{"literal", "2 * 3; email_a@b.com; **незакрыто", "2 * 3; email_a@b.com; **незакрыто", nil},
		{"escape", `\*\*буквально\*\*`, "**буквально**", nil},
		{"quote", "Ответ\n> 📅 встреча", "Ответ\n📅 встреча", []messageEntity{{"blockquote", 6, 10}}},
		{"quote code", "> `literal`", "literal", []messageEntity{{"blockquote", 0, 7}}},
		{"quote not nested", "> > слова", "> слова", []messageEntity{{"blockquote", 0, 7}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text, entities := formatMessage(tt.input)
			if text != tt.want || !reflect.DeepEqual(entities, tt.entities) {
				t.Fatalf("got %q %+v; want %q %+v", text, entities, tt.want, tt.entities)
			}
		})
	}
}

func TestLiteralMessageTextPreservesSpeechAndLinks(t *testing.T) {
	for _, text := range []string{"> буквально", "📅 **встреча** `завтра`", `папка\файл`, "Открой https://example.com/a*b и **прочитай**"} {
		formatted, entities := formatMessage(literalMessageText(text))
		if formatted != text || len(entities) != 0 {
			t.Fatalf("literal text changed: %q -> %q, entities=%+v", text, formatted, entities)
		}
	}
}

func TestSendMessageFormatsAndSplitsNativeEntities(t *testing.T) {
	content := strings.Repeat("🍏", 2500)
	var text strings.Builder
	count, total := 0, 0
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text      string
			Entities  []messageEntity
			ParseMode string `json:"parse_mode"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		count++
		text.WriteString(body.Text)
		if body.ParseMode != "" {
			t.Error("must not parse untrusted text as Markdown/HTML")
		}
		if textUnits(body.Text) > maxMessageLen {
			t.Error("caption too long")
		}
		for _, e := range body.Entities {
			if e.Type != "bold" || e.Offset < 0 || e.Offset+e.Length > textUnits(body.Text) {
				t.Errorf("invalid entity %+v", e)
			}
			total += e.Length
		}
		okResult(w, Message{})
	})
	if err := c.SendMessage(context.Background(), 1, "**"+content+"**"); err != nil {
		t.Fatal(err)
	}
	if count != 2 || total != 5000 || text.String() != content {
		t.Fatalf("count=%d total=%d text len=%d", count, total, text.Len())
	}
}

func TestBoldAroundLongURLKeepsOffsetsAndLink(t *testing.T) {
	target := "https://example.org/?q=" + strings.Repeat("x", 5000)
	calls := 0
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text     string
			Entities []struct {
				Type           string
				Offset, Length int
				URL            string
			}
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls++
		if len(body.Entities) != 1 {
			t.Errorf("missing entity for %q", body.Text)
		} else {
			e := body.Entities[0]
			if e.Offset != 0 || e.Length != textUnits(body.Text) {
				t.Errorf("invalid entity range: %+v", e)
			}
			if calls == 2 {
				if e.Type != "text_link" || e.URL != target {
					t.Error("lost URL")
				}
			} else if e.Type != "bold" {
				t.Error("lost bold")
			}
		}
		okResult(w, Message{})
	})
	if err := c.SendMessage(context.Background(), 1, "**До "+target+" после**"); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("calls=%d", calls)
	}
}

func TestFormattingPreservesLiteralURL(t *testing.T) {
	const target = "https://example.org/a**b**/file?q=`value`"
	got, entities := formatMessage("Открой " + target + " и **проверь**")
	if got != "Открой "+target+" и проверь" || len(entities) != 1 || entities[0].Length != 7 {
		t.Fatalf("got %q %+v", got, entities)
	}
}

func TestFormattedEmptyMessageUsesFallback(t *testing.T) {
	for _, text := range []string{"```go\n```", "** **", "` `"} {
		t.Run(text, func(t *testing.T) {
			sent := false
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Text     string
					Entities []messageEntity
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body.Text != "…" || len(body.Entities) != 0 {
					t.Errorf("invalid fallback: %+v", body)
				}
				sent = true
				okResult(w, Message{})
			})
			if err := c.SendMessage(context.Background(), 1, text); err != nil {
				t.Fatal(err)
			}
			if !sent {
				t.Fatal("message was silently discarded")
			}
		})
	}
}
