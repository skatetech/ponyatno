package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf16"
)

func newTestClient(t *testing.T, fn http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(fn)
	t.Cleanup(srv.Close)
	c := NewClient("TEST_TOKEN", "")
	c.Base = srv.URL
	return c
}

func okResult(w http.ResponseWriter, result any) {
	b, _ := json.Marshal(result)
	_ = json.NewEncoder(w).Encode(envelope{OK: true, Result: b})
}

func TestGetUpdates(t *testing.T) {
	var gotOffset int64
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/getUpdates") {
			t.Errorf("unexpected method %s", r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if off, ok := body["offset"].(float64); ok {
			gotOffset = int64(off)
		}
		okResult(w, []Update{{UpdateID: 7, Message: &Message{Text: "привет", Chat: Chat{ID: 42}}}})
	})
	updates, err := c.GetUpdates(context.Background(), 5, 25)
	if err != nil || len(updates) != 1 || updates[0].Message.Text != "привет" {
		t.Fatalf("%+v %v", updates, err)
	}
	if gotOffset != 5 {
		t.Fatalf("offset not sent: %d", gotOffset)
	}
}

func TestPlainTextMessages(t *testing.T) {
	var sent strings.Builder
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		caption, _ := body["text"].(string)
		if r.URL.Path != "/botTEST_TOKEN/sendMessage" || body["html"] != nil || caption == "" || len(utf16.Encode([]rune(caption))) > maxMessageLen {
			t.Errorf("invalid text message: %s", r.URL.Path)
		}
		sent.WriteString(caption)
		okResult(w, Message{})
	})
	for _, text := range []string{strings.Repeat("я", 5000), strings.Repeat("🍏", 513), strings.Repeat("а", 1000) + " https://example.org/длинная-ссылка", "<script> & текст", " "} {
		sent.Reset()
		if err := c.SendMessage(context.Background(), 1, text); err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(text) == "" {
			text = "…"
		}
		if sent.String() != text {
			t.Fatal("caption text changed")
		}
	}
}

func TestLongURLRemainsClickable(t *testing.T) {
	target := "https://example.org/?token=" + strings.Repeat("x", 5000)
	var captions []string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text     string
			Entities []struct {
				Type, URL      string
				Offset, Length int
			} `json:"entities"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		captions = append(captions, body.Text)
		if body.Text == "Открыть ссылку" {
			if len(body.Entities) != 1 {
				t.Error("missing clickable link")
			} else {
				entity := body.Entities[0]
				if entity.URL != target || entity.Type != "text_link" || entity.Offset != 0 || entity.Length != len([]rune(body.Text)) {
					t.Error("invalid link entity")
				}
			}
		}
		okResult(w, Message{})
	})
	if err := c.SendMessage(context.Background(), 1, "До "+target+" после"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(captions, "") != "До Открыть ссылку после" {
		t.Fatalf("unexpected captions %v", captions)
	}
}

func TestSettingsButton(t *testing.T) {
	const target = "https://example.org/mini-app/assistant"
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text   string
			Markup struct {
				Keyboard [][]struct {
					WebApp struct{ URL string } `json:"web_app"`
				} `json:"inline_keyboard"`
			} `json:"reply_markup"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		keys := body.Markup.Keyboard
		if r.URL.Path != "/botTEST_TOKEN/sendMessage" || body.Text == "" || len(keys) != 1 || len(keys[0]) != 1 || keys[0][0].WebApp.URL != target {
			t.Error("missing Mini App button")
		}
		okResult(w, Message{})
	})
	if err := c.SendWebApp(context.Background(), 1, target); err != nil {
		t.Fatal(err)
	}
}

func TestGetFileAndDownload(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/getFile"):
			okResult(w, fileResult{FilePath: "voice/file.oga"})
		case strings.Contains(r.URL.Path, "/file/bot"):
			if !strings.HasSuffix(r.URL.Path, "/voice/file.oga") {
				t.Errorf("bad file path %s", r.URL.Path)
			}
			_, _ = w.Write([]byte("OGGDATA"))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	path, err := c.GetFile(context.Background(), "fid")
	if err != nil || path != "voice/file.oga" {
		t.Fatalf("%s %v", path, err)
	}
	data, err := c.DownloadFile(context.Background(), path)
	if err != nil || string(data) != "OGGDATA" {
		t.Fatalf("%s %v", data, err)
	}
}

func TestAPIError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(envelope{OK: false, Description: "Bad Request: chat not found"})
	})
	err := c.SendMessage(context.Background(), 1, "x")
	if err == nil || !strings.Contains(err.Error(), "chat not found") {
		t.Fatalf("expected telegram error, got %v", err)
	}
}

func TestCommandParse(t *testing.T) {
	cases := map[string]string{"/start": "/start", "/HELP@mybot": "/help", "/today now": "/today", "привет": "", "/mail": "/mail"}
	for in, want := range cases {
		if got := command(in); got != want {
			t.Errorf("command(%q)=%q want %q", in, got, want)
		}
	}
}

func TestTokenNeverLeaksInErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close() // force a transport error whose *url.Error embeds the request URL
	c := NewClient("SECRET_TOKEN_123", "")
	c.Base = url
	_, err := c.GetUpdates(context.Background(), 0, 1)
	if err == nil {
		t.Fatal("expected transport error")
	}
	if strings.Contains(err.Error(), "SECRET_TOKEN_123") {
		t.Fatalf("bot token leaked into error: %v", err)
	}
}
