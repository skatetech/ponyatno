package assistant

import (
	"boilerplate/internal/platform/db/sqlcgen"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/platform/httpx"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
)

type GoogleCalendar struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Primary     bool   `json:"primary"`
	AccessRole  string `json:"access_role"`
}
type CalendarSettings struct {
	Items            []GoogleCalendar `json:"items"`
	WorkCalendarID   string           `json:"work_calendar_id"`
	FamilyCalendarID string           `json:"family_calendar_id"`
}
type SetCalendarsRequest struct {
	WorkCalendarID   string `json:"work_calendar_id"`
	FamilyCalendarID string `json:"family_calendar_id"`
}

func (r *SetCalendarsRequest) Validate() map[string]string {
	r.WorkCalendarID = strings.TrimSpace(r.WorkCalendarID)
	r.FamilyCalendarID = strings.TrimSpace(r.FamilyCalendarID)
	errs := map[string]string{}
	if r.WorkCalendarID == "" || utf8.RuneCountInString(r.WorkCalendarID) > 1024 {
		errs["work_calendar_id"] = "Выберите рабочий календарь"
	}
	if r.FamilyCalendarID == "" || utf8.RuneCountInString(r.FamilyCalendarID) > 1024 {
		errs["family_calendar_id"] = "Выберите семейный календарь"
	}
	if r.WorkCalendarID != "" && r.WorkCalendarID == r.FamilyCalendarID {
		errs["family_calendar_id"] = "Выберите два разных календаря"
	}
	return errs
}

// Legacy columns remain readable for existing integrations and pending approvals.
func connectedCalendars(acc sqlcgen.GoogleAccount) []GoogleCalendar {
	out := []GoogleCalendar{}
	_ = json.Unmarshal(acc.SelectedCalendars, &out)
	if acc.WorkCalendarID == "" && acc.FamilyCalendarID == "" {
		return out
	}
	out = []GoogleCalendar{}
	seen := map[string]bool{}
	for _, c := range []GoogleCalendar{{ID: acc.WorkCalendarID, Name: "Работа"}, {ID: acc.FamilyCalendarID, Name: "Семья"}} {
		c.ID = normalizeCalendarID(c.ID)
		if c.ID != "" && !seen[c.ID] {
			out = append(out, c)
			seen[c.ID] = true
		}
	}
	return out
}

// Only writable calendars are offered, since the assistant also creates events.
// IDs come from this user's live CalendarList, never from another user's config.
func (g *Google) Calendars(ctx context.Context, access string) ([]GoogleCalendar, error) {
	out := []GoogleCalendar{}
	seen := map[string]bool{}
	tokens := map[string]bool{}
	page := ""
	for {
		q := url.Values{"maxResults": {"250"}, "showHidden": {"true"}, "minAccessRole": {"writer"}, "fields": {"items(id,summary,summaryOverride,description,primary,accessRole,deleted),nextPageToken"}}
		if page != "" {
			q.Set("pageToken", page)
		}
		var response struct {
			Items []struct {
				ID          string `json:"id"`
				Summary     string `json:"summary"`
				Description string `json:"description"`
				Override    string `json:"summaryOverride"`
				Primary     bool   `json:"primary"`
				Role        string `json:"accessRole"`
				Deleted     bool   `json:"deleted"`
			} `json:"items"`
			Next string `json:"nextPageToken"`
		}
		if err := g.do(ctx, http.MethodGet, g.CalendarBase+"/users/me/calendarList?"+q.Encode(), access, nil, &response); err != nil {
			if details, ok := apperr.From(err).Details.(map[string]int); ok && details["upstream_status"] == http.StatusForbidden {
				return nil, apperr.Unavailable("google_calendar_reconnect", "Google не разрешил получить список календарей. Подключите Google заново и разрешите просмотр списка календарей.")
			}
			return nil, err
		}
		for _, c := range response.Items {
			if c.Deleted || c.ID == "" || seen[c.ID] || (c.Role != "writer" && c.Role != "owner") {
				continue
			}
			name := c.Summary
			if c.Override != "" {
				name = c.Override
			}
			if name == "" {
				name = "Календарь без названия"
			}
			out = append(out, GoogleCalendar{ID: c.ID, Name: name, Description: c.Description, Primary: c.Primary, AccessRole: c.Role})
			seen[c.ID] = true
		}
		if response.Next == "" {
			return out, nil
		}
		if tokens[response.Next] {
			return nil, apperr.Unavailable("google_calendar_pagination", "Google вернул повторную страницу календарей. Повторите запрос.")
		}
		tokens[response.Next] = true
		page = response.Next
	}
}
func canonicalCalendarSelection(id string, items []GoogleCalendar) string {
	id = normalizeCalendarID(id)
	for _, c := range items {
		if c.ID == id || (id == "primary" && c.Primary) {
			return c.ID
		}
	}
	return ""
}
func (s *Service) GoogleCalendars(ctx context.Context, p *reqctx.Principal) (CalendarSettings, error) {
	access, account, err := s.accountToken(ctx, p.UserID)
	if err != nil {
		return CalendarSettings{}, err
	}
	items, err := s.google.Calendars(ctx, access)
	if err != nil {
		return CalendarSettings{}, err
	}
	return CalendarSettings{Items: items, WorkCalendarID: canonicalCalendarSelection(account.WorkCalendarID, items), FamilyCalendarID: canonicalCalendarSelection(account.FamilyCalendarID, items)}, nil
}
func (s *Service) SetGoogleCalendars(ctx context.Context, p *reqctx.Principal, req SetCalendarsRequest) (CalendarSettings, error) {
	if !p.Can(PermWrite) {
		return CalendarSettings{}, apperr.MissingPermission(PermWrite)
	}
	if errs := req.Validate(); len(errs) > 0 {
		return CalendarSettings{}, apperr.Validation(errs)
	}
	access, account, err := s.accountToken(ctx, p.UserID)
	if err != nil {
		return CalendarSettings{}, err
	}
	items, err := s.google.Calendars(ctx, access)
	if err != nil {
		return CalendarSettings{}, err
	}
	work, family := canonicalCalendarSelection(req.WorkCalendarID, items), canonicalCalendarSelection(req.FamilyCalendarID, items)
	if work == "" || family == "" {
		return CalendarSettings{}, apperr.BadRequest("Выберите календари из своего списка с правом изменения событий")
	}
	if work == family {
		return CalendarSettings{}, apperr.BadRequest("Выберите два разных календаря")
	}
	if _, err := s.repo.UpdateGoogleCalendars(ctx, p.UserID, account.RefreshTokenEnc, work, family); err != nil {
		return CalendarSettings{}, err
	}
	s.audit.Record(ctx, audit.Event{Action: "assistant.google.calendars.update", ResourceType: "google_account", ResourceID: p.UserID.String()})
	return CalendarSettings{Items: items, WorkCalendarID: work, FamilyCalendarID: family}, nil
}

func (h *Handler) googleCalendars(w http.ResponseWriter, r *http.Request) error {
	p, err := httpx.Principal(r)
	if err != nil {
		return err
	}
	var settings CalendarSettings
	if r.Method == http.MethodPut {
		var req SetCalendarsRequest
		if err := httpx.Decode(r, &req); err != nil {
			return err
		}
		settings, err = h.svc.SetGoogleCalendars(r.Context(), p, req)
	} else {
		settings, err = h.svc.GoogleCalendars(r.Context(), p)
	}
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, settings)
	return nil
}
