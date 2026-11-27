package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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

func TestSendMessageSplit(t *testing.T) {
	var calls int
	var lengths []int
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		lengths = append(lengths, len([]rune(body["text"].(string))))
		okResult(w, map[string]any{})
	})
	long := strings.Repeat("я", 5000)
	if err := c.SendMessage(context.Background(), 1, long); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || lengths[0] != 4096 || lengths[1] != 904 {
		t.Fatalf("split: calls=%d lengths=%v", calls, lengths)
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

func TestUnchangedWidgetEditSucceeds(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"ok":false,"description":"Bad Request: message is not modified"}`))
	})
	if err := client.EditMessageWidgetData(context.Background(), 7, 10, "{}"); err != nil {
		t.Fatal(err)
	}
}
