package assistant

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"boilerplate/internal/modules/agent"
	"boilerplate/internal/modules/audit"
	"boilerplate/internal/platform/config"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
	"boilerplate/internal/shared/testutil"
	"boilerplate/internal/shared/tools"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type calendarRepo struct {
	Repository
	account sqlcgen.GoogleAccount
	updates int
}

func (r *calendarRepo) GetAccount(_ context.Context, id uuid.UUID) (sqlcgen.GoogleAccount, error) {
	if id != r.account.UserID {
		return sqlcgen.GoogleAccount{}, apperr.NotFound("google account")
	}
	return r.account, nil
}
func (r *calendarRepo) UpdateSelectedCalendars(_ context.Context, id uuid.UUID, token, selected []byte) (sqlcgen.GoogleAccount, error) {
	if id != r.account.UserID || !bytes.Equal(token, r.account.RefreshTokenEnc) {
		return sqlcgen.GoogleAccount{}, apperr.Conflict("google_account_changed", "changed")
	}
	r.updates++
	r.account.SelectedCalendars = selected
	return r.account, nil
}
func (r *calendarRepo) UpdateGoogleCalendars(_ context.Context, id uuid.UUID, token []byte, w, f string) (sqlcgen.GoogleAccount, error) {
	if id != r.account.UserID || !bytes.Equal(token, r.account.RefreshTokenEnc) {
		return sqlcgen.GoogleAccount{}, apperr.Conflict("google_account_changed", "changed")
	}
	r.updates++
	r.account.WorkCalendarID = w
	r.account.FamilyCalendarID = f
	r.account.SelectedCalendars = []byte(`[]`)
	return r.account, nil
}
func setupCalendarService(t *testing.T, api http.HandlerFunc) (*Service, *calendarRepo, *reqctx.Principal, *audit.Memory) {
	t.Helper()
	ts := tokenServer(t)
	t.Cleanup(ts.Close)
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	enc, _ := encryptToken(testKey, "refresh")
	repo := &calendarRepo{account: sqlcgen.GoogleAccount{UserID: uuid.New(), RefreshTokenEnc: enc}}
	g := NewGoogle(config.GoogleConfig{ClientID: "x", ClientSecret: "y", WorkCalendarID: "server-work", FamilyCalendarID: "server-family"})
	g.CalendarBase = server.URL
	g.oauth.Endpoint.TokenURL = ts.URL
	rec := audit.NewMemory()
	svc := NewService(repo, rec)
	svc.SetGoogle(g, testKey)
	return svc, repo, reqctx.NewPrincipal(repo.account.UserID, "", PermRead, PermWrite), rec
}
func calendarListAPI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"items":[{"id":"a@example.com","summary":"Личный","primary":true,"accessRole":"owner"},{"id":"b@group.calendar.google.com","summary":"Семья","accessRole":"writer"},{"id":"readonly","summary":"Чужой","accessRole":"reader"}]}`))
}
func TestGoogleCalendarSelectionPermissionsAndOwnership(t *testing.T) {
	svc, repo, p, rec := setupCalendarService(t, calendarListAPI)
	router := func(principal *reqctx.Principal) http.Handler {
		return testutil.Router(principal, func(r chi.Router) { NewHandler(svc).Routes(r) })
	}
	path := "/assistant/google/calendars"
	list := testutil.Do(t, router(p), "GET", path, nil)
	testutil.Want(t, list, 200)
	data := testutil.Decode[CalendarSettings](t, list)
	if len(data.Items) != 2 || data.WorkCalendarID != "" {
		t.Fatalf("server defaults leaked or readonly calendar offered: %+v", data)
	}
	for _, req := range []SetCalendarsRequest{{}, {WorkCalendarID: "a", FamilyCalendarID: "a"}} {
		r := testutil.Do(t, router(p), "PUT", path, req)
		testutil.Want(t, r, 422)
		if testutil.ErrorCode(t, r) != "validation_failed" {
			t.Fatal("wrong error envelope")
		}
	}
	for _, family := range []string{"foreign-calendar", "readonly"} {
		testutil.Want(t, testutil.Do(t, router(p), "PUT", path, SetCalendarsRequest{WorkCalendarID: "a@example.com", FamilyCalendarID: family}), 400)
	}
	alias := base64.RawURLEncoding.EncodeToString([]byte("a@example.com"))
	testutil.Want(t, testutil.Do(t, router(p), "PUT", path, SetCalendarsRequest{WorkCalendarID: "primary", FamilyCalendarID: alias}), 400)
	r := testutil.Do(t, router(p), "PUT", path, SetCalendarsRequest{WorkCalendarID: "primary", FamilyCalendarID: "b@group.calendar.google.com"})
	testutil.Want(t, r, 200)
	if repo.account.WorkCalendarID != "a@example.com" || repo.updates != 1 || len(rec.Events()) != 1 {
		t.Fatalf("selection/audit not saved: %+v", repo.account)
	}
	read := reqctx.NewPrincipal(p.UserID, "", PermRead)
	testutil.Want(t, testutil.Do(t, router(read), "PUT", path, SetCalendarsRequest{WorkCalendarID: "a@example.com", FamilyCalendarID: "b@group.calendar.google.com"}), 403)
	testutil.Want(t, testutil.Do(t, router(nil), "GET", path, nil), 401)
	testutil.Want(t, testutil.Do(t, router(reqctx.NewPrincipal(uuid.New(), "", PermRead)), "GET", path, nil), 400)
	testutil.Want(t, testutil.Do(t, router(reqctx.NewPrincipal(p.UserID, "")), "GET", path, nil), 403)
	if repo.updates != 1 {
		t.Fatal("unauthorized update saved")
	}
}
func TestCalendarListPaginatesAndReconnects(t *testing.T) {
	calls := 0
	svc, _, p, _ := setupCalendarService(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if !strings.HasSuffix(r.URL.Path, "/users/me/calendarList") || r.URL.Query().Get("minAccessRole") != "writer" {
			t.Error("bad discovery request")
		}
		if r.URL.Query().Get("pageToken") == "" {
			_, _ = w.Write([]byte(`{"items":[{"id":"a","summary":"A","accessRole":"owner"}],"nextPageToken":"page2"}`))
		} else {
			_, _ = w.Write([]byte(`{"items":[{"id":"b","summary":"B","accessRole":"writer"}]}`))
		}
	})
	list, err := svc.GoogleCalendars(ctx, p)
	if err != nil || len(list.Items) != 2 || calls != 2 {
		t.Fatalf("discovery: %+v %v %d", list, err, calls)
	}
	forbidden := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) }))
	defer forbidden.Close()
	svc.google.CalendarBase = forbidden.URL
	if _, err := svc.GoogleCalendars(ctx, p); !apperr.Is(err, "google_calendar_reconnect") {
		t.Fatalf("old consent should require reconnect: %v", err)
	}
}
func TestGoogleCallbackDoesNotUseGlobalCalendarIDs(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"access","refresh_token":"refresh","token_type":"Bearer","expires_in":3600}`))
		} else {
			_, _ = w.Write([]byte(`{"email":"test@example.com"}`))
		}
	}))
	defer ts.Close()
	repo := &oauthSelectionRepo{googleRepo: &googleRepo{}}
	g := NewGoogle(config.GoogleConfig{ClientID: "x", ClientSecret: "y", WorkCalendarID: "admin-work", FamilyCalendarID: "admin-family"})
	g.oauth.Endpoint.TokenURL = ts.URL + "/token"
	g.UserinfoBase = ts.URL + "/userinfo"
	svc := NewService(repo, audit.NewMemory())
	svc.SetGoogle(g, testKey)
	if _, err := svc.GoogleCallback(ctx, "code", "good"); err != nil {
		t.Fatal(err)
	}
	if repo.work != "" || repo.family != "" {
		t.Fatal("new account inherited global calendar IDs")
	}
	auth := g.AuthURL("state")
	if !strings.Contains(auth, "calendar.calendarlist.readonly") {
		t.Fatal("missing discovery scope")
	}
}

type oauthSelectionRepo struct {
	*googleRepo
	work, family string
}

func (r *oauthSelectionRepo) UpsertAccount(_ context.Context, _ uuid.UUID, _ string, _ []byte, _, work, family string) (sqlcgen.GoogleAccount, error) {
	r.work = work
	r.family = family
	return sqlcgen.GoogleAccount{}, nil
}

func TestCalendarRolesRequireBothAndPreserveAssignments(t *testing.T) {
	svc, repo, p, _ := setupCalendarService(t, calendarListAPI)
	for _, req := range []SetCalendarsRequest{{WorkCalendarID: "a@example.com"}, {FamilyCalendarID: "b@group.calendar.google.com"}} {
		if _, err := svc.SetGoogleCalendars(context.Background(), p, req); err == nil {
			t.Fatal("accepted missing role")
		}
	}
	settings, err := svc.SetGoogleCalendars(context.Background(), p, SetCalendarsRequest{WorkCalendarID: "b@group.calendar.google.com", FamilyCalendarID: "a@example.com"})
	if err != nil || settings.WorkCalendarID != "b@group.calendar.google.com" || settings.FamilyCalendarID != "a@example.com" {
		t.Fatalf("roles not saved: %+v %v", settings, err)
	}
	loaded, err := svc.GoogleCalendars(context.Background(), p)
	if err != nil || loaded.WorkCalendarID != settings.WorkCalendarID || loaded.FamilyCalendarID != settings.FamilyCalendarID {
		t.Fatalf("roles lost: %+v %v", loaded, err)
	}
	if calendars := connectedCalendars(repo.account); len(calendars) != 2 || calendars[0].Name != "Работа" || calendars[1].Name != "Семья" {
		t.Fatalf("role labels: %+v", calendars)
	}
}
func TestCalendarIDsAndAmbiguousNames(t *testing.T) {
	selected, _ := json.Marshal([]GoogleCalendar{{ID: "health", Name: "Здоровье"}, {ID: "sport", Name: "Спорт"}, {ID: "dup1", Name: "Общий"}, {ID: "dup2", Name: "Общий"}})
	account := sqlcgen.GoogleAccount{SelectedCalendars: selected}
	for _, name := range []string{"health", "Здоровье"} {
		id, label, err := calendarID(account, name)
		if err != nil || id != "health" || label != "Здоровье" {
			t.Fatalf("%s: %s %s %v", name, id, label, err)
		}
	}
	for _, name := range []string{"Общий", "foreign", "work", "family"} {
		if _, _, err := calendarID(account, name); err == nil {
			t.Fatalf("accepted %s", name)
		}
	}
}

func TestNamedCalendarsCRUDAndMergedEvents(t *testing.T) {
	var paths []string
	svc, repo, p, _ := setupCalendarService(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			title, start := "Врач", "2030-01-01T10:00:00+09:00"
			if strings.Contains(r.URL.Path, "sport") {
				title, start = "Бег", "2030-01-01T07:00:00+09:00"
			}
			if strings.Contains(r.URL.Path, "projects") {
				title, start = "Клиент", "2030-01-01T12:00:00+09:00"
			}
			_, _ = fmt.Fprintf(w, `{"items":[{"id":"event","summary":%q,"start":{"dateTime":%q},"end":{"dateTime":"2030-01-01T13:00:00+09:00"}}]}`, title, start)
		case http.MethodPost:
			_, _ = w.Write([]byte(`{"id":"new","summary":"Тренировка","start":{"dateTime":"2030-01-01T07:00:00+09:00"},"end":{"dateTime":"2030-01-01T08:00:00+09:00"}}`))
		case http.MethodPatch:
			_, _ = w.Write([]byte(`{}`))
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		}
	})
	repo.account.SelectedCalendars, _ = json.Marshal([]GoogleCalendar{{ID: "health", Name: "Здоровье"}, {ID: "sport", Name: "Спорт"}, {ID: "projects", Name: "Проекты"}})
	text, err := svc.ListEventsText(context.Background(), p, "today", "all")
	if err != nil || strings.Index(text, "Бег") > strings.Index(text, "Врач") || !strings.Contains(text, "[Проекты]") {
		t.Fatalf("merge: %s %v", text, err)
	}
	text, err = svc.CreateEventText(context.Background(), p, "sport", "Тренировка", "2030-01-01 07:00", "")
	if err != nil || !strings.Contains(text, "[Спорт]") {
		t.Fatalf("create: %s %v", text, err)
	}
	if _, err = svc.RescheduleEventText(context.Background(), p, "projects", "event", "2030-01-01 14:00", ""); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.CancelEventText(context.Background(), p, "health", "event"); err != nil {
		t.Fatal(err)
	}
	before := len(paths)
	if _, err = svc.CreateEventText(context.Background(), p, "foreign", "X", "2030-01-01 07:00", ""); err == nil || len(paths) != before+1 {
		t.Fatal("unselected calendar was used")
	}
	if !slices.Contains(paths, "POST /calendars/sport/events") || !slices.Contains(paths, "PATCH /calendars/projects/events/event") || !slices.Contains(paths, "DELETE /calendars/health/events/event") {
		t.Fatalf("wrong calendars: %v", paths)
	}
}

func TestLiveCalendarNamesAndLegacyPrimaryResolve(t *testing.T) {
	var created string
	svc, repo, p, _ := setupCalendarService(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "calendarList") {
			_, _ = w.Write([]byte(`{"items":[{"id":"actual@example.com","summary":"Здоровье","primary":true,"accessRole":"owner"}]}`))
			return
		}
		if r.Method == http.MethodPost {
			created = r.URL.Path
			_, _ = w.Write([]byte(`{"id":"new","start":{"dateTime":"2030-01-01T10:00:00+09:00"},"end":{"dateTime":"2030-01-01T11:00:00+09:00"}}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	repo.account.WorkCalendarID = "primary"
	repo.account.SelectedCalendars = []byte(`[{"id":"primary","name":"Old name"}]`)
	for _, selector := range []string{"actual@example.com", "primary", "work"} {
		result, err := svc.CreateEventText(context.Background(), p, selector, "Врач", "2030-01-01 10:00", "")
		if err != nil || created != "/calendars/actual@example.com/events" || !strings.Contains(result, "[Работа]") {
			t.Fatalf("%s: %s %s %v", selector, created, result, err)
		}
	}
}

type captureCalendarApproval struct {
	confirmationAgent
	args calendarAction
}

func (a *captureCalendarApproval) RequestTool(_ context.Context, _ *reqctx.Principal, _ agent.ChatRequest, _ string, raw json.RawMessage) (agent.Execution, error) {
	_ = json.Unmarshal(raw, &a.args)
	return agent.Execution{}, apperr.BadRequest("captured")
}
func TestCalendarApprovalPinsIDBeforeExternalRename(t *testing.T) {
	renamed := false
	var deleted string
	svc, repo, p, _ := setupCalendarService(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "calendarList") {
			nameA, nameB := "Общий", "Другой"
			if renamed {
				nameA, nameB = nameB, nameA
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]string{{"id": "a", "summary": nameA, "accessRole": "owner"}, {"id": "b", "summary": nameB, "accessRole": "owner"}}})
			return
		}
		if r.Method == http.MethodDelete {
			deleted = r.URL.Path
			w.WriteHeader(http.StatusNoContent)
		}
	})
	repo.account.SelectedCalendars = []byte(`[{"id":"a","name":"Общий"},{"id":"b","name":"Другой"}]`)
	capture := &captureCalendarApproval{}
	svc.SetAgent(capture, confirmationPerms{write: true})
	_, _ = svc.ConfirmCalendarCommand(context.Background(), sqlcgen.TelegramLink{UserID: p.UserID}, "/cancelevent", "Общий | same-event-id")
	if capture.args.Calendar != "a" {
		t.Fatalf("mutable selector in approval: %+v", capture.args)
	}
	renamed = true
	if _, err := svc.CancelEventText(context.Background(), p, capture.args.Calendar, "same-event-id"); err != nil {
		t.Fatal(err)
	}
	if deleted != "/calendars/a/events/same-event-id" {
		t.Fatalf("approval retargeted to %s", deleted)
	}
	deleted = ""
	if _, err := svc.CancelEventText(context.Background(), p, "Общий", "same-event-id"); err == nil || deleted != "" {
		t.Fatal("name-based destructive call was accepted")
	}
}

func TestCalendarOverviewRequiresExplicitRoleAssignments(t *testing.T) {
	svc, repo, p, _ := setupCalendarService(t, calendarListAPI)
	repo.account.SelectedCalendars = []byte(`[{"id":"a@example.com","name":"Old selection"}]`)
	if _, err := svc.ListEventsText(context.Background(), p, "today", "both"); err == nil {
		t.Fatal("unassigned calendars treated as work/family")
	}
}

func TestCalendarDisplayHidesIDsButToolsRetainThem(t *testing.T) {
	svc, repo, p, _ := setupCalendarService(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "calendarList") {
			_, _ = w.Write([]byte(`{"items":[{"id":"work-private","summary":"Работа","accessRole":"owner"},{"id":"family-private","summary":"Семья","accessRole":"owner"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"items":[{"id":"private-event-id","summary":"Встреча","start":{"dateTime":"2030-01-01T10:00:00+09:00"},"end":{"dateTime":"2030-01-01T11:00:00+09:00"}}]}`))
	})
	repo.account.WorkCalendarID = "work-private"
	repo.account.FamilyCalendarID = "family-private"
	visible, err := svc.listEventsText(context.Background(), p, "today", "work", false)
	if err != nil || !strings.Contains(visible, "Встреча") || strings.Contains(visible, "private") {
		t.Fatalf("technical IDs visible: %q %v", visible, err)
	}
	tool, err := svc.ListEventsText(context.Background(), p, "today", "work")
	if err != nil || !strings.Contains(tool, "private-event-id") || !strings.Contains(tool, "work-private") {
		t.Fatalf("tool lost IDs: %q %v", tool, err)
	}
}

func TestShoppingDisplayHidesIDsButToolRetainsThem(t *testing.T) {
	id := uuid.New()
	items := []ListItem{{ID: id, Title: "Молоко", List: ListShopping}}
	if text := formatItems(ListShopping, items, false); !strings.Contains(text, "Молоко") || strings.Contains(text, id.String()) {
		t.Fatalf("display: %s", text)
	}
	if text := formatItems(ListShopping, items, true); !strings.Contains(text, id.String()) {
		t.Fatalf("tool: %s", text)
	}
}

func TestCalendarToolsKeepPendingIDApprovalsCompatible(t *testing.T) {
	shared := tools.NewRegistry()
	RegisterTools(shared, nil)
	registry := agent.NewRegistry(shared)
	executor := agent.NewExecutor(registry, 4000, nil)
	for _, name := range []string{"calendar_cancel_event", "calendar_reschedule_event"} {
		tool, ok := registry.Get(name)
		if !ok {
			t.Fatalf("missing %s", name)
		}
		for _, calendar := range []string{"work", "family", "saved-calendar@example.com"} {
			args, _ := json.Marshal(map[string]string{"calendar": calendar, "event_id": "event", "start": "2030-01-01 10:00"})
			if name == "calendar_cancel_event" {
				args, _ = json.Marshal(map[string]string{"calendar": calendar, "event_id": "event"})
			}
			if _, err := executor.Validate(tool, args); err != nil {
				t.Fatalf("%s %s: %v", name, calendar, err)
			}
		}
	}
	create, _ := registry.Get("calendar_create_event")
	if _, err := executor.Validate(create, json.RawMessage(`{"calendar":"saved-calendar@example.com","title":"Event","start":"2030-01-01 10:00"}`)); err == nil {
		t.Fatal("new events must use explicit work/family role")
	}
}
