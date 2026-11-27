// Package items is the reference CRUD module. Copy it to start a new feature:
// dto.go (types + validation), repository.go (SQL), service.go (rules,
// ownership, audit), handler.go (HTTP), routes.go (paths + permissions).
package items

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"boilerplate/internal/shared/perm"
)

// `items:read` / `items:write` cover the caller's own items;
// the `:any` variants cover everyone's items.
const (
	PermRead     = "items:read"
	PermWrite    = "items:write"
	PermReadAny  = "items:read:any"
	PermWriteAny = "items:write:any"
)

var Permissions = []perm.Def{
	{Name: PermRead, Description: "View own items", DefaultRoles: perm.ForUser},
	{Name: PermWrite, Description: "Create, edit and delete own items", DefaultRoles: perm.ForUser},
	{Name: PermReadAny, Description: "View items of all users"},
	{Name: PermWriteAny, Description: "Edit and delete items of all users"},
}

var statuses = map[string]bool{"todo": true, "in_progress": true, "done": true}

type Item struct {
	ID          uuid.UUID `json:"id"`
	OwnerID     uuid.UUID `json:"owner_id"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type CreateRequest struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Status      string `json:"status"`
}

func validate(title, description, status string) map[string]string {
	errs := map[string]string{}
	if n := utf8.RuneCountInString(title); n < 1 || n > 200 {
		errs["title"] = "must be 1-200 characters"
	}
	if utf8.RuneCountInString(description) > 5000 {
		errs["description"] = "must be at most 5000 characters"
	}
	if !statuses[status] {
		errs["status"] = "must be one of: todo, in_progress, done"
	}
	return errs
}

func (r *CreateRequest) Validate() map[string]string {
	r.Title = strings.TrimSpace(r.Title)
	r.Description = strings.TrimSpace(r.Description)
	if r.Status == "" {
		r.Status = "todo"
	}
	return validate(r.Title, r.Description, r.Status)
}

// UpdateRequest is a partial update: nil fields keep their value.
type UpdateRequest struct {
	Title       *string `json:"title"`
	Description *string `json:"description"`
	Status      *string `json:"status"`
}

func (r *UpdateRequest) Validate() map[string]string {
	if r.Title == nil && r.Description == nil && r.Status == nil {
		return map[string]string{"body": "provide at least one field"}
	}
	return nil
}

type Filter struct {
	OwnerID *uuid.UUID
	Status  string
	Query   string
}
