// Package users implements the profile and user administration.
package users

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"boilerplate/internal/modules/auth"
	"boilerplate/internal/shared/perm"
)

const (
	PermRead   = "users:read"
	PermManage = "users:manage"
)

var Permissions = []perm.Def{
	{Name: PermRead, Description: "View the list of users"},
	{Name: PermManage, Description: "Edit, deactivate and delete users"},
}

type User struct {
	ID        uuid.UUID `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	IsActive  bool      `json:"is_active"`
	Roles     []string  `json:"roles"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type UpdateProfileRequest struct {
	Name string `json:"name"`
}

func (r *UpdateProfileRequest) Validate() map[string]string {
	r.Name = strings.TrimSpace(r.Name)
	if utf8.RuneCountInString(r.Name) > 100 {
		return map[string]string{"name": "must be at most 100 characters"}
	}
	return nil
}

type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (r *ChangePasswordRequest) Validate() map[string]string {
	errs := map[string]string{}
	if r.CurrentPassword == "" {
		errs["current_password"] = "is required"
	}
	if msg := auth.ValidatePassword(r.NewPassword); msg != "" {
		errs["new_password"] = msg
	}
	return errs
}

type AdminUpdateRequest struct {
	Name     *string `json:"name"`
	IsActive *bool   `json:"is_active"`
}

func (r *AdminUpdateRequest) Validate() map[string]string {
	if r.Name == nil && r.IsActive == nil {
		return map[string]string{"body": "provide name or is_active"}
	}
	if r.Name != nil {
		*r.Name = strings.TrimSpace(*r.Name)
		if utf8.RuneCountInString(*r.Name) > 100 {
			return map[string]string{"name": "must be at most 100 characters"}
		}
	}
	return nil
}
