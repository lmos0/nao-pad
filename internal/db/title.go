package db

import (
	"errors"
	"path"
	"strings"
	"unicode/utf8"
)

var (
	ErrInvalidPath = errors.New("caminho da nota inválido")
	ErrNotFound    = errors.New("nota não encontrada")
)

var reservedTopLevel = map[string]bool{
	"login":       true,
	"logout":      true,
	"static":      true,
	"_api":        true,
	"_partials":   true,
	"favicon.ico": true,
	"robots.txt":  true,
}

// NormalizePath cleans a URL note path into a canonical slash-separated key
// without leading or trailing slashes (e.g. "trabalho/reunioes").
func NormalizePath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	raw = strings.Trim(raw, "/")
	if raw == "" {
		return "", ErrInvalidPath
	}
	if len(raw) > 300 {
		return "", ErrInvalidPath
	}

	parts := strings.Split(raw, "/")
	cleaned := make([]string, 0, len(parts))
	for _, seg := range parts {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		if seg == "." || seg == ".." {
			return "", ErrInvalidPath
		}
		for i := 0; i < len(seg); i++ {
			if seg[i] < 0x20 || seg[i] == 0x7f || seg[i] == '\\' {
				return "", ErrInvalidPath
			}
		}
		cleaned = append(cleaned, seg)
	}
	if len(cleaned) == 0 {
		return "", ErrInvalidPath
	}
	if reservedTopLevel[strings.ToLower(cleaned[0])] {
		return "", ErrInvalidPath
	}
	return strings.Join(cleaned, "/"), nil
}

// ExtractTitle derives a display title from the first non-empty line of content,
// falling back to the last path segment when content is blank.
func ExtractTitle(content, notePath string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		line = strings.TrimLeft(line, "#>* \t")
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "- ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "- "))
		}
		if line == "" {
			continue
		}
		return truncateRunes(line, 120)
	}
	if notePath != "" {
		return path.Base(notePath)
	}
	return "Sem título"
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return strings.TrimSpace(string(runes[:maxRunes-1])) + "…"
}
