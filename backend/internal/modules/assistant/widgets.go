package assistant

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
)

//go:embed widgets/card.html
var widgetHTML string

type WidgetQuery struct {
	FromID    int64
	ChatID    int64
	MessageID int64
	Data      string
}

const (
	widgetMenu     = "menu"
	widgetSettings = "settings"
	widgetEvents   = "events"
	widgetAlarms   = "alarms"
	widgetMail     = "mail"
	widgetAdmin    = "admin"
	widgetPageSize = 3
)

type widgetButton [2]string

type widgetRow struct {
	Text    string         `json:"text"`
	Buttons []widgetButton `json:"buttons,omitempty"`
}

type widgetCard struct {
	Title   string         `json:"title"`
	Hint    string         `json:"hint,omitempty"`
	Rows    []widgetRow    `json:"rows,omitempty"`
	Buttons []widgetButton `json:"buttons,omitempty"`
}

func widgetPage(card widgetCard, rows []widgetRow, page int, filter string) widgetCard {
	page = min(page, max(0, (len(rows)-1)/widgetPageSize))
	first := page * widgetPageSize
	last := min(first+widgetPageSize, len(rows))
	card.Rows = rows[first:last]
	if first > 0 {
		card.Buttons = append(card.Buttons, widgetButton{"Назад", fmt.Sprintf("page:%s:%d", filter, page-1)})
	}
	if last < len(rows) {
		card.Buttons = append(card.Buttons, widgetButton{"Дальше", fmt.Sprintf("page:%s:%d", filter, page+1)})
	}
	if len(rows) == 0 && card.Hint == "" {
		card.Hint = "Пока пусто"
	}
	return card
}

func (c widgetCard) data() (string, error) {
	var payload strings.Builder
	encoder := json.NewEncoder(&payload)
	encoder.SetEscapeHTML(false)
	for {
		payload.Reset()
		if err := encoder.Encode(c); err != nil {
			return "", err
		}
		if payload.Len()-1 <= 1024 {
			return strings.TrimSuffix(payload.String(), "\n"), nil
		}
		longest := -1
		for i, row := range c.Rows {
			if len(row.Text) > 8 && (longest == -1 || len(row.Text) > len(c.Rows[longest].Text)) {
				longest = i
			}
		}
		if longest == -1 {
			return "", fmt.Errorf("telegram widget state exceeds 1024 bytes")
		}
		text := []rune(c.Rows[longest].Text)
		c.Rows[longest].Text = string(text[:len(text)/2]) + "…"
	}
}

func (s *Service) buildWidget(ctx context.Context, p *reqctx.Principal, kind, filter string, page int) (widgetCard, error) {
	if !p.Can(PermRead) {
		return widgetCard{}, apperr.New(403, "forbidden", "Нет доступа к ассистенту")
	}
	var card widgetCard
	var rows []widgetRow
	switch kind {
	case widgetMenu:
		card = widgetCard{Title: "Ассистент", Buttons: []widgetButton{
			{"Покупки", "open:shopping"}, {"Дела", "open:todo"}, {"Календарь", "open:events"},
			{"Почта", "open:mail"}, {"Будильники", "open:alarms"}, {"Настройки", "open:settings"},
			{"Приложение", "open:app"},
		}}
		if p.Can(PermReadAny) {
			card.Buttons = append(card.Buttons, widgetButton{"Сводка", "open:admin"})
		}
		return card, nil
	case widgetSettings:
		status := s.Status(ctx, p)
		card.Title = "Настройки"
		card.Rows = []widgetRow{{Text: "Telegram привязан"}}
		if status.GoogleConnected {
			card.Rows = append(card.Rows, widgetRow{Text: "Google подключён: " + status.GoogleEmail})
		} else {
			card.Rows = append(card.Rows, widgetRow{Text: "Google не подключён"})
		}
		if status.STTEnabled {
			card.Rows = append(card.Rows, widgetRow{Text: "Распознавание речи включено"})
		} else {
			card.Rows = append(card.Rows, widgetRow{Text: "Распознавание речи выключено"})
		}
		if p.Can(PermWrite) {
			card.Buttons = []widgetButton{{"Подключить Google", "google:"}}
			if email, id, err := s.repo.PendingTelegramGoogle(ctx, p.UserID); err == nil {
				card.Rows = append(card.Rows, widgetRow{Text: "Подтвердите подключение: " + email})
				card.Buttons = append(card.Buttons, widgetButton{"Подтвердить Google", "confirm_google:" + id.String()})
			} else if !apperr.Is(err, "not_found") {
				return widgetCard{}, err
			}
		}
		return card, nil
	case widgetAdmin:
		if !p.Can(PermReadAny) {
			return card, apperr.New(403, "forbidden", "Нет доступа к сводке")
		}
		stats, err := s.AdminStats(ctx)
		if err != nil {
			return card, err
		}
		return widgetCard{Title: "Сводка ассистента", Rows: []widgetRow{
			{Text: fmt.Sprintf("Пользователи: %d · Telegram: %d", stats.UsersTotal, stats.TelegramLinked)},
			{Text: fmt.Sprintf("Позиции списков: %d · Будильники: %d", stats.ListsTotal, stats.AlarmsScheduled)},
			{Text: fmt.Sprintf("LLM-вызовы: %d · Стоимость: $%.4f", stats.TracesTotal, stats.CostUsdTotal)},
		}}, nil
	case ListShopping, ListTodo:
		card.Title = ListTitle(kind)
		if p.Can(PermWrite) {
			command := "/buy"
			if kind == ListTodo {
				command = "/task"
			}
			card.Hint = "Добавить: " + command + " название"
		}
		items, err := s.ListItems(ctx, p, kind, true)
		if err != nil {
			return card, err
		}
		for _, item := range items {
			row := widgetRow{Text: mark(item.Done) + " " + item.Title}
			if p.Can(PermWrite) {
				toggle := widgetButton{"Готово", "done:" + item.ID.String()}
				if item.Done {
					toggle = widgetButton{"Вернуть", "undo:" + item.ID.String()}
				}
				row.Buttons = []widgetButton{toggle, {"Удалить", "del:" + item.ID.String()}, {"Код для переименования", "copy:/rename " + item.ID.String()}}
			}
			rows = append(rows, row)
		}
	case widgetEvents:
		card.Title = "Планы на сегодня"
		if filter != "work" && filter != "family" {
			filter = "both"
		}
		card.Buttons = []widgetButton{{"Все", "page:both:0"}, {"Рабочий", "page:work:0"}, {"Семейный", "page:family:0"}}
		events, err := s.listEvents(ctx, p, "today", filter)
		if err != nil {
			return card, err
		}
		loc := s.location(ctx, p.UserID)
		for _, event := range events {
			when := "весь день"
			if !event.AllDay {
				when = event.Start.In(loc).Format("15:04")
			}
			row := widgetRow{Text: when + " · " + event.label + " · " + event.Summary}
			if p.Can(PermWrite) && len(event.ID) <= 230 {
				row.Buttons = []widgetButton{{"Код события", "copy:" + event.calendar + " | " + event.ID}}
			}
			rows = append(rows, row)
		}
	case widgetAlarms:
		card.Title = "Будильники"
		alarms, err := s.repo.ListAlarmsByOwner(ctx, p.UserID)
		if err != nil {
			return card, err
		}
		loc := s.location(ctx, p.UserID)
		for _, alarm := range alarms {
			row := widgetRow{Text: alarm.FireAt.In(loc).Format("02.01 15:04") + " · " + alarm.Message}
			if p.Can(PermWrite) {
				row.Buttons = []widgetButton{{"Отменить", "cancel:" + alarm.ID.String()}}
			}
			rows = append(rows, row)
		}
	case widgetMail:
		card.Title = "Непрочитанные письма"
		access, _, err := s.accountToken(ctx, p.UserID)
		if err != nil {
			return card, err
		}
		mails, err := s.google.Unread(ctx, access, 30, "")
		if err != nil {
			return card, err
		}
		for _, mail := range mails {
			rows = append(rows, widgetRow{Text: mail.From + " · " + mail.Subject})
		}
	default:
		return card, apperr.BadRequest("Неизвестный раздел")
	}
	card.Buttons = append(card.Buttons, widgetButton{"Обновить", fmt.Sprintf("page:%s:%d", filter, page)})
	return widgetPage(card, rows, page, filter), nil
}

// SendWidget presents a private assistant screen and records which actions the message can request.
func (s *Service) SendWidget(ctx context.Context, link sqlcgen.TelegramLink, kind string) error {
	ctx, p, err := s.principalFor(ctx, link)
	if err != nil {
		return err
	}
	card, err := s.buildWidget(ctx, p, kind, "", 0)
	if err != nil {
		return err
	}
	data, err := card.data()
	if err != nil {
		return err
	}
	messageID, err := s.sender.SendWidget(ctx, link.ChatID, widgetHTML, card.Title, data, true)
	if apperr.Is(err, "telegram_error") {
		text := []string{card.Title, card.Hint}
		for _, row := range card.Rows {
			text = append(text, row.Text)
		}
		if kind == widgetMenu || kind == widgetSettings {
			text = append(text, "/list · /todo · /today · /mail · /alarms · /app")
		}
		return s.sender.SendMessage(ctx, link.ChatID, strings.TrimSpace(strings.Join(text, "\n")))
	}
	if err != nil {
		return err
	}
	return s.repo.SaveWidgetMessage(ctx, link.ChatID, messageID, link.ID, kind)
}

func (s *Service) ApplyWidgetQuery(ctx context.Context, q WidgetQuery) error {
	link, err := s.GetLink(ctx, q.FromID)
	if err != nil {
		return err
	}
	if link.ChatID != q.ChatID || q.ChatID != q.FromID {
		return apperr.BadRequest("Действие доступно только в личном чате")
	}
	kind, err := s.repo.WidgetKind(ctx, q.ChatID, q.MessageID, link.ID)
	if apperr.Is(err, "not_found") {
		return apperr.BadRequest("Откройте новую карточку через /start")
	}
	if err != nil {
		return err
	}
	ctx, p, err := s.principalFor(ctx, link)
	if err != nil {
		return err
	}
	if !p.Can(PermRead) {
		return apperr.New(403, "forbidden", "Нет доступа к ассистенту")
	}
	action, arg, ok := strings.Cut(q.Data, ":")
	if !ok || len(q.Data) > 64 {
		return apperr.BadRequest("Неизвестное действие")
	}

	filter := ""
	page := 0
	switch action {
	case "open":
		if kind != widgetMenu || arg == widgetMenu {
			return apperr.BadRequest("Действие доступно из меню")
		}
		if arg == "app" {
			return s.sender.SendWebApp(ctx, link.ChatID, s.webURL+"/mini-app/assistant")
		}
		return s.SendWidget(ctx, link, arg)
	case "google":
		if kind != widgetSettings || !p.Can(PermWrite) {
			return apperr.New(403, "forbidden", "Нет права подключить Google")
		}
		url, err := s.TelegramGoogleURL(ctx, p)
		if err != nil {
			return err
		}
		return s.sender.SendMessage(ctx, link.ChatID, "Подключите Google по ссылке:\n"+url)
	case "confirm_google":
		if kind != widgetSettings || !p.Can(PermWrite) {
			return apperr.New(403, "forbidden", "Нет права подключить Google")
		}
		id, err := uuid.Parse(arg)
		if err != nil {
			return apperr.BadRequest("Откройте свежую карточку настроек")
		}
		if err := s.confirmTelegramGoogle(ctx, p, id); err != nil {
			return err
		}
	case "page":
		filter, arg, ok = strings.Cut(arg, ":")
		page, err = strconv.Atoi(arg)
		if !ok || err != nil || page < 0 {
			return apperr.BadRequest("Недействительная страница")
		}
	case "done", "undo", "del", "cancel":
		id, err := uuid.Parse(arg)
		if err != nil {
			return apperr.BadRequest("Недействительный идентификатор")
		}
		if !p.Can(PermWrite) {
			return apperr.New(403, "forbidden", "Нет права изменять данные")
		}
		if action == "cancel" && kind == widgetAlarms {
			if err := s.CancelAlarm(ctx, p, id); err != nil {
				return err
			}
		} else if action != "cancel" && lists[kind] {
			item, err := s.loadItem(ctx, p, id, PermWrite)
			if err != nil {
				return err
			}
			if item.OwnerID != p.UserID || item.List != kind {
				return apperr.NotFound("list item")
			}
			if action == "del" {
				if err := s.DeleteItem(ctx, p, id); err != nil {
					return err
				}
			} else if done := action == "done"; item.Done != done {
				if _, err := s.UpdateItem(ctx, p, id, UpdateItemRequest{Done: &done}); err != nil {
					return err
				}
			}
		} else {
			return apperr.BadRequest("Действие недоступно в этой карточке")
		}
	default:
		return apperr.BadRequest("Неизвестное действие")
	}
	card, err := s.buildWidget(ctx, p, kind, filter, page)
	if err != nil {
		return err
	}
	data, err := card.data()
	if err != nil {
		return err
	}
	return s.sender.EditMessageWidgetData(ctx, q.ChatID, q.MessageID, data)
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
