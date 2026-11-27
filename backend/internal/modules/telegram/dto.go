// Package telegram is a thin Bot API transport: long-polling consumer, message
// sender and voice-file downloader. It delegates understanding to the assistant
// domain (which runs the LLM agent) and never talks to the LLM itself.
package telegram

// Update is a minimal getUpdates result (message and widget_query updates).
type Update struct {
	UpdateID    int64        `json:"update_id"`
	Message     *Message     `json:"message"`
	WidgetQuery *WidgetQuery `json:"widget_query"`
}

type Message struct {
	MessageID int64   `json:"message_id"`
	From      *User   `json:"from"`
	Chat      Chat    `json:"chat"`
	Text      string  `json:"text"`
	Voice     *Voice  `json:"voice"`
	Widget    *Widget `json:"widget"`
}

// Widget is the widget object returned by sendWidget.
type Widget struct {
	ID       string `json:"id"`
	HTML     string `json:"html"`
	ChatData string `json:"chat_data"`
}

// WidgetQuery is a tap on a widget button (TelegramWidget.request).
type WidgetQuery struct {
	ID           string `json:"id"`
	From         User   `json:"from"`
	Chat         Chat   `json:"chat"`
	MessageID    int64  `json:"message_id"`
	Data         string `json:"data"`
	WidgetID     string `json:"widget_id"`
	ChatInstance string `json:"chat_instance"`
}

type User struct {
	ID        int64  `json:"id"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
}

type Chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"` // private | group | supergroup | channel
}

type Voice struct {
	FileID   string `json:"file_id"`
	Duration int    `json:"duration"`
	FileSize int64  `json:"file_size"`
}

// SenderID returns the user id, falling back to the chat id for channel posts.
func (m *Message) SenderID() int64 {
	if m.From != nil {
		return m.From.ID
	}
	return m.Chat.ID
}
