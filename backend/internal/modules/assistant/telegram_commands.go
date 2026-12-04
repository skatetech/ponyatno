package assistant

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/apperr"
)

func (s *Service) TelegramScreen(ctx context.Context, link sqlcgen.TelegramLink, kind string) (string, error) {
	ctx, p, err := s.principalFor(ctx, link)
	if err != nil {
		return "", err
	}
	if !p.Can(PermRead) {
		return "", apperr.New(403, "forbidden", "Нет доступа к ассистенту")
	}
	switch kind {
	case "events":
		return s.listEventsText(ctx, p, "today", "both", false)
	case "mail":
		return s.UnreadMailText(ctx, p, 10, "")
	case ListTodo, ListShopping:
		items, err := s.ListItems(ctx, p, kind, true)
		return formatItems(kind, items, false), err
	case "alarms":
		alarms, err := s.repo.ListAlarmsByOwner(ctx, p.UserID)
		if err != nil {
			return "", err
		}
		if len(alarms) == 0 {
			return "Будильников нет.", nil
		}
		loc := s.location(ctx, p.UserID)
		var lines []string
		for _, alarm := range alarms {
			lines = append(lines, alarm.FireAt.In(loc).Format("02.01 15:04")+" · "+alarm.Message)
		}
		return strings.Join(lines, "\n"), nil
	case "admin":
		if !p.Can(PermReadAny) {
			return "", apperr.New(403, "forbidden", "Нет доступа к сводке")
		}
		stats, err := s.AdminStats(ctx)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Пользователи: %d · Telegram: %d\nПозиции списков: %d · Будильники: %d\nLLM-вызовы: %d · Стоимость: $%.4f", stats.UsersTotal, stats.TelegramLinked, stats.ListsTotal, stats.AlarmsScheduled, stats.TracesTotal, stats.CostUsdTotal), nil
	}
	return "", apperr.BadRequest("Неизвестная команда")
}

func (s *Service) AddTelegramItem(ctx context.Context, link sqlcgen.TelegramLink, updateID int64, list, title string) (bool, error) {
	ctx, p, err := s.principalFor(ctx, link)
	if err != nil {
		return false, err
	}
	if !p.Can(PermWrite) {
		return false, apperr.New(403, "forbidden", "Нет права изменять список")
	}
	req := CreateItemRequest{List: list, Title: title}
	if errs := req.Validate(); len(errs) != 0 {
		return false, apperr.Validation(errs)
	}
	item, created, err := s.repo.CreateItemForTelegramUpdate(ctx, updateID, p.UserID, req.List, req.Title)
	if err == nil && created {
		s.auditListAddition(ctx, item)
	}
	return created, err
}

func (s *Service) RenameTelegramItem(ctx context.Context, link sqlcgen.TelegramLink, id uuid.UUID, title string) error {
	ctx, p, err := s.principalFor(ctx, link)
	if err != nil {
		return err
	}
	if !p.Can(PermWrite) {
		return apperr.New(403, "forbidden", "Нет права изменять список")
	}
	req := UpdateItemRequest{Title: &title}
	if errs := req.Validate(); len(errs) != 0 {
		return apperr.Validation(errs)
	}
	_, err = s.UpdateItem(ctx, p, id, req)
	return err
}

func (s *Service) AddTelegramAlarm(ctx context.Context, link sqlcgen.TelegramLink, when, message string) error {
	ctx, p, err := s.principalFor(ctx, link)
	if err != nil {
		return err
	}
	if !p.Can(PermWrite) {
		return apperr.New(403, "forbidden", "Нет права создавать будильники")
	}
	_, err = s.SetAlarm(ctx, p, SetAlarmRequest{Time: when, Label: message})
	return err
}

func (s *Service) SearchTelegramMail(ctx context.Context, link sqlcgen.TelegramLink, query string) (string, error) {
	ctx, p, err := s.principalFor(ctx, link)
	if err != nil {
		return "", err
	}
	if !p.Can(PermRead) {
		return "", apperr.New(403, "forbidden", "Нет доступа к почте")
	}
	return s.UnreadMailText(ctx, p, 10, query)
}
