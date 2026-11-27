package rag

import (
	"bytes"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"

	"boilerplate/internal/platform/queue"
)

// maxExtractBytes bounds memory for one document.
const maxExtractBytes = 64 << 20

// ExtractText returns the plain text of a .txt, .md or .pdf file.
// Errors that cannot be fixed by retrying wrap queue.ErrSkipRetry.
func ExtractText(name string, r io.Reader) (string, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxExtractBytes+1))
	if err != nil {
		return "", err
	}
	if len(raw) > maxExtractBytes {
		return "", fmt.Errorf("%w: document is too large to index", queue.ErrSkipRetry)
	}
	switch ext := strings.ToLower(filepath.Ext(name)); ext {
	case ".txt", ".md":
		if !utf8.Valid(raw) {
			return "", fmt.Errorf("%w: file is not valid UTF-8 text", queue.ErrSkipRetry)
		}
		return string(raw), nil
	case ".pdf":
		return extractPDF(raw)
	default:
		return "", fmt.Errorf("%w: unsupported document type %q", queue.ErrSkipRetry, ext)
	}
}

func extractPDF(raw []byte) (text string, err error) {
	// The PDF parser panics on some malformed files.
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("%w: cannot parse PDF: %v", queue.ErrSkipRetry, rec)
		}
	}()
	reader, err := pdf.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", fmt.Errorf("%w: cannot parse PDF: %w", queue.ErrSkipRetry, err)
	}
	plain, err := reader.GetPlainText()
	if err != nil {
		return "", fmt.Errorf("%w: cannot read PDF text: %w", queue.ErrSkipRetry, err)
	}
	b, err := io.ReadAll(io.LimitReader(plain, maxExtractBytes))
	if err != nil {
		return "", err
	}
	return string(b), nil
}
