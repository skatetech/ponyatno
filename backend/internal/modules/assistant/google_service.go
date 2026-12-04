package assistant

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/platform/db"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
)

// SetGoogle wires the Google client and the token-encryption key.
func (s *Service) SetGoogle(g *Google, tokenKey string) { s.google, s.tokenKey = g, tokenKey }

// WebURL is the SPA base used for OAuth redirects.
func (s *Service) WebURL() string { return s.webURL }

func (s *Service) GoogleAuthURL(ctx context.Context, p *reqctx.Principal) (string, error) {
	return s.googleAuthURL(ctx, p, "")
}

func (s *Service) googleAuthURL(ctx context.Context, p *reqctx.Principal, prefix string) (string, error) {
	if s.google == nil || !s.google.Enabled() {
		return "", apperr.Unavailable("google_not_configured", "GOOGLE_CLIENT_ID/GOOGLE_CLIENT_SECRET не заданы")
	}
	state := prefix + uuid.NewString()
	if _, err := s.repo.CreateState(ctx, state, p.UserID, time.Now().Add(10*time.Minute)); err != nil {
		return "", err
	}
	return s.google.AuthURL(state), nil
}

func (s *Service) telegramGoogleBrowserKey(state string) string {
	mac := hmac.New(sha256.New, []byte(s.tokenKey))
	mac.Write([]byte("telegram-google-browser:" + state))
	return hex.EncodeToString(mac.Sum(nil))
}

// GoogleCallback exchanges the OAuth code and stores the encrypted refresh token.
func (s *Service) GoogleCallback(ctx context.Context, code, state string) (uuid.UUID, error) {
	st, err := s.repo.ConsumeState(ctx, state)
	if err != nil {
		return uuid.Nil, apperr.BadRequest("недействительный или истёкший state")
	}
	tok, err := s.google.Exchange(ctx, code)
	if err != nil {
		return uuid.Nil, apperr.New(http.StatusBadGateway, "google_oauth", "не удалось обменять код Google").WithCause(err)
	}
	if tok.RefreshToken == "" {
		return uuid.Nil, apperr.BadRequest("Google не выдал refresh-токен; подключите аккаунт заново с prompt=consent")
	}
	enc, err := encryptToken(s.tokenKey, tok.RefreshToken)
	if err != nil {
		return uuid.Nil, err
	}
	access := tok.AccessToken
	email := s.google.userinfoEmail(ctx, access)
	if strings.HasPrefix(state, "tg-") || strings.HasPrefix(state, "mini-") {
		if email == "" {
			return uuid.Nil, apperr.BadRequest("Не удалось определить адрес Google")
		}
		return s.repo.SavePendingTelegramGoogle(ctx, st.UserID, email, enc, time.Now().Add(10*time.Minute))
	}
	scopes := strings.Join(googleScopes, " ")
	if _, err := s.repo.UpsertAccount(ctx, st.UserID, email, enc, scopes, "", ""); err != nil {
		return uuid.Nil, err
	}
	s.audit.Record(ctx, audit.Event{Action: "assistant.google.connect", ResourceType: "google_account", ResourceID: st.UserID.String(),
		Metadata: map[string]any{"email": email}})
	return uuid.Nil, nil
}

func (s *Service) accountToken(ctx context.Context, userID uuid.UUID) (string, sqlcgen.GoogleAccount, error) {
	if s.google == nil || !s.google.Enabled() {
		return "", sqlcgen.GoogleAccount{}, apperr.Unavailable("google_not_configured", "Интеграция Google не настроена")
	}
	acc, err := s.repo.GetAccount(ctx, userID)
	if err != nil {
		return "", sqlcgen.GoogleAccount{}, apperr.BadRequest("подключите Google в настройках ассистента")
	}
	refresh, err := decryptToken(s.tokenKey, acc.RefreshTokenEnc)
	if err != nil {
		return "", sqlcgen.GoogleAccount{}, err
	}
	access, err := s.google.accessToken(ctx, refresh)
	if err != nil {
		return "", sqlcgen.GoogleAccount{}, err
	}
	return access, acc, nil
}

// Calendar names may change in Google; refresh metadata without changing saved settings.
// Older tokens can still operate known IDs while the user renews CalendarList consent.
func (s *Service) calendarAccountToken(ctx context.Context, userID uuid.UUID) (string, sqlcgen.GoogleAccount, error) {
	access, account, err := s.accountToken(ctx, userID)
	if err != nil {
		return access, account, err
	}
	items, listErr := s.google.Calendars(ctx, access)
	if listErr != nil {
		return access, account, nil
	}
	selected := connectedCalendars(account)
	seen := map[string]bool{}
	fresh := []GoogleCalendar{}
	for _, saved := range selected {
		id := canonicalCalendarSelection(saved.ID, items)
		for _, c := range items {
			if c.ID == id {
				if normalizeCalendarID(account.WorkCalendarID) == normalizeCalendarID(saved.ID) {
					account.WorkCalendarID = id
				}
				if normalizeCalendarID(account.FamilyCalendarID) == normalizeCalendarID(saved.ID) {
					account.FamilyCalendarID = id
				}
				saved = c
				break
			}
		}
		if !seen[saved.ID] {
			fresh = append(fresh, saved)
			seen[saved.ID] = true
		}
	}
	account.SelectedCalendars, _ = json.Marshal(fresh)
	return access, account, nil
}

func calendarID(acc sqlcgen.GoogleAccount, which string) (string, string, error) {
	// Preserve exact legacy arguments for approvals issued before the migration.
	if which == "work" {
		if acc.WorkCalendarID == "" {
			return "", "", apperr.BadRequest("Выберите рабочий календарь в /settings")
		}
		which = acc.WorkCalendarID
	}
	if which == "family" {
		if acc.FamilyCalendarID == "" {
			return "", "", apperr.BadRequest("Выберите семейный календарь в /settings")
		}
		which = acc.FamilyCalendarID
	}
	if which == "primary" {
		var metadata []GoogleCalendar
		_ = json.Unmarshal(acc.SelectedCalendars, &metadata)
		for _, c := range metadata {
			if c.Primary {
				which = c.ID
				break
			}
		}
	}
	which = normalizeCalendarID(which)
	var matches []GoogleCalendar
	for _, c := range connectedCalendars(acc) {
		if normalizeCalendarID(c.ID) == which || (which == "primary" && c.Primary) {
			return normalizeCalendarID(c.ID), c.Name, nil
		}
		if strings.EqualFold(c.Name, which) {
			matches = append(matches, c)
		}
	}
	if len(matches) == 1 {
		return normalizeCalendarID(matches[0].ID), matches[0].Name, nil
	}
	if len(matches) > 1 {
		return "", "", apperr.BadRequest("Название календаря неоднозначно. Укажите рабочий или семейный календарь")
	}
	return "", "", apperr.BadRequest("Выберите рабочий и семейный календари в /settings")
}

// A pending destructive call must never resolve a mutable calendar name.
func calendarMutationID(acc sqlcgen.GoogleAccount, which string) (string, string, error) {
	if which == "primary" {
		return calendarID(acc, which)
	}
	if (which == "work" && acc.WorkCalendarID != "") || (which == "family" && acc.FamilyCalendarID != "") {
		return calendarID(acc, which)
	}
	for _, c := range connectedCalendars(acc) {
		if normalizeCalendarID(c.ID) == normalizeCalendarID(which) || (which == "primary" && c.Primary) {
			return calendarID(acc, which)
		}
	}
	return "", "", apperr.BadRequest("Для переноса и удаления укажите work или family")
}

func dayBounds(now time.Time, loc *time.Location, rangeStr string) (time.Time, time.Time, error) {
	n := now.In(loc)
	start := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, loc)
	switch rangeStr {
	case "today", "":
		return start, start.AddDate(0, 0, 1), nil
	case "tomorrow":
		return start.AddDate(0, 0, 1), start.AddDate(0, 0, 2), nil
	case "week":
		return start, start.AddDate(0, 0, 7), nil
	default:
		return time.Time{}, time.Time{}, apperr.BadRequest("range must be today, tomorrow or week")
	}
}

type labeledEvent struct {
	CalEvent
	label    string
	calendar string
}

// listEvents merges events from the selected calendars, sorted by time.
func (s *Service) listEvents(ctx context.Context, p *reqctx.Principal, rangeStr, calStr string) ([]labeledEvent, error) {
	access, acc, err := s.calendarAccountToken(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	if (calStr == "" || calStr == "both") && (acc.WorkCalendarID == "" || acc.FamilyCalendarID == "") {
		return nil, apperr.BadRequest("Выберите рабочий и семейный календари в настройках /settings")
	}
	if len(connectedCalendars(acc)) == 0 {
		return nil, apperr.BadRequest("Выберите рабочий и семейный календари в настройках /settings")
	}
	loc := s.location(ctx, p.UserID)
	min, max, err := dayBounds(time.Now(), loc, rangeStr)
	if err != nil {
		return nil, err
	}
	selected := connectedCalendars(acc)
	if calStr != "" && calStr != "all" && calStr != "both" {
		id, label, err := calendarID(acc, calStr)
		if err != nil {
			return nil, err
		}
		selected = []GoogleCalendar{{ID: id, Name: label}}
	}
	var all []labeledEvent
	for _, c := range selected {
		id, label := normalizeCalendarID(c.ID), c.Name
		events, err := s.google.ListEvents(ctx, access, id, min, max, loc)
		if err != nil {
			return nil, err
		}
		for _, e := range events {
			all = append(all, labeledEvent{CalEvent: e, label: label, calendar: id})
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Start.Before(all[j].Start) })
	return all, nil
}

// ListEventsText merges events from the selected calendars, sorted by time.
func (s *Service) ListEventsText(ctx context.Context, p *reqctx.Principal, rangeStr, calStr string) (string, error) {
	return s.listEventsText(ctx, p, rangeStr, calStr, true)
}

func (s *Service) listEventsText(ctx context.Context, p *reqctx.Principal, rangeStr, calStr string, includeIDs bool) (string, error) {
	all, err := s.listEvents(ctx, p, rangeStr, calStr)
	if err != nil {
		return "", err
	}
	if len(all) == 0 {
		return "Нет событий в выбранном периоде.", nil
	}
	loc := s.location(ctx, p.UserID)
	var b strings.Builder
	for _, e := range all {
		when := e.Start.In(loc).Format("02.01 15:04")
		if e.AllDay {
			when = e.Start.In(loc).Format("02.01") + " (весь день)"
		}
		fmt.Fprintf(&b, "%s [%s] %s\n", when, e.label, e.Summary)
		if includeIDs && p.Can(PermWrite) {
			fmt.Fprintf(&b, "  %s | %s\n", e.calendar, e.ID)
		}
	}
	return b.String(), nil
}

func parseEventTime(str string, loc *time.Location) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, str); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04", str, loc); err == nil {
		return t, nil
	}
	return time.Time{}, apperr.BadRequest("время должно быть RFC3339 или YYYY-MM-DD HH:MM")
}

func (s *Service) CreateEventText(ctx context.Context, p *reqctx.Principal, cal, title, startStr, endStr string) (string, error) {
	return s.createEventText(ctx, p, cal, title, startStr, endStr, true)
}

func (s *Service) createEventText(ctx context.Context, p *reqctx.Principal, cal, title, startStr, endStr string, includeID bool) (string, error) {
	access, acc, err := s.calendarAccountToken(ctx, p.UserID)
	if err != nil {
		return "", err
	}
	id, label, err := calendarID(acc, cal)
	if err != nil {
		return "", err
	}
	loc := s.location(ctx, p.UserID)
	start, err := parseEventTime(startStr, loc)
	if err != nil {
		return "", err
	}
	end := start.Add(time.Hour)
	if endStr != "" {
		if end, err = parseEventTime(endStr, loc); err != nil {
			return "", err
		}
	}
	e, err := s.google.CreateEvent(ctx, access, id, title, start, end, "")
	if err != nil {
		return "", err
	}
	s.audit.Record(ctx, audit.Event{Action: "assistant.calendar.create", ResourceType: "calendar_event", ResourceID: e.ID,
		Metadata: map[string]any{"calendar": label}})
	result := fmt.Sprintf("Создано [%s]: %s, %s", label, title, start.In(loc).Format("02.01 15:04"))
	if includeID {
		result += fmt.Sprintf(" (id %s)", e.ID)
	}
	return result, nil
}

func (s *Service) RescheduleEventText(ctx context.Context, p *reqctx.Principal, cal, eventID, startStr, endStr string) (string, error) {
	access, acc, err := s.calendarAccountToken(ctx, p.UserID)
	if err != nil {
		return "", err
	}
	id, _, err := calendarMutationID(acc, cal)
	if err != nil {
		return "", err
	}
	loc := s.location(ctx, p.UserID)
	start, err := parseEventTime(startStr, loc)
	if err != nil {
		return "", err
	}
	end := start.Add(time.Hour)
	if endStr != "" {
		if end, err = parseEventTime(endStr, loc); err != nil {
			return "", err
		}
	}
	if err := s.google.PatchEvent(ctx, access, id, eventID, start, end); err != nil {
		return "", err
	}
	s.audit.Record(ctx, audit.Event{Action: "assistant.calendar.reschedule", ResourceType: "calendar_event", ResourceID: eventID})
	return fmt.Sprintf("Событие перенесено на %s.", start.In(loc).Format("02.01 15:04")), nil
}

func (s *Service) CancelEventText(ctx context.Context, p *reqctx.Principal, cal, eventID string) (string, error) {
	access, acc, err := s.calendarAccountToken(ctx, p.UserID)
	if err != nil {
		return "", err
	}
	id, _, err := calendarMutationID(acc, cal)
	if err != nil {
		return "", err
	}
	if err := s.google.DeleteEvent(ctx, access, id, eventID); err != nil {
		return "", err
	}
	s.audit.Record(ctx, audit.Event{Action: "assistant.calendar.cancel", ResourceType: "calendar_event", ResourceID: eventID})
	return "Событие отменено.", nil
}

func (s *Service) UnreadMailText(ctx context.Context, p *reqctx.Principal, max int, query string) (string, error) {
	if max <= 0 || max > 10 {
		max = 5
	}
	var mails []MailMeta
	account, err := s.repo.GetIMAP(ctx, p.UserID)
	switch {
	case err == nil:
		mails, err = s.unreadMail(ctx, account, max, query)
	case db.IsNoRows(err):
		var access string
		access, _, err = s.accountToken(ctx, p.UserID)
		if err == nil {
			mails, err = s.google.Unread(ctx, access, max, query)
		}
	}
	if err != nil {
		return "", err
	}
	if len(mails) == 0 {
		return "Непрочитанных писем нет.", nil
	}
	var b strings.Builder
	b.WriteString("Непрочитанные письма:\n")
	for _, m := range mails {
		fmt.Fprintf(&b, "• От: %s | Тема: %s | %s\n  %s\n", m.From, m.Subject, m.Date, m.Snippet)
	}
	return b.String(), nil
}

func (s *Service) TelegramCalendarAction(ctx context.Context, link sqlcgen.TelegramLink, action, input string) (string, error) {
	ctx, p, err := s.principalFor(ctx, link)
	if err != nil {
		return "", err
	}
	if !p.Can(PermWrite) {
		return "", apperr.New(http.StatusForbidden, "forbidden", "Нет права изменять календарь")
	}
	fields := strings.Split(input, "|")
	for i := range fields {
		fields[i] = strings.TrimSpace(fields[i])
	}
	if action != "/newevent" {
		return "", apperr.BadRequest("Перенос и удаление события требуют подтверждения кнопкой")
	}

	if len(fields) < 3 || len(fields) > 4 || fields[1] == "" {
		return "", apperr.BadRequest("Формат: " + action + " ID календаря | название или код события | ГГГГ-ММ-ДД ЧЧ:ММ | конец (необязательно)")
	}
	end := ""
	if len(fields) == 4 {
		end = fields[3]
	}
	return s.createEventText(ctx, p, fields[0], fields[1], fields[2], end, false)
}

func (s *Service) confirmTelegramGoogle(ctx context.Context, p *reqctx.Principal, confirmationID uuid.UUID) error {
	if s.google == nil || !s.google.Enabled() {
		return apperr.Unavailable("google_not_configured", "Интеграция Google не настроена")
	}
	err := s.repo.ConfirmTelegramGoogle(ctx, p.UserID, confirmationID, strings.Join(googleScopes, " "), "", "")
	if err != nil {
		return err
	}
	s.audit.Record(ctx, audit.Event{Action: "assistant.google.connect", ResourceType: "google_account", ResourceID: p.UserID.String()})
	return nil
}

// CompleteMiniAppGoogle binds the browser return to the same private Telegram account.
func (s *Service) CompleteMiniAppGoogle(ctx context.Context, tgID int64, confirmationID uuid.UUID) error {
	link, err := s.GetLink(ctx, tgID)
	if err != nil {
		return err
	}
	ctx, p, err := s.principalFor(ctx, link)
	if err != nil {
		return err
	}
	if !p.Can(PermWrite) {
		return apperr.New(403, "forbidden", "Нет права подключить Google")
	}
	return s.confirmTelegramGoogle(ctx, p, confirmationID)
}
