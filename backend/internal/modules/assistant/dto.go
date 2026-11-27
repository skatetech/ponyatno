// Package assistant is the personal-assistant domain: shopping/todo lists,
// Telegram account links, Google (Calendar + Gmail) integration, alarms and
// speech-to-text. The Telegram transport lives in modules/telegram; the LLM
// agent reaches this domain through registered tools.
package assistant

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"boilerplate/internal/shared/perm"
)

const (
	PermRead     = "assistant:read"
	PermWrite    = "assistant:write"
	PermReadAny  = "assistant:read:any"
	PermWriteAny = "assistant:write:any"

	ListShopping = "shopping"
	ListTodo     = "todo"

	TaskAlarmFire = "assistant.alarm_fire"
	TaskTick      = "assistant.tick"
)

var Permissions = []perm.Def{
	{Name: PermRead, Description: "View own assistant data (lists, alarms, status)", DefaultRoles: perm.ForUser},
	{Name: PermWrite, Description: "Manage own lists, alarms and integrations", DefaultRoles: perm.ForUser},
	{Name: PermReadAny, Description: "View assistant data of all users"},
	{Name: PermWriteAny, Description: "Manage assistant data of all users"},
}

var lists = map[string]bool{ListShopping: true, ListTodo: true}

func ListTitle(list string) string {
	if list == ListShopping {
		return "Покупки"
	}
	return "Дела"
}

// ListItem is one entry of a shopping or todo list.
type ListItem struct {
	ID        uuid.UUID `json:"id"`
	OwnerID   uuid.UUID `json:"owner_id"`
	List      string    `json:"list"`
	Title     string    `json:"title"`
	Done      bool      `json:"done"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type CreateItemRequest struct {
	List  string `json:"list"`
	Title string `json:"title"`
}

func (r *CreateItemRequest) Validate() map[string]string {
	r.Title = strings.TrimSpace(r.Title)
	errs := map[string]string{}
	if !lists[r.List] {
		errs["list"] = "must be shopping or todo"
	}
	if n := utf8.RuneCountInString(r.Title); n < 1 || n > 200 {
		errs["title"] = "must be 1-200 characters"
	}
	return errs
}

type UpdateItemRequest struct {
	Title *string `json:"title"`
	Done  *bool   `json:"done"`
}

func (r *UpdateItemRequest) Validate() map[string]string {
	if r.Title == nil && r.Done == nil {
		return map[string]string{"body": "provide title or done"}
	}
	if r.Title != nil {
		if n := utf8.RuneCountInString(strings.TrimSpace(*r.Title)); n < 1 || n > 200 {
			return map[string]string{"title": "must be 1-200 characters"}
		}
	}
	return nil
}

// LinkRequest binds a Telegram account using the code from /start.
type LinkRequest struct {
	Code string `json:"code"`
}

func (r *LinkRequest) Validate() map[string]string {
	r.Code = strings.TrimSpace(r.Code)
	if r.Code == "" {
		return map[string]string{"code": "code is required"}
	}
	return nil
}

// Status is the web SPA dashboard payload.
type Status struct {
	TelegramLinked   bool   `json:"telegram_linked"`
	GoogleConnected  bool   `json:"google_connected"`
	GoogleEmail      string `json:"google_email"`
	WorkCalendarID   string `json:"work_calendar_id"`
	FamilyCalendarID string `json:"family_calendar_id"`
	STTEnabled       bool   `json:"stt_enabled"`
}
