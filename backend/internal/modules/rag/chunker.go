package rag

import (
	"strings"
	"unicode"
)

// RuneChunker cuts text into windows of about Size runes that overlap by
// Overlap runes. It prefers to cut at a paragraph, sentence or word boundary
// so fragments stay readable.
type RuneChunker struct {
	Size    int
	Overlap int
}

func NewChunker(size, overlap int) RuneChunker {
	if size <= 0 {
		size = 800
	}
	if overlap < 0 || overlap >= size {
		overlap = size / 8
	}
	return RuneChunker{Size: size, Overlap: overlap}
}

// normalize collapses runs of spaces and blank lines.
func normalize(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	var b strings.Builder
	newlines, space := 0, false
	for _, r := range text {
		switch {
		case r == '\n':
			newlines++
			space = false
		case unicode.IsSpace(r):
			space = true
		default:
			if newlines > 0 {
				if b.Len() > 0 {
					if newlines > 1 {
						b.WriteString("\n\n")
					} else {
						b.WriteByte('\n')
					}
				}
				newlines = 0
			} else if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = false
			b.WriteRune(r)
		}
	}
	return b.String()
}

// cut finds the best boundary in runes[lo:hi], scanning backwards from hi.
func cut(runes []rune, lo, hi int) int {
	best, bestRank := hi, 0
	for i := hi; i > lo; i-- {
		rank := 0
		switch {
		case runes[i-1] == '\n' && i >= 2 && runes[i-2] == '\n':
			rank = 3 // paragraph
		case runes[i-1] == '\n' || (i >= 2 && unicode.IsSpace(runes[i-1]) && strings.ContainsRune(".!?…", runes[i-2])):
			rank = 2 // line or sentence
		case unicode.IsSpace(runes[i-1]):
			rank = 1 // word
		}
		if rank == 3 {
			return i // nothing beats a paragraph break
		}
		if rank > bestRank {
			best, bestRank = i, rank
		}
	}
	return best
}

func (c RuneChunker) Split(text string) []string {
	runes := []rune(normalize(text))
	var out []string
	for start := 0; start < len(runes); {
		end := start + c.Size
		if end >= len(runes) {
			end = len(runes)
		} else {
			// Look for a boundary in the last quarter of the window.
			end = cut(runes, start+c.Size*3/4, end)
		}
		if chunk := strings.TrimSpace(string(runes[start:end])); chunk != "" {
			out = append(out, chunk)
		}
		if end >= len(runes) {
			break
		}
		next := end - c.Overlap
		if next <= start {
			next = end // guarantee progress
		}
		// Do not start in the middle of a word.
		for next < end && next > 0 && !unicode.IsSpace(runes[next-1]) {
			next++
		}
		start = next
	}
	return out
}
