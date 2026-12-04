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
	"unicode"

	"boilerplate/internal/platform/config"
	"boilerplate/internal/shared/apperr"
)

// Transcriber turns voice audio into text.
type Transcriber interface {
	Transcribe(ctx context.Context, audio []byte, filename string) (string, error)
}

// STT supports OpenAI-compatible transcription endpoints and Yandex SpeechKit.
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
	if len(audio) == 0 {
		return "", apperr.BadRequest("аудиосообщение пустое")
	}
	ext := strings.ToLower(filepath.Ext(filename))
	ogg := ext == ".ogg" || ext == ".oga" || ext == ".opus"
	var text string
	var err error
	switch s.provider {
	case "yandex":
		if !ogg {
			return "", apperr.BadRequest("Для Yandex SpeechKit отправьте голосовое сообщение Telegram или файл Ogg Opus.")
		}
		text, err = s.yandex(ctx, audio)
	case "routerai":
		text, err = s.routerai(ctx, audio, filename)
	default:
		return "", apperr.Unavailable("stt_provider", "Неизвестный провайдер распознавания речи")
	}
	if err == nil {
		text, err = validateTranscript(text)
	}
	if err != nil && s.provider != "yandex" && s.yandexKey != "" && ogg && ctx.Err() == nil {
		text, err = s.yandex(ctx, audio)
		if err == nil {
			text, err = validateTranscript(text)
		}
	}
	return text, err
}

// Reject obvious decoding loops rather than guessing what command was spoken.
// This is an artifact check, not an estimate of recognition confidence.
func validateTranscript(text string) (string, error) {
	text = strings.Join(strings.Fields(text), " ")
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	bad := len(words) == 0
	normalized := strings.Join(words, " ")
	for _, phrase := range []string{"продолжение следует", "спасибо за просмотр", "субтитры сделал"} {
		if strings.Count(normalized, phrase) >= 2 {
			bad = true
		}
	}
	for width := 2; width <= 6 && !bad; width++ {
		for i := 0; i+3*width <= len(words); i++ {
			a := strings.Join(words[i:i+width], " ")
			if a == strings.Join(words[i+width:i+2*width], " ") && a == strings.Join(words[i+2*width:i+3*width], " ") {
				bad = true
				break
			}
		}
	}
	if bad {
		return "", apperr.BadRequest("Не удалось надёжно распознать речь: пустой текст или повторяющиеся фрагменты. Запишите сообщение ещё раз или отправьте команду текстом. Действия не запускались.")
	}
	return text, nil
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
	if strings.Contains(strings.ToLower(s.model), "whisper") {
		_ = w.WriteField("temperature", "0")
	}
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
