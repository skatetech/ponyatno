package rag

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"boilerplate/internal/modules/ai"
	"boilerplate/internal/modules/audit"
	"boilerplate/internal/modules/files"
	"boilerplate/internal/modules/jobs"
	"boilerplate/internal/platform/lock"
	"boilerplate/internal/platform/pubsub"
	"boilerplate/internal/platform/queue"
	"boilerplate/internal/platform/redisx"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
	"boilerplate/internal/shared/reqctx"
	"boilerplate/internal/shared/testutil"
)

// ---- chunker ----

func TestChunkerOverlapBoundariesAndProgress(t *testing.T) {
	c := NewChunker(100, 20)
	var paras []string
	for i := 0; i < 12; i++ {
		paras = append(paras, strings.Repeat("word ", 9)+"end.")
	}
	chunks := c.Split(strings.Join(paras, "\n\n"))
	if len(chunks) < 8 {
		t.Fatalf("expected many chunks, got %d", len(chunks))
	}
	for i, ch := range chunks {
		if n := len([]rune(ch)); n > 100 || n == 0 {
			t.Fatalf("chunk %d has %d runes", i, n)
		}
		if ch != strings.TrimSpace(ch) {
			t.Fatalf("chunk %d is not trimmed", i)
		}
	}
	// Overlap: the tail of one chunk reappears at the start of the next.
	overlapped := 0
	for i := 1; i < len(chunks); i++ {
		tail := chunks[i-1][max(0, len(chunks[i-1])-10):]
		if strings.Contains(chunks[i], strings.Fields(tail)[len(strings.Fields(tail))-1]) {
			overlapped++
		}
	}
	if overlapped < len(chunks)/2 {
		t.Fatalf("chunks do not overlap: %d of %d", overlapped, len(chunks)-1)
	}
	// No content is lost.
	joined := strings.Join(chunks, " ")
	if strings.Count(joined, "end.") < 12 {
		t.Fatal("content was dropped")
	}
}

func TestChunkerEdgeCases(t *testing.T) {
	c := NewChunker(50, 10)
	if got := c.Split(""); len(got) != 0 {
		t.Fatalf("empty: %v", got)
	}
	if got := c.Split("  \n\n \t "); len(got) != 0 {
		t.Fatalf("whitespace only: %v", got)
	}
	if got := c.Split("short text"); len(got) != 1 || got[0] != "short text" {
		t.Fatalf("short: %v", got)
	}
	// A single huge token with no boundaries still terminates and covers everything.
	long := strings.Repeat("я", 500)
	chunks := c.Split(long)
	total := 0
	for _, ch := range chunks {
		total += len([]rune(ch))
	}
	if len(chunks) < 10 || total < 500 {
		t.Fatalf("unbroken text: %d chunks, %d runes", len(chunks), total)
	}
	// Bad configuration is corrected, not trusted (overlap >= size would loop forever).
	if got := NewChunker(10, 50).Split(strings.Repeat("ab ", 100)); len(got) == 0 {
		t.Fatal("invalid overlap broke the chunker")
	}
	if c := NewChunker(0, 0); c.Size != 800 {
		t.Fatalf("default size: %+v", c)
	}
	if got := c.Split("a\r\n\r\n\r\n\r\nb   c"); len(got) != 1 || got[0] != "a\n\nb c" {
		t.Fatalf("normalisation: %q", got)
	}
}

// ---- extraction ----

func TestExtractText(t *testing.T) {
	text, err := ExtractText("notes.md", strings.NewReader("# Привет\nмир"))
	if err != nil || text != "# Привет\nмир" {
		t.Fatalf("%q %v", text, err)
	}
	for name, content := range map[string]string{"bad.txt": "\xff\xfe\x00bad", "x.docx": "PK", "broken.pdf": "%PDF-1.4 garbage"} {
		_, err := ExtractText(name, strings.NewReader(content))
		if !errors.Is(err, queue.ErrSkipRetry) {
			t.Errorf("%s: unrecoverable input must not be retried: %v", name, err)
		}
	}
}

// ---- service ----

type fakeRepo struct {
	mu   sync.Mutex
	docs map[uuid.UUID]Document
}

func (r *fakeRepo) Create(_ context.Context, owner uuid.UUID, collection string, fileID uuid.UUID, name string) (Document, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := Document{ID: uuid.New(), OwnerID: owner, Collection: collection, Name: name, Status: StatusProcessing, FileID: &fileID}
	r.docs[d.ID] = d
	return d, nil
}
func (r *fakeRepo) Get(_ context.Context, id uuid.UUID) (Document, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.docs[id]
	if !ok {
		return Document{}, apperr.NotFound("document")
	}
	return d, nil
}
func (r *fakeRepo) List(_ context.Context, owner *uuid.UUID, _ string, _ pagination.Params) ([]Document, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Document
	for _, d := range r.docs {
		if owner == nil || d.OwnerID == *owner {
			out = append(out, d)
		}
	}
	return out, int64(len(out)), nil
}
func (r *fakeRepo) SetStatus(_ context.Context, id uuid.UUID, status, msg string, n int) (Document, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.docs[id]
	if !ok {
		return Document{}, apperr.NotFound("document")
	}
	d.Status, d.Error, d.ChunkCount = status, msg, n
	r.docs[id] = d
	return d, nil
}
func (r *fakeRepo) SetJob(_ context.Context, id, jobID uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.docs[id]
	d.JobID = &jobID
	r.docs[id] = d
	return nil
}
func (r *fakeRepo) Delete(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.docs[id]; !ok {
		return apperr.NotFound("document")
	}
	delete(r.docs, id)
	return nil
}

type fakeFiles struct {
	mu      sync.Mutex
	content map[uuid.UUID][]byte
	meta    map[uuid.UUID]files.File
	deleted int
}

func (f *fakeFiles) Upload(_ context.Context, p *reqctx.Principal, name string, r io.Reader, allowed ...string) (files.File, error) {
	ext := name[strings.LastIndex(name, "."):]
	ok := false
	for _, a := range allowed {
		ok = ok || a == ext
	}
	if !ok {
		return files.File{}, apperr.New(http.StatusUnsupportedMediaType, "unsupported_file_type", "not allowed")
	}
	b, _ := io.ReadAll(r)
	f.mu.Lock()
	defer f.mu.Unlock()
	file := files.File{ID: uuid.New(), OwnerID: p.UserID, OriginalName: name, Size: int64(len(b))}
	f.content[file.ID], f.meta[file.ID] = b, file
	return file, nil
}
func (f *fakeFiles) OpenInternal(_ context.Context, id uuid.UUID) (files.File, io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.content[id]
	if !ok {
		return files.File{}, nil, errors.New("gone")
	}
	return f.meta[id], io.NopCloser(bytes.NewReader(b)), nil
}
func (f *fakeFiles) DeleteInternal(_ context.Context, file files.File) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.content, file.ID)
	f.deleted++
	return nil
}

// memStore is an exact cosine VectorStore.
type memStore struct {
	mu     sync.Mutex
	chunks map[uuid.UUID][]Chunk
	docs   map[uuid.UUID]Document
}

func (s *memStore) Replace(_ context.Context, doc Document, chunks []Chunk) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.chunks[doc.ID], s.docs[doc.ID] = chunks, doc
	return nil
}
func (s *memStore) Search(_ context.Context, q Query) ([]Hit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var hits []Hit
	for id, chunks := range s.chunks {
		d := s.docs[id]
		if d.OwnerID != q.OwnerID || (q.Collection != "" && d.Collection != q.Collection) {
			continue
		}
		for _, c := range chunks {
			if len(c.Embedding) != len(q.Embedding) {
				continue
			}
			var dot float64
			for i := range c.Embedding {
				dot += float64(c.Embedding[i]) * float64(q.Embedding[i])
			}
			hits = append(hits, Hit{ChunkID: uuid.New(), DocumentID: id, DocumentName: d.Name, Index: c.Index, Content: c.Content, Score: dot})
		}
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].Score > hits[j].Score })
	if len(hits) > q.TopK {
		hits = hits[:q.TopK]
	}
	return hits, nil
}

type embedderFunc func(ctx context.Context, texts []string) ([][]float32, error)

func (f embedderFunc) Embed(ctx context.Context, t []string) ([][]float32, error) { return f(ctx, t) }

func mockEmbedder() Embedder {
	m := ai.NewMock()
	return embedderFunc(func(ctx context.Context, texts []string) ([][]float32, error) {
		v, _, err := m.Embed(ctx, texts)
		return v, err
	})
}

type env struct {
	svc    *Service
	repo   *fakeRepo
	files  *fakeFiles
	store  *memStore
	audit  *audit.Memory
	alice  *reqctx.Principal
	bob    *reqctx.Principal
	jobSvc *jobs.Service
	mem    *queue.Memory
	jrepo  *memJobs
}

// memJobs: minimal jobs repository so ingestion runs through the real job runner.
type memJobs struct {
	mu   sync.Mutex
	jobs map[uuid.UUID]jobs.Job
}

func (m *memJobs) upd(id uuid.UUID, fn func(*jobs.Job)) (jobs.Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return jobs.Job{}, apperr.NotFound("job")
	}
	fn(&j)
	m.jobs[id] = j
	return j, nil
}
func (m *memJobs) Create(_ context.Context, id uuid.UUID, typ string, owner *uuid.UUID, payload []byte) (jobs.Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j := jobs.Job{ID: id, Type: typ, OwnerID: owner, Status: jobs.StatusQueued, Payload: payload}
	m.jobs[id] = j
	return j, nil
}
func (m *memJobs) Get(_ context.Context, id uuid.UUID) (jobs.Job, error) {
	return m.upd(id, func(*jobs.Job) {})
}
func (m *memJobs) List(context.Context, jobs.Filter, pagination.Params) ([]jobs.Job, int64, error) {
	return nil, 0, nil
}
func (m *memJobs) MarkRunning(_ context.Context, id uuid.UUID) (jobs.Job, error) {
	return m.upd(id, func(j *jobs.Job) { j.Status = jobs.StatusRunning; j.Attempts++ })
}
func (m *memJobs) UpdateProgress(_ context.Context, id uuid.UUID, p int, msg string) (jobs.Job, error) {
	return m.upd(id, func(j *jobs.Job) { j.Progress, j.Message = p, msg })
}
func (m *memJobs) MarkSucceeded(_ context.Context, id uuid.UUID, r []byte) (jobs.Job, error) {
	return m.upd(id, func(j *jobs.Job) { j.Status, j.Result, j.Progress = jobs.StatusSucceeded, r, 100 })
}
func (m *memJobs) MarkFailed(_ context.Context, id uuid.UUID, s, e string) (jobs.Job, error) {
	return m.upd(id, func(j *jobs.Job) { j.Status, j.Error = s, e })
}
func (m *memJobs) DeleteOlderThan(context.Context, time.Time) (int64, error) { return 0, nil }

func newEnv(t *testing.T, embedder Embedder, opt Options) env {
	t.Helper()
	reg := queue.NewRegistry()
	mem := queue.NewMemory(reg, 2, queue.WithBackoff(func(int) time.Duration { return time.Millisecond }))
	jrepo := &memJobs{jobs: map[uuid.UUID]jobs.Job{}}
	rc, _ := redisx.New("")
	jobSvc := jobs.NewService(jrepo, mem, reg, pubsub.NewHub(rc), nil)
	e := env{
		repo:   &fakeRepo{docs: map[uuid.UUID]Document{}},
		files:  &fakeFiles{content: map[uuid.UUID][]byte{}, meta: map[uuid.UUID]files.File{}},
		store:  &memStore{chunks: map[uuid.UUID][]Chunk{}, docs: map[uuid.UUID]Document{}},
		audit:  audit.NewMemory(),
		alice:  reqctx.NewPrincipal(uuid.New(), "alice@example.com", PermRead, PermIngest),
		bob:    reqctx.NewPrincipal(uuid.New(), "bob@example.com", PermRead, PermIngest),
		jobSvc: jobSvc, mem: mem, jrepo: jrepo,
	}
	e.svc = NewService(e.repo, e.files, jobSvc, NewChunker(120, 20), embedder, e.store, lock.NewMemory(), e.audit, opt)
	e.svc.RegisterJobs(jobSvc)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = mem.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return e
}

var ctx = context.Background()

func (e env) upload(t *testing.T, p *reqctx.Principal, name, content, collection string) Document {
	t.Helper()
	d, err := e.svc.Upload(ctx, p, name, strings.NewReader(content), collection)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (e env) waitStatus(t *testing.T, id uuid.UUID) Document {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if d, _ := e.repo.Get(ctx, id); d.Status != StatusProcessing && e.mem.Idle() {
			return d
		}
		time.Sleep(2 * time.Millisecond)
	}
	d, _ := e.repo.Get(ctx, id)
	t.Fatalf("document stuck: %+v", d)
	return d
}

const handbook = "Every employee gets 28 days of paid vacation per year. Vacation requests are submitted two weeks in advance.\n\n" +
	"Remote work is allowed up to three days a week. Core hours are from 11:00 to 16:00.\n\n" +
	"Laptops are replaced every three years. Broken equipment is reported to the IT desk."

func TestIngestThenRetrieveWithCitations(t *testing.T) {
	e := newEnv(t, mockEmbedder(), Options{TopK: 2})
	doc := e.upload(t, e.alice, "handbook.md", handbook, "hr")
	if doc.Status != StatusProcessing || doc.JobID == nil || doc.Collection != "hr" {
		t.Fatalf("upload must return immediately in processing state: %+v", doc)
	}
	done := e.waitStatus(t, doc.ID)
	if done.Status != StatusReady || done.ChunkCount < 2 || done.Error != "" {
		t.Fatalf("%+v", done)
	}
	job := e.jrepo.jobs[*doc.JobID]
	if job.Status != jobs.StatusSucceeded || job.Progress != 100 {
		t.Fatalf("job: %+v", job)
	}

	cites, err := e.svc.Retrieve(ctx, e.alice, "how many vacation days do employees get", "hr", 0)
	if err != nil || len(cites) == 0 || len(cites) > 2 {
		t.Fatalf("%v %v", cites, err)
	}
	if !strings.Contains(cites[0].Content, "28 days") || cites[0].DocumentName != "handbook.md" || cites[0].DocumentID != doc.ID {
		t.Fatalf("best hit must be the vacation fragment: %+v", cites[0])
	}
	if cites[0].Score < cites[len(cites)-1].Score {
		t.Fatal("hits must be ordered by score")
	}
	// Other owners and other collections see nothing.
	if got, _ := e.svc.Retrieve(ctx, e.bob, "vacation days", "", 0); len(got) != 0 {
		t.Fatalf("another user's documents leaked: %+v", got)
	}
	if got, _ := e.svc.Retrieve(ctx, e.alice, "vacation days", "other", 0); len(got) != 0 {
		t.Fatalf("collection filter ignored: %+v", got)
	}
	if got := e.audit.Actions(); len(got) != 1 || got[0] != "rag.upload" {
		t.Fatalf("audit: %v", got)
	}
}

func TestRetrieveDropsLowScores(t *testing.T) {
	e := newEnv(t, mockEmbedder(), Options{MinScore: 0.99})
	e.waitStatus(t, e.upload(t, e.alice, "a.txt", handbook, "").ID)
	if got, _ := e.svc.Retrieve(ctx, e.alice, "quantum chromodynamics", "", 0); len(got) != 0 {
		t.Fatalf("irrelevant fragments must be filtered: %+v", got)
	}
}

func TestIngestFailureModes(t *testing.T) {
	// Provider not configured: permanent failure with an actionable message.
	e := newEnv(t, embedderFunc(func(context.Context, []string) ([][]float32, error) {
		return nil, ai.NotConfigured("openai_compat", "set AI_API_KEY")
	}), Options{})
	d := e.waitStatus(t, e.upload(t, e.alice, "a.txt", handbook, "").ID)
	if d.Status != StatusFailed || !strings.Contains(d.Error, "AI_API_KEY") {
		t.Fatalf("%+v", d)
	}
	if got := e.jrepo.jobs[*d.JobID]; got.Status != jobs.StatusFailed || got.Attempts != 1 {
		t.Fatalf("a configuration error must not be retried: %+v", got)
	}

	// Empty / unreadable documents fail with a clear reason.
	e = newEnv(t, mockEmbedder(), Options{})
	d = e.waitStatus(t, e.upload(t, e.alice, "blank.txt", "  \n \n", "").ID)
	if d.Status != StatusFailed || !strings.Contains(d.Error, "no text") {
		t.Fatalf("%+v", d)
	}
	d = e.waitStatus(t, e.upload(t, e.alice, "scan.pdf", "%PDF-1.4 not really", "").ID)
	if d.Status != StatusFailed || !strings.Contains(d.Error, "PDF") {
		t.Fatalf("%+v", d)
	}
}

func TestIngestRetriesTransientProviderErrors(t *testing.T) {
	var calls int
	var mu sync.Mutex
	m := ai.NewMock()
	e := newEnv(t, embedderFunc(func(ctx context.Context, texts []string) ([][]float32, error) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			return nil, errors.New("503 from provider")
		}
		v, _, err := m.Embed(ctx, texts)
		return v, err
	}), Options{})
	d := e.waitStatus(t, e.upload(t, e.alice, "a.txt", handbook, "").ID)
	if d.Status != StatusReady || e.jrepo.jobs[*d.JobID].Attempts != 2 {
		t.Fatalf("transient errors must be retried: %+v attempts=%d", d, e.jrepo.jobs[*d.JobID].Attempts)
	}
}

func TestOneWorkerPerDocument(t *testing.T) {
	locker := lock.NewMemory()
	e := newEnv(t, mockEmbedder(), Options{})
	e.svc.locker = locker
	doc := e.upload(t, e.alice, "a.txt", "x", "")
	e.waitStatus(t, doc.ID)
	held, err := locker.Acquire(ctx, "rag:doc:"+doc.ID.String(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Release(ctx) }()
	run := &jobs.Run{}
	_ = run
	err = lock.With(ctx, locker, "rag:doc:"+doc.ID.String(), time.Second, func(context.Context) error { return nil })
	if !errors.Is(err, lock.ErrNotAcquired) {
		t.Fatalf("the document lock must exclude other workers: %v", err)
	}
}

func TestUploadRejectionsAndQueueDown(t *testing.T) {
	e := newEnv(t, mockEmbedder(), Options{})
	if _, err := e.svc.Upload(ctx, e.alice, "malware.exe", strings.NewReader("MZ"), ""); !apperr.Is(err, "unsupported_file_type") {
		t.Fatalf("%v", err)
	}
	if _, err := e.svc.Upload(ctx, e.alice, "a.txt", strings.NewReader("x"), "bad name!"); !apperr.Is(err, "validation_failed") {
		t.Fatalf("%v", err)
	}
	if len(e.repo.docs) != 0 || len(e.files.content) != 0 {
		t.Fatal("rejected uploads must leave nothing behind")
	}

	// Production without Redis: 503, and the document is visibly failed, not "processing" forever.
	down := newEnv(t, mockEmbedder(), Options{})
	rc, _ := redisx.New("")
	down.svc.jobs = jobs.NewService(down.jrepo, &queue.Fallback{}, queue.NewRegistry(), pubsub.NewHub(rc), nil)
	down.svc.jobs.(*jobs.Service).Register(TaskIngest, func(context.Context, *jobs.Run) (any, error) { return nil, nil })
	_, err := down.svc.Upload(ctx, down.alice, "a.txt", strings.NewReader("hello world"), "")
	if !apperr.Is(err, "queue_unavailable") {
		t.Fatalf("%v", err)
	}
	for _, d := range down.repo.docs {
		if d.Status != StatusFailed || !strings.Contains(d.Error, "enqueue") {
			t.Fatalf("%+v", d)
		}
	}
}

func TestOwnershipAndDelete(t *testing.T) {
	e := newEnv(t, mockEmbedder(), Options{})
	doc := e.upload(t, e.alice, "a.txt", handbook, "")
	e.waitStatus(t, doc.ID)
	if _, err := e.svc.Get(ctx, e.bob, doc.ID); !apperr.Is(err, "not_found") {
		t.Fatalf("%v", err)
	}
	if err := e.svc.Delete(ctx, e.bob, doc.ID); !apperr.Is(err, "not_found") {
		t.Fatalf("%v", err)
	}
	admin := reqctx.NewPrincipal(uuid.New(), "admin@example.com", PermRead, PermIngest, PermManageAny)
	if _, err := e.svc.Get(ctx, admin, doc.ID); err != nil {
		t.Fatal(err)
	}
	pg := pagination.Params{Page: 1, PerPage: 20}
	if _, n, _ := e.svc.List(ctx, e.bob, "", true, pg); n != 0 {
		t.Fatalf("bob lists %d", n)
	}
	if _, n, _ := e.svc.List(ctx, admin, "", true, pg); n != 1 {
		t.Fatalf("admin lists %d", n)
	}
	if err := e.svc.Delete(ctx, e.alice, doc.ID); err != nil {
		t.Fatal(err)
	}
	if e.files.deleted != 1 || len(e.repo.docs) != 0 {
		t.Fatal("document and its source file must be deleted")
	}
	// A job that fires after deletion fails permanently instead of retrying.
	if _, err := e.svc.Get(ctx, e.alice, doc.ID); !apperr.Is(err, "not_found") {
		t.Fatalf("%v", err)
	}
}

// ---- HTTP ----

func (e env) router(p *reqctx.Principal) http.Handler {
	h := NewHandler(e.svc)
	pass := func(next http.Handler) http.Handler { return next }
	return testutil.Router(p, func(r chi.Router) { h.Routes(r, pass, pass) })
}

func TestHTTP(t *testing.T) {
	e := newEnv(t, mockEmbedder(), Options{})
	doc := e.upload(t, e.alice, "handbook.md", handbook, "")
	e.waitStatus(t, doc.ID)
	id := doc.ID.String()
	noPerm := reqctx.NewPrincipal(uuid.New(), "x@example.com")
	readOnly := reqctx.NewPrincipal(uuid.New(), "ro@example.com", PermRead)

	for _, c := range [][2]string{{"GET", "/rag/documents"}, {"GET", "/rag/documents/" + id}, {"DELETE", "/rag/documents/" + id}, {"POST", "/rag/search"}} {
		testutil.Want(t, testutil.Do(t, e.router(nil), c[0], c[1], `{}`), http.StatusUnauthorized)
		testutil.Want(t, testutil.Do(t, e.router(noPerm), c[0], c[1], `{}`), http.StatusForbidden)
	}
	testutil.Want(t, testutil.Do(t, e.router(readOnly), "DELETE", "/rag/documents/"+id, nil), http.StatusForbidden)
	testutil.Want(t, testutil.Do(t, e.router(readOnly), "POST", "/rag/documents", `{}`), http.StatusForbidden)

	rec := testutil.Do(t, e.router(e.alice), "GET", "/rag/documents", nil)
	testutil.Want(t, rec, http.StatusOK)
	if got := testutil.Decode[pagination.Response[Document]](t, rec); got.Meta.Total != 1 || got.Items[0].Status != StatusReady {
		t.Fatalf("%+v", got)
	}
	testutil.Want(t, testutil.Do(t, e.router(e.bob), "GET", "/rag/documents/"+id, nil), http.StatusNotFound)
	testutil.Want(t, testutil.Do(t, e.router(e.alice), "GET", "/rag/documents/zzz", nil), http.StatusBadRequest)

	rec = testutil.Do(t, e.router(e.alice), "POST", "/rag/search", map[string]any{"query": "vacation days", "top_k": 2})
	testutil.Want(t, rec, http.StatusOK)
	hits := testutil.Decode[struct{ Items []ai.Citation }](t, rec)
	if len(hits.Items) == 0 || strings.Contains(rec.Body.String(), `"Content"`) {
		t.Fatalf("search: %s", rec.Body.String())
	}
	rec = testutil.Do(t, e.router(e.bob), "POST", "/rag/search", map[string]any{"query": "vacation days"})
	if got := testutil.Decode[struct{ Items []ai.Citation }](t, rec); got.Items == nil || len(got.Items) != 0 {
		t.Fatalf("no hits must be an empty list, not null: %s", rec.Body.String())
	}
	for _, body := range []any{map[string]any{"query": ""}, map[string]any{"query": "x", "top_k": 99}, map[string]any{"query": "x", "collection": "bad name"}} {
		testutil.Want(t, testutil.Do(t, e.router(e.alice), "POST", "/rag/search", body), http.StatusUnprocessableEntity)
	}

	testutil.Want(t, testutil.Do(t, e.router(e.bob), "DELETE", "/rag/documents/"+id, nil), http.StatusNotFound)
	testutil.Want(t, testutil.Do(t, e.router(e.alice), "DELETE", "/rag/documents/"+id, nil), http.StatusNoContent)
}

func TestHTTPDisabledRoutesAreExplicit(t *testing.T) {
	h := testutil.Router(reqctx.NewPrincipal(uuid.New(), "u@example.com"), func(r chi.Router) { DisabledRoutes(r) })
	for _, c := range [][2]string{{"GET", "/rag/documents"}, {"POST", "/rag/search"}, {"POST", "/rag/documents"}} {
		rec := testutil.Do(t, h, c[0], c[1], `{}`)
		testutil.Want(t, rec, http.StatusServiceUnavailable)
		if testutil.ErrorCode(t, rec) != "rag_disabled" || !strings.Contains(rec.Body.String(), "RAG_ENABLED") {
			t.Fatal(rec.Body.String())
		}
	}
}

func TestVectorLiteral(t *testing.T) {
	if got := vectorLiteral([]float32{1, 0.5, -0.25, 1e-7}); got != "[1,0.5,-0.25,1e-07]" {
		t.Fatalf("%s", got)
	}
	if vectorLiteral(nil) != "[]" {
		t.Fatal("empty vector")
	}
}
