package assistant

import (
	"context"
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
