package assistant

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/oauth2"

	"boilerplate/internal/platform/config"
	"boilerplate/internal/shared/apperr"
)

var googleEndpoint = oauth2.Endpoint{
	AuthURL:  "https://accounts.google.com/o/oauth2/v2/auth",
	TokenURL: "https://oauth2.googleapis.com/token",
}

var googleScopes = []string{
	"openid", "email",
	"https://www.googleapis.com/auth/calendar.events",
	"https://www.googleapis.com/auth/calendar.calendarlist.readonly",
	"https://www.googleapis.com/auth/gmail.readonly",
}

// Google is a thin OAuth + REST client for Calendar and Gmail. Base URLs are
// exported so tests can point them at httptest servers.
type Google struct {
	cfg          config.GoogleConfig
	oauth        *oauth2.Config
	http         *http.Client
	CalendarBase string
	GmailBase    string
	UserinfoBase string
}

// Calendar sharing links carry base64 IDs in cid; the API expects the decoded ID.
func normalizeCalendarID(id string) string {
	id = strings.TrimSpace(id)
	for _, enc := range []*base64.Encoding{base64.RawURLEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.StdEncoding} {
		decoded, err := enc.DecodeString(id)
		if err != nil {
			continue
		}
		candidate := string(decoded)
		if utf8.Valid(decoded) && strings.Count(candidate, "@") == 1 && strings.IndexFunc(candidate, unicode.IsSpace) == -1 && strings.IndexFunc(candidate, unicode.IsControl) == -1 {
			parts := strings.SplitN(candidate, "@", 2)
			if parts[0] != "" && parts[1] != "" {
				return candidate
			}
		}
	}
	return id
}

func NewGoogle(cfg config.GoogleConfig) *Google {
	cfg.WorkCalendarID = normalizeCalendarID(cfg.WorkCalendarID)
	cfg.FamilyCalendarID = normalizeCalendarID(cfg.FamilyCalendarID)
	return &Google{
		cfg: cfg,
		oauth: &oauth2.Config{
			ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret, RedirectURL: cfg.RedirectURL,
			Scopes: googleScopes, Endpoint: googleEndpoint,
		},
		http:         &http.Client{Timeout: 30 * time.Second},
		CalendarBase: "https://www.googleapis.com/calendar/v3",
		GmailBase:    "https://gmail.googleapis.com/gmail/v1",
		UserinfoBase: "https://openidconnect.googleapis.com/v1/userinfo",
	}
}

func (g *Google) Enabled() bool { return g.cfg.Enabled() }

func (g *Google) AuthURL(state string) string {
	return g.oauth.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("prompt", "consent"))
}

func (g *Google) Exchange(ctx context.Context, code string) (*oauth2.Token, error) {
	return g.oauth.Exchange(ctx, code)
}

// accessToken refreshes automatically via the stored refresh token.
func (g *Google) accessToken(ctx context.Context, refreshToken string) (string, error) {
	tok, err := g.oauth.TokenSource(ctx, &oauth2.Token{RefreshToken: refreshToken}).Token()
	if err != nil {
		return "", apperr.Unavailable("google_token", "не удалось обновить токен Google; подключите аккаунт заново").WithCause(err)
	}
	return tok.AccessToken, nil
}

func (g *Google) do(ctx context.Context, method, rawURL, accessToken string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.http.Do(req)
	if err != nil {
		return apperr.Unavailable("google_unavailable", "Google API недоступен").WithCause(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 400 {
		return apperr.New(http.StatusBadGateway, "google_error", fmt.Sprintf("Google API HTTP %d", resp.StatusCode)).WithDetails(map[string]int{"upstream_status": resp.StatusCode})
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

// ---- Calendar ----

type CalEvent struct {
	ID      string
	Summary string
	Start   time.Time
	End     time.Time
	AllDay  bool
}

type googleTime struct {
	DateTime string `json:"dateTime"`
	Date     string `json:"date"`
}

type googleEvent struct {
	ID      string     `json:"id"`
	Summary string     `json:"summary"`
	Start   googleTime `json:"start"`
	End     googleTime `json:"end"`
}

func parseGoogleTime(t googleTime, loc *time.Location) (time.Time, bool) {
	if t.DateTime != "" {
		if ts, err := time.Parse(time.RFC3339, t.DateTime); err == nil {
			return ts, false
		}
	}
	if t.Date != "" {
		if ts, err := time.ParseInLocation("2006-01-02", t.Date, loc); err == nil {
			return ts, true
		}
	}
	return time.Time{}, false
}

func (g *Google) ListEvents(ctx context.Context, accessToken, calendarID string, min, max time.Time, loc *time.Location) ([]CalEvent, error) {
	q := url.Values{}
	q.Set("timeMin", min.UTC().Format(time.RFC3339))
	q.Set("timeMax", max.UTC().Format(time.RFC3339))
	q.Set("singleEvents", "true")
	q.Set("orderBy", "startTime")
	q.Set("maxResults", "50")
	var res struct {
		Items []googleEvent `json:"items"`
	}
	u := fmt.Sprintf("%s/calendars/%s/events?%s", g.CalendarBase, url.PathEscape(calendarID), q.Encode())
	if err := g.do(ctx, http.MethodGet, u, accessToken, nil, &res); err != nil {
		return nil, err
	}
	out := make([]CalEvent, 0, len(res.Items))
	for _, e := range res.Items {
		start, allDay := parseGoogleTime(e.Start, loc)
		end, _ := parseGoogleTime(e.End, loc)
		out = append(out, CalEvent{ID: e.ID, Summary: e.Summary, Start: start, End: end, AllDay: allDay})
	}
	return out, nil
}

func (g *Google) GetEvent(ctx context.Context, accessToken, calendarID, eventID string, loc *time.Location) (CalEvent, error) {
	var e googleEvent
	u := fmt.Sprintf("%s/calendars/%s/events/%s", g.CalendarBase, url.PathEscape(calendarID), url.PathEscape(eventID))
	if err := g.do(ctx, http.MethodGet, u, accessToken, nil, &e); err != nil {
		return CalEvent{}, err
	}
	start, allDay := parseGoogleTime(e.Start, loc)
	end, _ := parseGoogleTime(e.End, loc)
	return CalEvent{ID: e.ID, Summary: e.Summary, Start: start, End: end, AllDay: allDay}, nil
}

func (g *Google) CreateEvent(ctx context.Context, accessToken, calendarID, summary string, start, end time.Time, desc string) (CalEvent, error) {
	body := map[string]any{
		"summary":     summary,
		"description": desc,
		"start":       map[string]string{"dateTime": start.Format(time.RFC3339)},
		"end":         map[string]string{"dateTime": end.Format(time.RFC3339)},
	}
	b, _ := json.Marshal(body)
	var e googleEvent
	u := fmt.Sprintf("%s/calendars/%s/events", g.CalendarBase, url.PathEscape(calendarID))
	if err := g.do(ctx, http.MethodPost, u, accessToken, strings.NewReader(string(b)), &e); err != nil {
		return CalEvent{}, err
	}
	return CalEvent{ID: e.ID, Summary: e.Summary, Start: start, End: end}, nil
}

func (g *Google) PatchEvent(ctx context.Context, accessToken, calendarID, eventID string, start, end time.Time) error {
	body := map[string]any{
		"start": map[string]string{"dateTime": start.Format(time.RFC3339)},
		"end":   map[string]string{"dateTime": end.Format(time.RFC3339)},
	}
	b, _ := json.Marshal(body)
	u := fmt.Sprintf("%s/calendars/%s/events/%s", g.CalendarBase, url.PathEscape(calendarID), url.PathEscape(eventID))
	return g.do(ctx, http.MethodPatch, u, accessToken, strings.NewReader(string(b)), nil)
}

func (g *Google) DeleteEvent(ctx context.Context, accessToken, calendarID, eventID string) error {
	u := fmt.Sprintf("%s/calendars/%s/events/%s", g.CalendarBase, url.PathEscape(calendarID), url.PathEscape(eventID))
	return g.do(ctx, http.MethodDelete, u, accessToken, nil, nil)
}

// ---- Gmail (metadata only — never full bodies) ----

type MailMeta struct {
	From    string
	Subject string
	Date    string
	Snippet string
}

func (g *Google) Unread(ctx context.Context, accessToken string, max int, query string) ([]MailMeta, error) {
	q := url.Values{}
	q.Set("q", "is:unread "+query)
	q.Set("maxResults", fmt.Sprintf("%d", max))
	var list struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
	}
	u := fmt.Sprintf("%s/users/me/messages?%s", g.GmailBase, q.Encode())
	if err := g.do(ctx, http.MethodGet, u, accessToken, nil, &list); err != nil {
		return nil, err
	}
	out := make([]MailMeta, 0, len(list.Messages))
	for _, m := range list.Messages {
		// format=metadata returns headers + snippet, never the body/parts.
		mu := fmt.Sprintf("%s/users/me/messages/%s?format=metadata&metadataHeaders=From&metadataHeaders=Subject&metadataHeaders=Date", g.GmailBase, url.PathEscape(m.ID))
		var msg struct {
			Snippet string `json:"snippet"`
			Payload struct {
				Headers []struct {
					Name  string `json:"name"`
					Value string `json:"value"`
				} `json:"headers"`
			} `json:"payload"`
		}
		if err := g.do(ctx, http.MethodGet, mu, accessToken, nil, &msg); err != nil {
			return nil, err
		}
		meta := MailMeta{Snippet: msg.Snippet}
		for _, h := range msg.Payload.Headers {
			switch h.Name {
			case "From":
				meta.From = h.Value
			case "Subject":
				meta.Subject = h.Value
			case "Date":
				meta.Date = h.Value
			}
		}
		out = append(out, meta)
	}
	return out, nil
}

func (g *Google) userinfoEmail(ctx context.Context, accessToken string) string {
	var u struct {
		Email string `json:"email"`
	}
	_ = g.do(ctx, http.MethodGet, g.UserinfoBase, accessToken, nil, &u)
	return u.Email
}
