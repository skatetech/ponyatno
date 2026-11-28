package assistant

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/platform/db/sqlcgen"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
	"boilerplate/internal/shared/testutil"
)

type fakeRepo struct {
	Repository
	mu    sync.Mutex
	items map[uuid.UUID]ListItem
}

func newFakeRepo() *fakeRepo { return &fakeRepo{items: map[uuid.UUID]ListItem{}} }

func (r *fakeRepo) CreateItem(_ context.Context, owner uuid.UUID, list, title string) (ListItem, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	it := ListItem{ID: uuid.New(), OwnerID: owner, List: list, Title: title, CreatedAt: time.Now()}
	r.items[it.ID] = it
	return it, nil
}
func (r *fakeRepo) GetItem(_ context.Context, id uuid.UUID) (ListItem, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	it, ok := r.items[id]
	if !ok {
		return ListItem{}, apperr.NotFound("list item")
	}
	return it, nil
}
func (r *fakeRepo) ListItems(_ context.Context, owner uuid.UUID, list string, includeDone bool) ([]ListItem, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []ListItem
	for _, it := range r.items {
		if it.OwnerID == owner && it.List == list && (includeDone || !it.Done) {
			out = append(out, it)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}
func (r *fakeRepo) UpdateItem(_ context.Context, it ListItem) (ListItem, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items[it.ID] = it
	return it, nil
}
func (r *fakeRepo) DeleteItem(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.items, id)
	return nil
}

// Stubs for the rest of the Repository interface (exercised in later steps).
func (r *fakeRepo) GetLink(context.Context, int64) (sqlcgen.TelegramLink, error) {
	return sqlcgen.TelegramLink{}, apperr.NotFound("telegram link")
}
func (r *fakeRepo) GetLinkByUser(context.Context, uuid.UUID) (sqlcgen.TelegramLink, error) {
	return sqlcgen.TelegramLink{}, apperr.NotFound("telegram link")
}
func (r *fakeRepo) CreateLink(context.Context, int64, int64, uuid.UUID, string) (sqlcgen.TelegramLink, error) {
	return sqlcgen.TelegramLink{}, nil
}
func (r *fakeRepo) SetConversation(context.Context, int64, uuid.UUID) error { return nil }
func (r *fakeRepo) DeleteLink(context.Context, int64) error                 { return nil }
func (r *fakeRepo) DeleteLinkByUser(context.Context, uuid.UUID) error       { return nil }
func (r *fakeRepo) CreateCode(context.Context, string, int64, int64, time.Time) (sqlcgen.TelegramLinkCode, error) {
	return sqlcgen.TelegramLinkCode{}, nil
}
func (r *fakeRepo) ConsumeCode(context.Context, string) (sqlcgen.TelegramLinkCode, error) {
	return sqlcgen.TelegramLinkCode{}, apperr.NotFound("link code")
}
func (r *fakeRepo) GetOffset(context.Context) (int64, error) { return 0, nil }
func (r *fakeRepo) SetOffset(context.Context, int64) error   { return nil }
func (r *fakeRepo) UpsertAccount(context.Context, uuid.UUID, string, []byte, string, string, string) (sqlcgen.GoogleAccount, error) {
	return sqlcgen.GoogleAccount{}, nil
}
func (r *fakeRepo) GetAccount(context.Context, uuid.UUID) (sqlcgen.GoogleAccount, error) {
	return sqlcgen.GoogleAccount{}, apperr.NotFound("google account")
}
func (r *fakeRepo) ListAccounts(context.Context) ([]sqlcgen.GoogleAccount, error) { return nil, nil }
func (r *fakeRepo) DeleteAccount(context.Context, uuid.UUID) error                { return nil }
func (r *fakeRepo) CreateState(context.Context, string, uuid.UUID, time.Time) (sqlcgen.GoogleOauthState, error) {
	return sqlcgen.GoogleOauthState{}, nil
}
func (r *fakeRepo) ConsumeState(context.Context, string) (sqlcgen.GoogleOauthState, error) {
	return sqlcgen.GoogleOauthState{}, apperr.NotFound("oauth state")
}
func (r *fakeRepo) CreateAlarm(context.Context, uuid.UUID, int64, string, time.Time, string, string, string) (sqlcgen.Alarm, error) {
	return sqlcgen.Alarm{}, nil
}
func (r *fakeRepo) GetAlarm(context.Context, uuid.UUID) (sqlcgen.Alarm, error) {
	return sqlcgen.Alarm{}, apperr.NotFound("alarm")
}
func (r *fakeRepo) SetAlarmJob(context.Context, uuid.UUID, uuid.UUID) error { return nil }
func (r *fakeRepo) MarkAlarmSent(context.Context, uuid.UUID) (int64, error) { return 1, nil }
func (r *fakeRepo) RevertAlarm(context.Context, uuid.UUID) error            { return nil }
func (r *fakeRepo) MarkAlarmFailed(context.Context, uuid.UUID) error        { return nil }
func (r *fakeRepo) CancelAlarm(context.Context, uuid.UUID, uuid.UUID) (int64, error) {
	return 0, nil
}
func (r *fakeRepo) ListDueAlarms(context.Context, int32) ([]sqlcgen.Alarm, error) { return nil, nil }
func (r *fakeRepo) ListAlarmsByOwner(context.Context, uuid.UUID) ([]sqlcgen.Alarm, error) {
	return nil, nil
}
func (r *fakeRepo) AdminUsers(context.Context) ([]sqlcgen.AdminAssistantUsersRow, error) {
	return nil, nil
}
func (r *fakeRepo) AdminStats(context.Context) (sqlcgen.AdminAssistantStatsRow, error) {
	return sqlcgen.AdminAssistantStatsRow{}, nil
}
func (r *fakeRepo) CreateEventReminder(context.Context, uuid.UUID, int64, time.Time, string, string, string) (int64, error) {
	return 0, nil
}

type env struct {
	svc   *Service
	audit *audit.Memory
	alice *reqctx.Principal
	bob   *reqctx.Principal
	admin *reqctx.Principal
}

func newEnv() env {
	rec := audit.NewMemory()
	return env{
		svc:   NewService(newFakeRepo(), rec),
		audit: rec,
		alice: reqctx.NewPrincipal(uuid.New(), "alice@example.com", PermRead, PermWrite),
		bob:   reqctx.NewPrincipal(uuid.New(), "bob@example.com", PermRead, PermWrite),
		admin: reqctx.NewPrincipal(uuid.New(), "admin@example.com", PermRead, PermWrite, PermReadAny, PermWriteAny),
	}
}

func (e env) router(p *reqctx.Principal) http.Handler {
	h := NewHandler(e.svc)
	return testutil.Router(p, func(r chi.Router) { h.Routes(r) })
}

var ctx = context.Background()

func TestListOwnership(t *testing.T) {
	e := newEnv()
	it, err := e.svc.CreateItem(ctx, e.alice, CreateItemRequest{List: ListShopping, Title: "молоко"})
	if err != nil || it.OwnerID != e.alice.UserID {
		t.Fatalf("%+v %v", it, err)
	}
	done := true
	if _, err := e.svc.UpdateItem(ctx, e.bob, it.ID, UpdateItemRequest{Done: &done}); !apperr.Is(err, "not_found") {
		t.Fatalf("foreign update: %v", err)
	}
	if err := e.svc.DeleteItem(ctx, e.bob, it.ID); !apperr.Is(err, "not_found") {
		t.Fatalf("foreign delete: %v", err)
	}
	if _, err := e.svc.UpdateItem(ctx, e.admin, it.ID, UpdateItemRequest{Done: &done}); err != nil {
		t.Fatalf("admin update: %v", err)
	}
	if err := e.svc.DeleteItem(ctx, e.alice, it.ID); err != nil {
		t.Fatal(err)
	}
	want := []string{"assistant.list.add", "assistant.list.update", "assistant.list.delete"}
	if got := e.audit.Actions(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("audit=%v want %v", got, want)
	}
}

func TestListCRUDAndFilter(t *testing.T) {
	e := newEnv()
	a, _ := e.svc.CreateItem(ctx, e.alice, CreateItemRequest{List: ListShopping, Title: "молоко"})
	_, _ = e.svc.CreateItem(ctx, e.alice, CreateItemRequest{List: ListShopping, Title: "хлеб"})
	_, _ = e.svc.CreateItem(ctx, e.alice, CreateItemRequest{List: ListTodo, Title: "позвонить"})
	done := true
	if _, err := e.svc.UpdateItem(ctx, e.alice, a.ID, UpdateItemRequest{Done: &done}); err != nil {
		t.Fatal(err)
	}
	active, _ := e.svc.ListItems(ctx, e.alice, ListShopping, false)
	if len(active) != 1 || active[0].Title != "хлеб" {
		t.Fatalf("active filter: %+v", active)
	}
	all, _ := e.svc.ListItems(ctx, e.alice, ListShopping, true)
	if len(all) != 2 {
		t.Fatalf("include_done: %d", len(all))
	}
	todo, _ := e.svc.ListItems(ctx, e.alice, ListTodo, false)
	if len(todo) != 1 {
		t.Fatalf("todo list: %d", len(todo))
	}
	if _, err := e.svc.ListItems(ctx, e.alice, "bogus", false); !apperr.Is(err, "validation_failed") {
		t.Fatalf("bad list: %v", err)
	}
}

func TestHTTPLists(t *testing.T) {
	e := newEnv()
	h := e.router(e.alice)
	rec := testutil.Do(t, h, "POST", "/assistant/lists/", map[string]string{"list": "shopping", "title": "  молоко  "})
	testutil.Want(t, rec, http.StatusCreated)
	it := testutil.Decode[ListItem](t, rec)
	if it.Title != "молоко" || it.List != "shopping" {
		t.Fatalf("%+v", it)
	}
	testutil.Want(t, testutil.Do(t, h, "GET", "/assistant/lists/shopping", nil), http.StatusOK)
	rec = testutil.Do(t, h, "PATCH", "/assistant/lists/"+it.ID.String(), map[string]bool{"done": true})
	testutil.Want(t, rec, http.StatusOK)
	if got := testutil.Decode[ListItem](t, rec); !got.Done {
		t.Fatalf("done not set: %+v", got)
	}
	testutil.Want(t, testutil.Do(t, h, "DELETE", "/assistant/lists/"+it.ID.String(), nil), http.StatusNoContent)
	// validation + guards
	testutil.Want(t, testutil.Do(t, h, "POST", "/assistant/lists/", map[string]string{"list": "shopping", "title": ""}), http.StatusUnprocessableEntity)
	testutil.Want(t, testutil.Do(t, e.router(nil), "GET", "/assistant/lists/shopping", nil), http.StatusUnauthorized)
	testutil.Want(t, testutil.Do(t, e.router(reqctx.NewPrincipal(uuid.New(), "n@e.com")), "POST", "/assistant/lists/", map[string]string{"list": "todo", "title": "x"}), http.StatusForbidden)
}

func TestHTTPAdminGuards(t *testing.T) {
	e := newEnv()
	// alice has only read/write, not read:any → admin endpoints forbidden.
	testutil.Want(t, testutil.Do(t, e.router(e.alice), "GET", "/assistant/admin/users", nil), http.StatusForbidden)
	testutil.Want(t, testutil.Do(t, e.router(e.alice), "GET", "/assistant/admin/stats", nil), http.StatusForbidden)
	// admin holds read:any → allowed.
	testutil.Want(t, testutil.Do(t, e.router(e.admin), "GET", "/assistant/admin/users", nil), http.StatusOK)
	testutil.Want(t, testutil.Do(t, e.router(e.admin), "GET", "/assistant/admin/stats", nil), http.StatusOK)
	// unauthenticated → 401.
	testutil.Want(t, testutil.Do(t, e.router(nil), "GET", "/assistant/admin/users", nil), http.StatusUnauthorized)
}

func TestIMAPConnectionValidationAndPermissions(t *testing.T) {
	e := newEnv()
	path := "/assistant/imap"
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		testutil.Want(t, testutil.Do(t, e.router(nil), method, path, nil), 401)
		testutil.Want(t, testutil.Do(t, e.router(reqctx.NewPrincipal(uuid.New(), "x@test.org")), method, path, nil), 403)
	}
	for _, body := range []imapLogin{{"localhost", "user@example.org", "test"}, {"google", "bad", "test"}, {"yandex", "user@example.org", ""}} {
		testutil.Want(t, testutil.Do(t, e.router(e.alice), "PUT", path, body), 400)
	}
}
