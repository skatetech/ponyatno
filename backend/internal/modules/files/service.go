package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"boilerplate/internal/modules/audit"
	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/pagination"
	"boilerplate/internal/shared/reqctx"
)

type Repository interface {
	Create(ctx context.Context, f File) (File, error)
	Get(ctx context.Context, id uuid.UUID) (File, error)
	List(ctx context.Context, owner *uuid.UUID, p pagination.Params) ([]File, int64, error)
	Delete(ctx context.Context, id uuid.UUID) error
}

type Service struct {
	repo    Repository
	storage Storage
	audit   audit.Recorder
	maxSize int64
}

func NewService(repo Repository, storage Storage, rec audit.Recorder, maxSize int64) *Service {
	return &Service{repo: repo, storage: storage, audit: rec, maxSize: maxSize}
}

func (s *Service) MaxSize() int64 { return s.maxSize }

// Extensions returns the allowed upload extensions.
func Extensions() []string {
	out := make([]string, 0, len(allowed))
	for e := range allowed {
		out = append(out, e)
	}
	return out
}

// sniffOK checks that the content matches the declared extension, so a
// renamed executable cannot pass as a document.
func sniffOK(ext string, head []byte) bool {
	detected := http.DetectContentType(head)
	switch ext {
	case ".pdf":
		return bytes.HasPrefix(head, []byte("%PDF-"))
	case ".png":
		return detected == "image/png"
	case ".jpg", ".jpeg":
		return detected == "image/jpeg"
	default: // text formats
		return strings.HasPrefix(detected, "text/") && utf8.Valid(trimPartialRune(head))
	}
}

// trimPartialRune drops a multi-byte rune cut in half by the sniff window.
func trimPartialRune(b []byte) []byte {
	for i := 0; i < 3 && len(b) > 0; i++ {
		if r, size := utf8.DecodeLastRune(b); r != utf8.RuneError || size != 1 {
			break
		}
		b = b[:len(b)-1]
	}
	return b
}

// Upload validates type and size, stores the blob under a server-generated
// name and records metadata. allowedExt narrows the whitelist when non-empty.
func (s *Service) Upload(ctx context.Context, p *reqctx.Principal, name string, r io.Reader, allowedExt ...string) (File, error) {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "." || name == "/" || name == "" {
		return File{}, apperr.Validation(map[string]string{"file": "file name is required"})
	}
	if utf8.RuneCountInString(name) > 200 {
		return File{}, apperr.Validation(map[string]string{"file": "file name is too long"})
	}
	ext := strings.ToLower(filepath.Ext(name))
	mime, ok := allowed[ext]
	if ok && len(allowedExt) > 0 {
		ok = false
		for _, e := range allowedExt {
			if e == ext {
				ok = true
			}
		}
	}
	if !ok {
		return File{}, apperr.New(http.StatusUnsupportedMediaType, "unsupported_file_type",
			fmt.Sprintf("file type %q is not allowed", ext))
	}
	head := make([]byte, 512)
	n, err := io.ReadFull(r, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return File{}, tooLargeOr(err)
	}
	head = head[:n]
	if n == 0 {
		return File{}, apperr.Validation(map[string]string{"file": "file is empty"})
	}
	if !sniffOK(ext, head) {
		return File{}, apperr.New(http.StatusUnsupportedMediaType, "unsupported_file_type",
			"file content does not match its extension")
	}
	id := uuid.New()
	key := id.String() + ext
	hash := sha256.New()
	// LimitReader(+1) detects oversize without trusting Content-Length.
	body := io.TeeReader(io.LimitReader(io.MultiReader(bytes.NewReader(head), r), s.maxSize+1), hash)
	size, err := s.storage.Save(ctx, key, body)
	if err != nil {
		return File{}, tooLargeOr(err)
	}
	if size > s.maxSize {
		_ = s.storage.Delete(ctx, key)
		return File{}, apperr.New(http.StatusRequestEntityTooLarge, "file_too_large",
			fmt.Sprintf("file exceeds %d MB", s.maxSize>>20))
	}
	f, err := s.repo.Create(ctx, File{ID: id, OwnerID: p.UserID, StorageKey: key, OriginalName: name,
		Mime: mime, Size: size, SHA256: hex.EncodeToString(hash.Sum(nil))})
	if err != nil {
		_ = s.storage.Delete(ctx, key)
		return File{}, err
	}
	s.audit.Record(ctx, audit.Event{Action: "files.upload", ResourceType: "file", ResourceID: id.String(),
		Metadata: map[string]any{"name": name, "size": size, "mime": mime}})
	return f, nil
}

func tooLargeOr(err error) error {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return apperr.New(http.StatusRequestEntityTooLarge, "file_too_large", "upload is too large")
	}
	return err
}

func (s *Service) Get(ctx context.Context, p *reqctx.Principal, id uuid.UUID) (File, error) {
	f, err := s.repo.Get(ctx, id)
	if err != nil {
		return File{}, err
	}
	if f.OwnerID != p.UserID && !p.Can(PermManageAny) {
		return File{}, apperr.NotFound("file")
	}
	return f, nil
}

func (s *Service) List(ctx context.Context, p *reqctx.Principal, all bool, pg pagination.Params) ([]File, int64, error) {
	var owner *uuid.UUID
	if !all || !p.Can(PermManageAny) {
		owner = &p.UserID
	}
	return s.repo.List(ctx, owner, pg)
}

// Open returns the content after the access check.
func (s *Service) Open(ctx context.Context, p *reqctx.Principal, id uuid.UUID) (File, io.ReadCloser, error) {
	f, err := s.Get(ctx, p, id)
	if err != nil {
		return File{}, nil, err
	}
	rc, err := s.storage.Open(ctx, f.StorageKey)
	if errors.Is(err, ErrNotExist) {
		return File{}, nil, apperr.NotFound("file content")
	}
	return f, rc, err
}

// OpenInternal reads content without an access check (background workers).
func (s *Service) OpenInternal(ctx context.Context, id uuid.UUID) (File, io.ReadCloser, error) {
	f, err := s.repo.Get(ctx, id)
	if err != nil {
		return File{}, nil, err
	}
	rc, err := s.storage.Open(ctx, f.StorageKey)
	return f, rc, err
}

func (s *Service) Delete(ctx context.Context, p *reqctx.Principal, id uuid.UUID) error {
	f, err := s.Get(ctx, p, id)
	if err != nil {
		return err
	}
	return s.DeleteInternal(ctx, f)
}

// DeleteInternal removes a file after the caller has done its own access check.
func (s *Service) DeleteInternal(ctx context.Context, f File) error {
	if err := s.repo.Delete(ctx, f.ID); err != nil {
		return err
	}
	if err := s.storage.Delete(ctx, f.StorageKey); err != nil {
		return err
	}
	s.audit.Record(ctx, audit.Event{Action: "files.delete", ResourceType: "file", ResourceID: f.ID.String(),
		Metadata: map[string]any{"name": f.OriginalName}})
	return nil
}
