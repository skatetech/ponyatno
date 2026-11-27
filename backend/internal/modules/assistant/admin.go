package assistant

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/platform/httpx"
)

// AdminUser is a user row for the assistant admin panel.
type AdminUser struct {
	ID             uuid.UUID `json:"id"`
	Email          string    `json:"email"`
	Name           string    `json:"name"`
	TelegramUserID *int64    `json:"telegram_user_id"`
	ChatID         *int64    `json:"chat_id"`
	ListCount      int64     `json:"list_count"`
	AlarmCount     int64     `json:"alarm_count"`
	CreatedAt      time.Time `json:"created_at"`
}

// AdminStats are bot-wide metrics for the admin panel.
type AdminStats struct {
	UsersTotal      int64   `json:"users_total"`
	TelegramLinked  int64   `json:"telegram_linked"`
	ListsTotal      int64   `json:"lists_total"`
	AlarmsScheduled int64   `json:"alarms_scheduled"`
	TracesTotal     int64   `json:"traces_total"`
	CostUsdTotal    float64 `json:"cost_usd_total"`
}

func (s *Service) AdminUsers(ctx context.Context) ([]AdminUser, error) {
	rows, err := s.repo.AdminUsers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]AdminUser, len(rows))
	for i, r := range rows {
		out[i] = AdminUser{ID: r.ID, Email: r.Email, Name: r.Name, TelegramUserID: r.TelegramUserID,
			ChatID: r.ChatID, ListCount: r.ListCount, AlarmCount: r.AlarmCount, CreatedAt: r.CreatedAt}
	}
	return out, nil
}

func (s *Service) AdminStats(ctx context.Context) (AdminStats, error) {
	r, err := s.repo.AdminStats(ctx)
	if err != nil {
		return AdminStats{}, err
	}
	return AdminStats{UsersTotal: r.UsersTotal, TelegramLinked: r.TelegramLinked, ListsTotal: r.ListsTotal,
		AlarmsScheduled: r.AlarmsScheduled, TracesTotal: r.TracesTotal, CostUsdTotal: r.CostUsdTotal}, nil
}

func (h *Handler) adminUsers(w http.ResponseWriter, r *http.Request) error {
	if _, err := httpx.Principal(r); err != nil {
		return err
	}
	users, err := h.svc.AdminUsers(r.Context())
	if err != nil {
		return err
	}
	if users == nil {
		users = []AdminUser{}
	}
	httpx.JSON(w, http.StatusOK, users)
	return nil
}

func (h *Handler) adminStats(w http.ResponseWriter, r *http.Request) error {
	if _, err := httpx.Principal(r); err != nil {
		return err
	}
	st, err := h.svc.AdminStats(r.Context())
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, st)
	return nil
}
