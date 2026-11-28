package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"boilerplate/internal/platform/config"
	"boilerplate/internal/shared/apperr"
)

// Transcriber turns voice audio into text.
type Transcriber interface {
	Transcribe(ctx context.Context, audio []byte, filename string) (string, error)
}

// STT is a config-gated speech-to-text client. RouterAI (OpenAI-compatible
// /audio/transcriptions) is primary; Yandex SpeechKit is the fallback.
type STT struct {
	provider     string
	baseURL      string
	apiKey       string
	model        string
	yandexKey    string
	yandexFolder string
	yandexURL    string
	maxBytes     int64
	http         *http.Client
}

func NewSTT(cfg config.STTConfig) *STT {
	return &STT{
		provider: cfg.Provider, baseURL: cfg.BaseURL, apiKey: cfg.APIKey, model: cfg.Model,
		yandexKey: cfg.YandexAPIKey, yandexFolder: cfg.YandexFolderID,
		yandexURL: "https://stt.api.cloud.yandex.net/speech/v1/stt:recognize",
		maxBytes:  cfg.MaxBytes,
		http:      &http.Client{Timeout: 60 * time.Second},
	}
}

func (s *STT) Transcribe(ctx context.Context, audio []byte, filename string) (string, error) {
	if s.provider == "" || s.provider == "off" {
		return "", apperr.Unavailable("stt_disabled", "голосовые сообщения не настроены: задайте STT_PROVIDER")
	}
	if s.maxBytes > 0 && int64(len(audio)) > s.maxBytes {
		return "", apperr.BadRequest("аудиосообщение слишком большое")
	}
	ext := strings.ToLower(filepath.Ext(filename))
	ogg := ext == ".ogg" || ext == ".oga" || ext == ".opus"
	switch s.provider {
	case "yandex":
		if !ogg {
			return "", apperr.BadRequest("Для Yandex SpeechKit отправьте голосовое сообщение Telegram или файл Ogg Opus.")
		}
		return s.yandex(ctx, audio)
	default: // routerai
		text, err := s.routerai(ctx, audio, filename)
		if err != nil && s.yandexKey != "" && ogg {
			return s.yandex(ctx, audio)
		}
		return text, err
	}
}

func (s *STT) routerai(ctx context.Context, audio []byte, filename string) (string, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		return "", err
	}
	if _, err := part.Write(audio); err != nil {
		return "", err
	}
	_ = w.WriteField("model", s.model)
	_ = w.WriteField("language", "ru")
	_ = w.WriteField("response_format", "json")
	if err := w.Close(); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+"/audio/transcriptions", &buf)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+s.apiKey)
	resp, err := s.http.Do(req)
	if err != nil {
		return "", apperr.Unavailable("stt_unavailable", "STT недоступен").WithCause(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", apperr.New(http.StatusBadGateway, "stt_error", fmt.Sprintf("STT HTTP %d", resp.StatusCode))
	}
	var out struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", apperr.Internal(err)
	}
	return out.Text, nil
}

func (s *STT) yandex(ctx context.Context, audio []byte) (string, error) {
	url := s.yandexURL + "?lang=ru-RU&format=oggopus"
	if s.yandexFolder != "" {
		url += "&folderId=" + s.yandexFolder
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(audio))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Api-Key "+s.yandexKey)
	resp, err := s.http.Do(req)
	if err != nil {
		return "", apperr.Unavailable("stt_unavailable", "Yandex STT недоступен").WithCause(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", apperr.New(http.StatusBadGateway, "stt_error", fmt.Sprintf("Yandex STT HTTP %d", resp.StatusCode))
	}
	var out struct {
		Result string `json:"result"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", apperr.Internal(err)
	}
	return out.Result, nil
}
