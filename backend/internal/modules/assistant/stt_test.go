package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"boilerplate/internal/platform/config"
)

func TestSTTDisabled(t *testing.T) {
	s := NewSTT(config.STTConfig{Provider: "off"})
	if _, err := s.Transcribe(context.Background(), []byte("x"), "v.ogg"); err == nil {
		t.Fatal("expected disabled error")
	}
}

func TestSTTRouterAI(t *testing.T) {
	var gotModel, gotLang, gotFile, gotTemperature string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/audio/transcriptions") {
			t.Errorf("bad path %s", r.URL.Path)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		gotModel = r.FormValue("model")
		gotLang = r.FormValue("language")
		gotTemperature = r.FormValue("temperature")
		f, _, _ := r.FormFile("file")
		if f != nil {
			buf := make([]byte, 16)
			n, _ := f.Read(buf)
			gotFile = string(buf[:n])
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"text": "привет мир"})
	}))
	defer srv.Close()
	s := NewSTT(config.STTConfig{Provider: "routerai", BaseURL: srv.URL, APIKey: "k", Model: "openai/whisper-large-v3-turbo", MaxBytes: 1 << 20})
	text, err := s.Transcribe(context.Background(), []byte("OGGDATA"), "voice.ogg")
	if err != nil || text != "привет мир" {
		t.Fatalf("%q %v", text, err)
	}
	if gotModel != "openai/whisper-large-v3-turbo" || gotLang != "ru" || gotFile != "OGGDATA" || gotTemperature != "0" {
		t.Fatalf("multipart fields: model=%q lang=%q file=%q", gotModel, gotLang, gotFile)
	}
}

func TestTranscriptRejectsEmptyAndDecodingLoops(t *testing.T) {
	for _, text := range []string{"", "   ", "...", "Продолжение следует... Продолжение следует... Максим сказал: поставь будильник", "поставь будильник поставь будильник поставь будильник"} {
		if got, err := validateTranscript(text); err == nil || got != "" {
			t.Fatalf("unsafe transcript accepted: %q %v", got, err)
		}
	}
	for _, text := range []string{"Запиши стоматолога завтра в 15:00 и напомни за 10 минут.", "Напомни посмотреть фильм Продолжение следует", "Да, да, я согласен"} {
		if _, err := validateTranscript(text); err != nil {
			t.Fatalf("valid transcript rejected: %q %v", text, err)
		}
	}
}

func TestSTTFallbackOnRepeatedTranscript(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"text": "Продолжение следует. Продолжение следует."})
	}))
	defer primary.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"result": "Запиши врача завтра в 15 часов"})
	}))
	defer fallback.Close()
	s := NewSTT(config.STTConfig{Provider: "routerai", BaseURL: primary.URL, YandexAPIKey: "key"})
	s.yandexURL = fallback.URL
	text, err := s.Transcribe(context.Background(), []byte("OGG"), "voice.ogg")
	if err != nil || text != "Запиши врача завтра в 15 часов" {
		t.Fatalf("%q %v", text, err)
	}
}

func TestSTTSizeLimit(t *testing.T) {
	s := NewSTT(config.STTConfig{Provider: "routerai", BaseURL: "http://x", MaxBytes: 4})
	if _, err := s.Transcribe(context.Background(), []byte("toolarge"), "v.ogg"); err == nil {
		t.Fatal("expected size limit error")
	}
}

func TestSTTFallbackToYandex(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer bad.Close()
	yandex := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Api-Key yk" {
			t.Errorf("bad yandex auth %q", r.Header.Get("Authorization"))
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"result": "из яндекса"})
	}))
	defer yandex.Close()
	s := NewSTT(config.STTConfig{Provider: "routerai", BaseURL: bad.URL, APIKey: "k", Model: "m", YandexAPIKey: "yk", MaxBytes: 1 << 20})
	s.yandexURL = yandex.URL
	text, err := s.Transcribe(context.Background(), []byte("OGG"), "v.ogg")
	if err != nil || text != "из яндекса" {
		t.Fatalf("fallback: %q %v", text, err)
	}
}

func TestSTTYandex(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.RawQuery, "format=oggopus") {
			t.Errorf("expected oggopus, got %s", r.URL.RawQuery)
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"result": "яндекс текст"})
	}))
	defer srv.Close()
	s := NewSTT(config.STTConfig{Provider: "yandex", YandexAPIKey: "yk", YandexFolderID: "f1", MaxBytes: 1 << 20})
	s.yandexURL = srv.URL
	text, err := s.Transcribe(context.Background(), []byte("OGG"), "v.ogg")
	if err != nil || text != "яндекс текст" {
		t.Fatalf("%q %v", text, err)
	}
}

func TestYandexRejectsUnsupportedFileFormat(t *testing.T) {
	s := NewSTT(config.STTConfig{Provider: "yandex"})
	if _, err := s.Transcribe(context.Background(), []byte("MP3"), "audio.mp3"); err == nil || !strings.Contains(err.Error(), "Ogg Opus") {
		t.Fatalf("format error: %v", err)
	}
}
