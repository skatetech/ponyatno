package telegram

import (
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

type messageEntity struct {
	Type   string `json:"type"`
	Offset int    `json:"offset"`
	Length int    `json:"length"`
}

func textUnits(s string) int { return len(utf16.Encode([]rune(s))) }

// Native entities avoid parse-mode errors on email subjects, URLs and HTML-like text.
// Only balanced bold and code markers are interpreted; other text stays literal.
func formatMessage(text string) (string, []messageEntity) {
	var out strings.Builder
	var entities []messageEntity
	units := 0
	write := func(s string) { out.WriteString(s); units += textUnits(s) }
	for len(text) > 0 {
		// Literal URLs may contain asterisks; formatting must not change their target.
		if strings.HasPrefix(strings.ToLower(text[:min(len(text), 8)]), "https://") || strings.HasPrefix(strings.ToLower(text[:min(len(text), 7)]), "http://") {
			if match := messageURL.FindStringIndex(text); match != nil && match[0] == 0 {
				write(text[:match[1]])
				text = text[match[1]:]
				continue
			}
		}
		if len(text) > 1 && text[0] == '\\' && strings.ContainsRune("\\*`", rune(text[1])) {
			write(text[1:2])
			text = text[2:]
			continue
		}
		marker, kind := "", ""
		switch {
		case strings.HasPrefix(text, "```"):
			marker, kind = "```", "pre"
		case strings.HasPrefix(text, "**"):
			marker, kind = "**", "bold"
		case strings.HasPrefix(text, "`"):
			marker, kind = "`", "code"
		}
		if marker != "" {
			if end := strings.Index(text[len(marker):], marker); end > 0 {
				content := text[len(marker) : len(marker)+end]
				if kind == "pre" {
					// A fenced block's optional language is metadata, not visible code.
					if line := strings.IndexByte(content, '\n'); line >= 0 && !strings.ContainsAny(content[:line], " \t\r") {
						content = content[line+1:]
					}
				}
				start := units
				write(content)
				if units > start {
					entities = append(entities, messageEntity{Type: kind, Offset: start, Length: units - start})
				}
				text = text[len(marker)+end+len(marker):]
				continue
			}
		}
		// Copy one complete UTF-8 rune, keeping UTF-16 offsets independent of byte indices.
		_, n := utf8.DecodeRuneInString(text)
		write(text[:n])
		text = text[n:]
	}
	return out.String(), entities
}

func captionEntities(entities []messageEntity, start, length int) []messageEntity {
	var out []messageEntity
	for _, entity := range entities {
		left, right := max(start, entity.Offset), min(start+length, entity.Offset+entity.Length)
		if left < right {
			out = append(out, messageEntity{Type: entity.Type, Offset: left - start, Length: right - left})
		}
	}
	return out
}
