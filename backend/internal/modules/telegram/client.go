package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"boilerplate/internal/shared/apperr"
)

const maxMessageLen = 4096

// Client is a minimal Telegram Bot API client. Base is exported so tests can
// point it at an httptest server. The token is never logged.
type Client struct {
	token string
	Base  string
	http  *http.Client
}

// NewClient builds a client. proxyURL (http/https/socks5) routes Bot API traffic
// through a proxy — needed when the host cannot reach api.telegram.org directly.
func NewClient(token, proxyURL string) *Client {
	hc := &http.Client{Timeout: 70 * time.Second}
	if proxyURL != "" {
		if u, err := url.Parse(proxyURL); err == nil {
			hc.Transport = &http.Transport{Proxy: http.ProxyURL(u)}
		}
	}
	return &Client{token: token, Base: "https://api.telegram.org", http: hc}
}

type envelope struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	Description string          `json:"description"`
}

// sanitize strips the bot token from transport errors: *url.Error embeds the
// full request URL (which contains /bot<token>/), and these errors reach logs
// and the jobs API. The token must never leak there.
func (c *Client) sanitize(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(strings.ReplaceAll(err.Error(), c.token, "***"))
}

func (c *Client) call(ctx context.Context, method string, payload any, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Base+"/bot"+c.token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return apperr.Unavailable("telegram_unavailable", "Telegram API недоступен").WithCause(c.sanitize(err))
	}
	defer func() { _ = resp.Body.Close() }()
	var env envelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return apperr.Internal(err)
	}
	if !env.OK {
		return apperr.New(http.StatusBadGateway, "telegram_error", env.Description)
	}
	if out != nil && len(env.Result) > 0 {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

// GetUpdates long-polls for new message updates starting at offset.
func (c *Client) GetUpdates(ctx context.Context, offset int64, timeoutSec int) ([]Update, error) {
	payload := map[string]any{"timeout": timeoutSec, "allowed_updates": []string{"message", "callback_query"}}
	if offset > 0 {
		payload["offset"] = offset
	}
	var updates []Update
	if err := c.call(ctx, "getUpdates", payload, &updates); err != nil {
		return nil, err
	}
	return updates, nil
}

// SendMessage keeps links and bot commands in the native Telegram caption.
func (c *Client) SendMessage(ctx context.Context, chatID int64, text string) error {
	if strings.TrimSpace(text) == "" {
		text = "…"
	}

	text, entities := formatMessage(text)
	if strings.TrimSpace(text) == "" {
		text, entities = "…", nil
	}

	sendCaptions := func(part string, offset int) error {
		if strings.TrimSpace(part) == "" {
			return nil
		}
		for _, caption := range splitCaptions(part) {
			payload := map[string]any{"chat_id": chatID, "text": caption}
			length := textUnits(caption)
			if formatted := captionEntities(entities, offset, length); len(formatted) > 0 {
				payload["entities"] = formatted
			}
			if err := c.call(ctx, "sendMessage", payload, nil); err != nil {
				return err
			}
			offset += length
		}
		return nil
	}
	// A URL longer than one caption still needs a single, usable target.
	start := 0
	for _, match := range messageURL.FindAllStringIndex(text, -1) {
		target := text[match[0]:match[1]]
		if len(target) <= maxMessageLen || len(utf16.Encode([]rune(target))) <= maxMessageLen {
			continue
		}
		u, err := url.Parse(target)
		if err != nil || u.Hostname() == "" {
			continue
		}
		if err := sendCaptions(text[start:match[0]], textUnits(text[:start])); err != nil {
			return err
		}
		const label = "Открыть ссылку"
		err = c.call(ctx, "sendMessage", map[string]any{
			"chat_id": chatID, "text": label,
			"entities": []map[string]any{{"type": "text_link", "offset": 0, "length": len([]rune(label)), "url": target}},
		}, nil)
		if err != nil {
			return err
		}
		start = match[1]
	}
	return sendCaptions(text[start:], textUnits(text[:start]))
}

var messageURL = regexp.MustCompile(`(?i)https?://[^[:space:]<>"\x{00a0}]+`)

func splitCaptions(text string) []string {
	var captions []string
	for text != "" {
		units, boundary, end := 0, 0, len(text)
		for i, r := range text {
			units += utf16.RuneLen(r)
			if units > maxMessageLen {
				end = i
				if boundary > 0 {
					end = boundary
				}
				break
			}
			if unicode.IsSpace(r) {
				boundary = i + len(string(r))
			}
		}
		captions = append(captions, text[:end])
		text = text[end:]
	}
	return captions
}

func (c *Client) SendChatAction(ctx context.Context, chatID int64, action string) error {
	return c.call(ctx, "sendChatAction", map[string]any{"chat_id": chatID, "action": action}, nil)
}

type fileResult struct {
	FilePath string `json:"file_path"`
}

// GetFile resolves a file_id to a downloadable path.
func (c *Client) GetFile(ctx context.Context, fileID string) (string, error) {
	var f fileResult
	if err := c.call(ctx, "getFile", map[string]any{"file_id": fileID}, &f); err != nil {
		return "", err
	}
	return f.FilePath, nil
}

// DownloadFile fetches the file bytes (Telegram limit is 20 MB).
func (c *Client) DownloadFile(ctx context.Context, filePath string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+"/file/bot"+c.token+"/"+filePath, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, apperr.Unavailable("telegram_unavailable", "не удалось скачать файл").WithCause(c.sanitize(err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, apperr.New(http.StatusBadGateway, "telegram_error", fmt.Sprintf("file download HTTP %d", resp.StatusCode))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20+1))
	if len(body) > 20<<20 {
		return nil, apperr.BadRequest("Аудиосообщение слишком большое (лимит 20 МБ).")
	}
	return body, err
}

// SendWebApp opens the assistant SPA as a Telegram Mini App from a private chat.
func (c *Client) SendWebApp(ctx context.Context, chatID int64, target string) error {
	return c.call(ctx, "sendMessage", map[string]any{
		"chat_id": chatID,
		"text":    "Отправьте текст, голосовое сообщение или команду. /help — список команд. В настройках можно подключить почту и открыть память агента.",
		"reply_markup": map[string]any{"inline_keyboard": [][]map[string]any{
			{{"text": "Настройки", "web_app": map[string]string{"url": target}}},
		}},
	}, nil)
}
