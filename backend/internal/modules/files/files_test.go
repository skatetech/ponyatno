package files

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
	"boilerplate/internal/shared/reqctx"
	"boilerplate/internal/shared/testutil"
)

type fakeRepo struct {
	mu    sync.Mutex
	files map[uuid.UUID]File
}

func (r *fakeRepo) Create(_ context.Context, f File) (File, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.files[f.ID] = f
	return f, nil
}

func (r *fakeRepo) Get(_ context.Context, id uuid.UUID) (File, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f, ok := r.files[id]
	if !ok {
		return File{}, apperr.NotFound("file")
	}
	return f, nil
}

func (r *fakeRepo) List(_ context.Context, owner *uuid.UUID, _ pagination.Params) ([]File, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []File
	for _, f := range r.files {
		if owner == nil || f.OwnerID == *owner {
			out = append(out, f)
		}
	}
	return out, int64(len(out)), nil
}

func (r *fakeRepo) Delete(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.files, id)
	return nil
}

type env struct {
	svc   *Service
	dir   string
	audit *audit.Memory
	alice *reqctx.Principal
	bob   *reqctx.Principal
	admin *reqctx.Principal
}

func newEnv(t *testing.T, maxSize int64) env {
	t.Helper()
	dir := t.TempDir()
	st, err := NewLocalStorage(dir)
	if err != nil {
		t.Fatal(err)
	}
	rec := audit.NewMemory()
	return env{
		svc: NewService(&fakeRepo{files: map[uuid.UUID]File{}}, st, rec, maxSize), dir: dir, audit: rec,
		alice: reqctx.NewPrincipal(uuid.New(), "a@example.com", PermUpload),
		bob:   reqctx.NewPrincipal(uuid.New(), "b@example.com", PermUpload),
		admin: reqctx.NewPrincipal(uuid.New(), "admin@example.com", PermUpload, PermManageAny),
	}
}

var ctx = context.Background()

func TestUploadStoresUnderServerGeneratedName(t *testing.T) {
	e := newEnv(t, 1<<20)
	f, err := e.svc.Upload(ctx, e.alice, `..\..\evil/../../My Notes.TXT`, strings.NewReader("hello world"))
	if err != nil {
		t.Fatal(err)
	}
	if f.OriginalName != "My Notes.TXT" || f.Size != 11 || f.Mime != "text/plain; charset=utf-8" || len(f.SHA256) != 64 {
		t.Fatalf("%+v", f)
	}
	if f.StorageKey != f.ID.String()+".txt" {
		t.Fatalf("storage key must be server generated, got %q", f.StorageKey)
	}
	entries, _ := os.ReadDir(e.dir)
	if len(entries) != 1 || entries[0].Name() != f.StorageKey {
		t.Fatalf("unexpected files on disk: %v", entries)
	}
	_, rc, err := e.svc.Open(ctx, e.alice, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(b) != "hello world" {
		t.Fatalf("content = %q", b)
	}
	if got := e.audit.Actions(); len(got) != 1 || got[0] != "files.upload" {
		t.Fatalf("audit = %v", got)
	}
}

func TestUploadRejections(t *testing.T) {
	e := newEnv(t, 64)
	png := "\x89PNG\r\n\x1a\n" + strings.Repeat("\x00", 32)
	cases := []struct {
		name, file, content, code string
	}{
		{"extension not whitelisted", "run.exe", "MZ...", "unsupported_file_type"},
		{"no extension", "README", "text", "unsupported_file_type"},
		{"html is not allowed", "page.html", "<html>", "unsupported_file_type"},
		{"binary disguised as text", "notes.txt", png, "unsupported_file_type"},
		{"text disguised as pdf", "doc.pdf", "just text", "unsupported_file_type"},
		{"text disguised as image", "pic.png", "just text", "unsupported_file_type"},
		{"empty", "empty.txt", "", "validation_failed"},
		{"too large", "big.txt", strings.Repeat("a", 65), "file_too_large"},
		{"missing name", "", "x", "validation_failed"},
	}
	for _, c := range cases {
		_, err := e.svc.Upload(ctx, e.alice, c.file, strings.NewReader(c.content))
		if !apperr.Is(err, c.code) {
			t.Errorf("%s: got %v, want %s", c.name, err, c.code)
		}
	}
	if entries, _ := os.ReadDir(e.dir); len(entries) != 0 {
		t.Fatalf("rejected uploads must leave nothing on disk: %v", entries)
	}
	// Exactly at the limit is fine; real PDFs and images pass.
	if _, err := e.svc.Upload(ctx, e.alice, "ok.txt", strings.NewReader(strings.Repeat("a", 64))); err != nil {
		t.Fatalf("file at the limit rejected: %v", err)
	}
	if _, err := e.svc.Upload(ctx, e.alice, "doc.pdf", strings.NewReader("%PDF-1.7\n...")); err != nil {
		t.Fatalf("pdf rejected: %v", err)
	}
	if _, err := e.svc.Upload(ctx, e.alice, "pic.png", strings.NewReader(png)); err != nil {
		t.Fatalf("png rejected: %v", err)
	}
	// The caller can narrow the whitelist (RAG accepts documents only).
	if _, err := e.svc.Upload(ctx, e.alice, "pic.png", strings.NewReader(png), ".txt", ".md", ".pdf"); !apperr.Is(err, "unsupported_file_type") {
		t.Fatalf("narrowed whitelist ignored: %v", err)
	}
	// Cyrillic text cut in the middle of a rune by the sniff window is still text.
	if _, err := e.svc.Upload(ctx, e.alice, "ru.md", strings.NewReader(strings.Repeat("я", 25))); err != nil {
		t.Fatalf("utf-8 text rejected: %v", err)
	}
}

func TestOwnership(t *testing.T) {
	e := newEnv(t, 1<<20)
	f, _ := e.svc.Upload(ctx, e.alice, "a.txt", strings.NewReader("secret"))
	if _, err := e.svc.Get(ctx, e.bob, f.ID); !apperr.Is(err, "not_found") {
		t.Fatalf("foreign get: %v", err)
	}
	if _, _, err := e.svc.Open(ctx, e.bob, f.ID); !apperr.Is(err, "not_found") {
		t.Fatalf("foreign open: %v", err)
	}
	if err := e.svc.Delete(ctx, e.bob, f.ID); !apperr.Is(err, "not_found") {
		t.Fatalf("foreign delete: %v", err)
	}
	if _, err := e.svc.Get(ctx, e.admin, f.ID); err != nil {
		t.Fatalf("files:manage:any: %v", err)
	}
	pg := pagination.Params{Page: 1, PerPage: 20}
	if _, n, _ := e.svc.List(ctx, e.bob, true, pg); n != 0 {
		t.Fatalf("bob lists %d", n)
	}
	if _, n, _ := e.svc.List(ctx, e.admin, true, pg); n != 1 {
		t.Fatalf("admin lists %d", n)
	}
	if err := e.svc.Delete(ctx, e.alice, f.ID); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(e.dir); len(entries) != 0 {
		t.Fatal("blob must be removed from disk")
	}
}

func TestLocalStorageRejectsTraversal(t *testing.T) {
	st, _ := NewLocalStorage(t.TempDir())
	for _, key := range []string{"../x", "a/b", "", ".hidden", "/etc/passwd", "a\x00b"} {
		if _, err := st.Save(ctx, key, strings.NewReader("x")); err == nil {
			t.Errorf("Save(%q) accepted", key)
		}
		if _, err := st.Open(ctx, key); err == nil {
			t.Errorf("Open(%q) accepted", key)
		}
		if err := st.Delete(ctx, key); err == nil {
			t.Errorf("Delete(%q) accepted", key)
		}
	}
	if _, err := st.Open(ctx, "missing.txt"); !errors.Is(err, ErrNotExist) {
		t.Fatalf("missing object: %v", err)
	}
	if err := st.Delete(ctx, "missing.txt"); err != nil {
		t.Fatalf("deleting a missing object is a no-op: %v", err)
	}
}

func multipartBody(t *testing.T, field, filename, content string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("collection", "docs")
	if field != "" {
		fw, _ := mw.CreateFormFile(field, filename)
		_, _ = fw.Write([]byte(content))
	}
	_ = mw.Close()
	return &buf, mw.FormDataContentType()
}

func TestHTTP(t *testing.T) {
	e := newEnv(t, 1<<20)
	router := func(p *reqctx.Principal) http.Handler {
		h := NewHandler(e.svc)
		return testutil.Router(p, func(r chi.Router) {
			h.Routes(r, func(next http.Handler) http.Handler { return next })
		})
	}
	upload := func(p *reqctx.Principal, field, name, content string) *httptest.ResponseRecorder {
		body, ct := multipartBody(t, field, name, content)
		req := httptest.NewRequest("POST", "/files/", body)
		req.Header.Set("Content-Type", ct)
		rec := httptest.NewRecorder()
		router(p).ServeHTTP(rec, req)
		return rec
	}
	testutil.Want(t, upload(nil, "file", "a.txt", "x"), http.StatusUnauthorized)
	testutil.Want(t, upload(reqctx.NewPrincipal(uuid.New(), "x@example.com"), "file", "a.txt", "x"), http.StatusForbidden)
	testutil.Want(t, upload(e.alice, "", "", ""), http.StatusUnprocessableEntity)
	testutil.Want(t, upload(e.alice, "file", "a.exe", "x"), http.StatusUnsupportedMediaType)
	testutil.Want(t, testutil.Do(t, router(e.alice), "POST", "/files/", map[string]string{"a": "b"}), http.StatusBadRequest)

	rec := upload(e.alice, "file", "report.md", "# Title")
	testutil.Want(t, rec, http.StatusCreated)
	f := testutil.Decode[File](t, rec)
	if strings.Contains(rec.Body.String(), "storage_key") {
		t.Fatal("storage key must not be exposed")
	}
	id := f.ID.String()

	rec = testutil.Do(t, router(e.alice), "GET", "/files/"+id+"/content", nil)
	testutil.Want(t, rec, http.StatusOK)
	if rec.Body.String() != "# Title" || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("download: %q %v", rec.Body.String(), rec.Header())
	}
	testutil.Want(t, testutil.Do(t, router(e.alice), "GET", "/files/"+id, nil), http.StatusOK)
	rec = testutil.Do(t, router(e.alice), "GET", "/files/", nil)
	if got := testutil.Decode[pagination.Response[File]](t, rec); got.Meta.Total != 1 {
		t.Fatalf("%+v", got)
	}
	for _, path := range []string{"/files/" + id, "/files/" + id + "/content"} {
		testutil.Want(t, testutil.Do(t, router(e.bob), "GET", path, nil), http.StatusNotFound)
	}
	testutil.Want(t, testutil.Do(t, router(e.bob), "DELETE", "/files/"+id, nil), http.StatusNotFound)
	testutil.Want(t, testutil.Do(t, router(e.alice), "GET", "/files/nope", nil), http.StatusBadRequest)
	testutil.Want(t, testutil.Do(t, router(e.alice), "DELETE", "/files/"+id, nil), http.StatusNoContent)
	testutil.Want(t, testutil.Do(t, router(e.alice), "GET", "/files/"+id, nil), http.StatusNotFound)
}
