// Package auth implements registration, login and refresh-token rotation.
package auth

import (
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

type RegisterRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Name     string `json:"name"`
}

// ValidEmail reports whether s is a plain address like a@b.c.
func ValidEmail(s string) bool {
	if len(s) > 254 {
		return false
	}
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && strings.Contains(s[strings.LastIndex(s, "@")+1:], ".")
}

// ValidatePassword returns a message when the password is unacceptable.
func ValidatePassword(p string) string {
	n := utf8.RuneCountInString(p)
	switch {
	case n < 8:
		return "must be at least 8 characters"
	case len(p) > 128:
		return "must be at most 128 bytes"
	}
	return ""
}

func (r *RegisterRequest) Validate() map[string]string {
	errs := map[string]string{}
	r.Email = strings.ToLower(strings.TrimSpace(r.Email))
	r.Name = strings.TrimSpace(r.Name)
	if !ValidEmail(r.Email) {
		errs["email"] = "must be a valid email address"
	}
	if msg := ValidatePassword(r.Password); msg != "" {
		errs["password"] = msg
	}
	if utf8.RuneCountInString(r.Name) > 100 {
		errs["name"] = "must be at most 100 characters"
	}
	return errs
}

type LoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (r *LoginRequest) Validate() map[string]string {
	errs := map[string]string{}
	r.Email = strings.ToLower(strings.TrimSpace(r.Email))
	if r.Email == "" {
		errs["email"] = "is required"
	}
	if r.Password == "" {
		errs["password"] = "is required"
	}
	return errs
}

type User struct {
	ID           uuid.UUID `json:"id"`
	Email        string    `json:"email"`
	Name         string    `json:"name"`
	IsActive     bool      `json:"is_active"`
	CreatedAt    time.Time `json:"created_at"`
	PasswordHash string    `json:"-"`
}

// Me is the current user with roles and effective permissions.
type Me struct {
	User
	Roles       []string `json:"roles"`
	Permissions []string `json:"permissions"`
}

type TokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
	User        Me     `json:"user"`
}

// Session is the result of a successful login/refresh; Refresh goes into the cookie only.
type Session struct {
	Response       TokenResponse
	Refresh        string
	RefreshExpires time.Time
}

type RefreshToken struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	FamilyID  uuid.UUID
	ExpiresAt time.Time
	UsedAt    *time.Time
	RevokedAt *time.Time
}
