package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/modules/permissions"
	"boilerplate/internal/shared/apperr"
)

// TelegramLoginData is the payload from the Telegram Login Widget.
type TelegramLoginData struct {
	ID        int64  `json:"id"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
	PhotoURL  string `json:"photo_url"`
	AuthDate  int64  `json:"auth_date"`
	Hash      string `json:"hash"`
}

// TelegramStore maps Telegram identities to app users (implemented in wiring).
type TelegramStore interface {
	UserIDByTelegram(ctx context.Context, tgID int64) (uuid.UUID, error)
	LinkTelegram(ctx context.Context, tgID int64, userID uuid.UUID) error
}

// VerifyTelegramLogin checks the Login Widget signature:
// secret = SHA256(bot_token), hash = HMAC-SHA256(data_check_string, secret).
func VerifyTelegramLogin(d TelegramLoginData, botToken string) error {
	if botToken == "" {
		return apperr.Unavailable("telegram_login_disabled", "TELEGRAM_BOT_TOKEN is not set")
	}
	if d.ID == 0 || d.Hash == "" {
		return apperr.BadRequest("invalid telegram login data")
	}
	if time.Since(time.Unix(d.AuthDate, 0)) > 24*time.Hour {
		return apperr.Unauthorized("telegram login data is stale")
	}
	fields := map[string]string{
		"id":         fmt.Sprintf("%d", d.ID),
		"first_name": d.FirstName,
		"username":   d.Username,
		"photo_url":  d.PhotoURL,
		"auth_date":  fmt.Sprintf("%d", d.AuthDate),
	}
	var keys []string
	for k, v := range fields {
		if v != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	pairs := make([]string, len(keys))
	for i, k := range keys {
		pairs[i] = k + "=" + fields[k]
	}
	secret := sha256.Sum256([]byte(botToken))
	mac := hmac.New(sha256.New, secret[:])
	mac.Write([]byte(strings.Join(pairs, "\n")))
	expected := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(d.Hash)) {
		return apperr.Unauthorized("telegram login signature mismatch")
	}
	return nil
}

// VerifyTelegramMiniApp authenticates raw initData using Telegram's WebAppData HMAC.
func VerifyTelegramMiniApp(raw, botToken string, now time.Time) (TelegramLoginData, error) {
	return verifyTelegramMiniApp(raw, botToken, now, true)
}

func verifyTelegramMiniApp(raw, botToken string, now time.Time, checkAge bool) (TelegramLoginData, error) {
	var user TelegramLoginData
	if botToken == "" {
		return user, apperr.Unavailable("telegram_login_disabled", "Telegram login is not configured")
	}
	values, err := url.ParseQuery(raw)
	if err != nil || len(raw) > 8192 {
		return user, apperr.BadRequest("invalid Telegram Mini App data")
	}
	var pairs []string
	for key, values := range values {
		if len(values) != 1 {
			return user, apperr.BadRequest("duplicate Telegram Mini App field")
		}
		if key != "hash" {
			pairs = append(pairs, key+"="+values[0])
		}
	}
	sort.Strings(pairs)
	keyMAC := hmac.New(sha256.New, []byte("WebAppData"))
	keyMAC.Write([]byte(botToken))
	dataMAC := hmac.New(sha256.New, keyMAC.Sum(nil))
	dataMAC.Write([]byte(strings.Join(pairs, "\n")))
	hash, err := hex.DecodeString(values.Get("hash"))
	if err != nil || !hmac.Equal(hash, dataMAC.Sum(nil)) {
		return user, apperr.Unauthorized("Telegram Mini App signature mismatch")
	}
	stamp, err := strconv.ParseInt(values.Get("auth_date"), 10, 64)
	age := now.Sub(time.Unix(stamp, 0))
	if err != nil || (checkAge && (age > 10*time.Minute || age < -30*time.Second)) {
		return user, apperr.New(http.StatusUnauthorized, "telegram_init_expired", "Данные запуска Telegram истекли")
	}
	if err := json.Unmarshal([]byte(values.Get("user")), &user); err != nil || user.ID <= 0 {
		return user, apperr.BadRequest("invalid Telegram Mini App user")
	}
	return user, nil
}

// TelegramLogin authenticates a Telegram user, creating/linking the app user on
// first login, and issues a session. Admin role is granted to configured ids.
func (s *Service) TelegramLogin(ctx context.Context, d TelegramLoginData, botToken string, adminIDs []int64, store TelegramStore) (*Session, error) {
	if err := VerifyTelegramLogin(d, botToken); err != nil {
		return nil, err
	}
	return s.telegramSession(ctx, d, adminIDs, store)
}

func (s *Service) TelegramMiniAppLogin(ctx context.Context, raw, botToken string, adminIDs []int64, store TelegramStore) (*Session, error) {
	data, err := VerifyTelegramMiniApp(raw, botToken, time.Now())
	if err != nil {
		return nil, err
	}
	return s.telegramSession(ctx, data, adminIDs, store)
}

func (s *Service) telegramSession(ctx context.Context, d TelegramLoginData, adminIDs []int64, store TelegramStore) (*Session, error) {
	var user User
	uid, err := store.UserIDByTelegram(ctx, d.ID)
	switch {
	case err == nil:
		if user, err = s.repo.GetUserByID(ctx, uid); err != nil {
			return nil, err
		}
	case apperr.Is(err, "not_found"):
		name := d.FirstName
		if d.Username != "" {
			name = d.Username
		}
		email := fmt.Sprintf("tg-%d@telegram.local", d.ID)
		hash, herr := s.hasher.Hash(uuid.NewString()) // random, unusable password
		if herr != nil {
			return nil, herr
		}
		if user, err = s.repo.CreateUser(ctx, email, hash, name); err != nil {
			return nil, err
		}
		role := permissions.RoleUser
		for _, id := range adminIDs {
			if id == d.ID {
				role = permissions.RoleAdmin
			}
		}
		if err = s.access.AssignRole(ctx, user.ID, role); err != nil {
			return nil, err
		}
		if role != permissions.RoleUser {
			_ = s.access.AssignRole(ctx, user.ID, permissions.RoleUser)
		}
		if err = store.LinkTelegram(ctx, d.ID, user.ID); err != nil {
			return nil, err
		}
	default:
		return nil, err
	}
	if !user.IsActive {
		return nil, apperr.New(http.StatusForbidden, "account_disabled", "this account is disabled")
	}
	sess, err := s.newSession(ctx, user, uuid.New())
	if err != nil {
		return nil, err
	}
	s.audit.Record(ctx, audit.Event{Action: "auth.telegram_login", ResourceType: "user", ResourceID: user.ID.String(),
		ActorID: &user.ID, ActorEmail: user.Email})
	return sess, nil
}
