package assistant

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"github.com/jackc/pgx/v5"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/platform/config"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
)

const testKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestCryptoRoundTrip(t *testing.T) {
	enc, err := encryptToken(testKey, "refresh-secret")
	if err != nil {
		t.Fatal(err)
	}
	got, err := decryptToken(testKey, enc)
	if err != nil || got != "refresh-secret" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := decryptToken(strings.Repeat("f", 64), enc); err == nil {
		t.Fatal("wrong key must fail")
	}
	if _, err := encryptToken("", "x"); err == nil {
		t.Fatal("empty key must fail")
	}
}

func TestDayBounds(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 11, 27, 15, 0, 0, 0, loc)
	min, max, err := dayBounds(now, loc, "today")
	if err != nil || min.Hour() != 0 || max.Sub(min) != 24*time.Hour {
		t.Fatalf("today: %v %v %v", min, max, err)
	}
	min, max, _ = dayBounds(now, loc, "tomorrow")
	if min.Day() != 28 || max.Sub(min) != 24*time.Hour {
		t.Fatalf("tomorrow: %v %v", min, max)
	}
	min, max, _ = dayBounds(now, loc, "week")
	if max.Sub(min) != 7*24*time.Hour {
		t.Fatalf("week: %v %v", min, max)
	}
	if _, _, err := dayBounds(now, loc, "bogus"); err == nil {
		t.Fatal("bad range must error")
	}
}

type googleRepo struct {
	Repository
	acc  *sqlcgen.GoogleAccount
	link *sqlcgen.TelegramLink
}

func (r *googleRepo) GetAccount(context.Context, uuid.UUID) (sqlcgen.GoogleAccount, error) {
	if r.acc != nil {
		return *r.acc, nil
	}
	return sqlcgen.GoogleAccount{}, apperr.NotFound("google account")
}
func (r *googleRepo) GetLinkByUser(context.Context, uuid.UUID) (sqlcgen.TelegramLink, error) {
	if r.link != nil {
		return *r.link, nil
	}
	return sqlcgen.TelegramLink{}, apperr.NotFound("telegram link")
}
func (r *googleRepo) CreateState(_ context.Context, state string, userID uuid.UUID, exp time.Time) (sqlcgen.GoogleOauthState, error) {
	return sqlcgen.GoogleOauthState{State: state, UserID: userID, ExpiresAt: exp}, nil
}
func (r *googleRepo) ConsumeState(_ context.Context, state string) (sqlcgen.GoogleOauthState, error) {
	if state == "good" {
		return sqlcgen.GoogleOauthState{State: state, UserID: uuid.New()}, nil
	}
	return sqlcgen.GoogleOauthState{}, apperr.NotFound("oauth state")
}

func tokenServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "token_type": "Bearer", "expires_in": 3600})
	}))
}

func TestGoogleListEventsMergeSort(t *testing.T) {
	ts := tokenServer(t)
	defer ts.Close()
	cal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer at" {
			t.Errorf("bad auth %q", r.Header.Get("Authorization"))
		}
		var items []googleEvent
		if strings.Contains(r.URL.Path, "work-cal") {
			items = []googleEvent{{ID: "w1", Summary: "Стендап", Start: googleTime{DateTime: "2026-11-27T10:00:00Z"}, End: googleTime{DateTime: "2026-11-27T10:30:00Z"}}}
		} else {
			items = []googleEvent{{ID: "f1", Summary: "Ужин", Start: googleTime{DateTime: "2026-11-27T08:00:00Z"}, End: googleTime{DateTime: "2026-11-27T09:00:00Z"}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
	}))
	defer cal.Close()
	enc, _ := encryptToken(testKey, "refresh")
	repo := &googleRepo{
		acc:  &sqlcgen.GoogleAccount{UserID: uuid.New(), RefreshTokenEnc: enc, WorkCalendarID: "work-cal", FamilyCalendarID: "fam-cal"},
		link: &sqlcgen.TelegramLink{Timezone: "UTC"},
	}
	g := NewGoogle(config.GoogleConfig{ClientID: "x", ClientSecret: "y", WorkCalendarID: "work-cal", FamilyCalendarID: "fam-cal"})
	g.oauth.Endpoint.TokenURL = ts.URL
	g.CalendarBase = cal.URL
	svc := NewService(repo, audit.NewMemory())
	svc.SetGoogle(g, testKey)
	p := reqctx.NewPrincipal(repo.acc.UserID, "a@e.com", PermRead)
	out, err := svc.ListEventsText(context.Background(), p, "today", "both")
	if err != nil {
		t.Fatal(err)
	}
	// family 08:00 must come before work 10:00, with labels
	iFam, iWork := strings.Index(out, "Ужин"), strings.Index(out, "Стендап")
	if iFam < 0 || iWork < 0 || iFam > iWork {
		t.Fatalf("merge/sort wrong:\n%s", out)
	}
	if !strings.Contains(out, "[Семья]") || !strings.Contains(out, "[Работа]") {
		t.Fatalf("labels missing:\n%s", out)
	}
}

func TestGoogleGmailMetadataOnly(t *testing.T) {
	ts := tokenServer(t)
	defer ts.Close()
	gmail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/messages") {
			_ = json.NewEncoder(w).Encode(map[string]any{"messages": []map[string]string{{"id": "m1"}}})
			return
		}
		if r.URL.Query().Get("format") != "metadata" {
			t.Errorf("must request metadata only, got format=%q", r.URL.Query().Get("format"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"snippet": "фрагмент письма",
			"payload": map[string]any{"headers": []map[string]string{
				{"name": "From", "value": "boss@work.com"},
				{"name": "Subject", "value": "Отчёт"},
				{"name": "Date", "value": "27 Nov 2026"},
			}},
		})
	}))
	defer gmail.Close()
	enc, _ := encryptToken(testKey, "refresh")
	repo := &googleRepo{acc: &sqlcgen.GoogleAccount{UserID: uuid.New(), RefreshTokenEnc: enc}}
	g := NewGoogle(config.GoogleConfig{ClientID: "x", ClientSecret: "y"})
	g.oauth.Endpoint.TokenURL = ts.URL
	g.GmailBase = gmail.URL
	svc := NewService(repo, audit.NewMemory())
	svc.SetGoogle(g, testKey)
	p := reqctx.NewPrincipal(repo.acc.UserID, "a@e.com", PermRead)
	out, err := svc.UnreadMailText(context.Background(), p, 5, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "boss@work.com") || !strings.Contains(out, "Отчёт") || !strings.Contains(out, "фрагмент") {
		t.Fatalf("mail summary:\n%s", out)
	}
}

func TestGoogleAuthURLAndCallbackState(t *testing.T) {
	repo := &googleRepo{}
	g := NewGoogle(config.GoogleConfig{ClientID: "x", ClientSecret: "y", RedirectURL: "http://localhost/cb"})
	svc := NewService(repo, audit.NewMemory())
	svc.SetGoogle(g, testKey)
	p := reqctx.NewPrincipal(uuid.New(), "a@e.com", PermWrite)
	url, err := svc.GoogleAuthURL(context.Background(), p)
	if err != nil || !strings.Contains(url, "accounts.google.com") || !strings.Contains(url, "state=") {
		t.Fatalf("auth url: %q %v", url, err)
	}
	if _, err := svc.GoogleCallback(context.Background(), "code", "bad"); err == nil {
		t.Fatal("invalid state must fail")
	}
	// disabled google
	svc2 := NewService(repo, audit.NewMemory())
	svc2.SetGoogle(NewGoogle(config.GoogleConfig{}), testKey)
	if _, err := svc2.GoogleAuthURL(context.Background(), p); !apperr.Is(err, "google_not_configured") {
		t.Fatalf("disabled: %v", err)
	}
}

func (r *googleRepo) GetIMAP(context.Context, uuid.UUID) (sqlcgen.ImapAccount, error) {
	return sqlcgen.ImapAccount{}, pgx.ErrNoRows
}

func TestNormalizeCalendarID(t *testing.T) {
	const id = "work-calendar@group.calendar.google.com"
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if got := normalizeCalendarID(enc.EncodeToString([]byte(id))); got != id {
			t.Errorf("decoded %q, want %q", got, id)
		}
	}
	for _, raw := range []string{"primary", id, "invalid-id", "", base64.StdEncoding.EncodeToString([]byte("not a calendar")), base64.StdEncoding.EncodeToString([]byte("bad\n@calendar"))} {
		if got := normalizeCalendarID(raw); got != raw {
			t.Errorf("changed literal ID %q to %q", raw, got)
		}
	}
	cfg := config.GoogleConfig{WorkCalendarID: base64.RawURLEncoding.EncodeToString([]byte(id)), FamilyCalendarID: "primary"}
	if got := NewGoogle(cfg).cfg.WorkCalendarID; got != id {
		t.Errorf("config ID: %q", got)
	}
}

func TestEncodedCalendarIDsUseTheSameCalendarForReadsAndWrites(t *testing.T) {
	ts := tokenServer(t)
	defer ts.Close()
	const id = "calendar@group.calendar.google.com"
	var methods []string
	cal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "calendarList") {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]string{{"id": id, "summary": "Работа", "accessRole": "owner"}}})
			return
		}
		methods = append(methods, r.Method)
		if !strings.HasPrefix(r.URL.Path, "/calendars/"+id+"/events") {
			t.Errorf("wrong calendar path: %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			_, _ = w.Write([]byte(`{"items":[{"id":"event","summary":"Встреча","start":{"dateTime":"2026-12-04T10:00:00Z"},"end":{"dateTime":"2026-12-04T11:00:00Z"}}]}`))
		case http.MethodPost:
			_, _ = w.Write([]byte(`{"id":"event"}`))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer cal.Close()
	enc, _ := encryptToken(testKey, "refresh")
	repo := &googleRepo{acc: &sqlcgen.GoogleAccount{UserID: uuid.New(), RefreshTokenEnc: enc, WorkCalendarID: base64.StdEncoding.EncodeToString([]byte(id))}, link: &sqlcgen.TelegramLink{Timezone: "UTC"}}
	g := NewGoogle(config.GoogleConfig{ClientID: "x", ClientSecret: "y"})
	g.oauth.Endpoint.TokenURL = ts.URL
	g.CalendarBase = cal.URL
	svc := NewService(repo, audit.NewMemory())
	svc.SetGoogle(g, testKey)
	p := reqctx.NewPrincipal(repo.acc.UserID, "a@example.com", PermRead, PermWrite)
	ctx := context.Background()
	if _, err := svc.ListEventsText(ctx, p, "today", "work"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateEventText(ctx, p, "work", "Встреча", "2026-12-04 10:00", "2026-12-04 11:00"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RescheduleEventText(ctx, p, "work", "event", "2026-12-04 12:00", "2026-12-04 13:00"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CancelEventText(ctx, p, "work", "event"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(methods, ",") != "GET,POST,PATCH,DELETE" {
		t.Fatalf("calls: %v", methods)
	}
}

type reminderRepo struct {
	*googleRepo
	reminders []struct {
		calendar, event string
		fire            time.Time
	}
}

func (r *reminderRepo) ListAccounts(context.Context) ([]sqlcgen.GoogleAccount, error) {
	return []sqlcgen.GoogleAccount{*r.acc}, nil
}
func (r *reminderRepo) CreateEventReminder(_ context.Context, _ uuid.UUID, _ int64, fire time.Time, _ string, cal, event string) (int64, error) {
	r.reminders = append(r.reminders, struct {
		calendar, event string
		fire            time.Time
	}{cal, event, fire})
	return 1, nil
}
func TestCalendarRemindersDecodeSavedIDs(t *testing.T) {
	token := tokenServer(t)
	defer token.Close()
	work, family := "work@group.calendar.google.com", "family@group.calendar.google.com"
	start := time.Now().UTC().Add(31 * time.Minute).Truncate(time.Second)
	var requested []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cal := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/calendars/"), "/events")
		requested = append(requested, cal)
		if cal != work && cal != family {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []googleEvent{{ID: cal, Summary: "Встреча", Start: googleTime{DateTime: start.Format(time.RFC3339)}, End: googleTime{DateTime: start.Add(time.Hour).Format(time.RFC3339)}}}})
	}))
	defer api.Close()
	encrypted, _ := encryptToken(testKey, "refresh")
	repo := &reminderRepo{googleRepo: &googleRepo{acc: &sqlcgen.GoogleAccount{UserID: uuid.New(), RefreshTokenEnc: encrypted, WorkCalendarID: base64.RawURLEncoding.EncodeToString([]byte(work)), FamilyCalendarID: base64.StdEncoding.EncodeToString([]byte(family))}, link: &sqlcgen.TelegramLink{ChatID: 42}}}
	g := NewGoogle(config.GoogleConfig{ClientID: "x", ClientSecret: "y"})
	g.oauth.Endpoint.TokenURL = token.URL
	g.CalendarBase = api.URL
	svc := NewService(repo, audit.NewMemory())
	svc.SetGoogle(g, testKey)
	svc.SetJobs(&fakeJobs{})
	svc.calendarReminders(context.Background())
	if len(requested) != 2 || requested[0] != work || requested[1] != family {
		t.Fatalf("wrong calendar requests: %v", requested)
	}
	if len(repo.reminders) != 2 {
		t.Fatalf("missing reminders: %v", repo.reminders)
	}
	for _, reminder := range repo.reminders {
		if reminder.calendar != reminder.event || !reminder.fire.Equal(start.Add(-30*time.Minute)) {
			t.Fatalf("wrong reminder: %+v", reminder)
		}
	}
}
