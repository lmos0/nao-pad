package note

import (
	"errors"
	"fmt"
	"html/template"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxPathBytes  = 300
	maxTitleRunes = 120
	untitledLabel = "Sem título"
)

var (
	ErrInvalidPath = errors.New("invalid note path")
	ErrNotFound    = errors.New("note not found")
)

// NotePath is a validated, canonical slash-separated identifier for a note
// without leading or trailing slashes (for example, "trabalho/reunioes").
type NotePath struct {
	value string
}

// ParseNotePath validates and normalizes a raw URL path into a NotePath.
func ParseNotePath(raw string) (NotePath, error) {
	trimmed := strings.Trim(strings.TrimSpace(raw), "/")
	if trimmed == "" || len(trimmed) > maxPathBytes {
		return NotePath{}, ErrInvalidPath
	}

	rawSegments := strings.Split(trimmed, "/")
	cleaned := make([]string, 0, len(rawSegments))
	for _, segment := range rawSegments {
		segment = strings.TrimSpace(segment)
		if segment == "" {
			continue
		}
		if err := validatePathSegment(segment); err != nil {
			return NotePath{}, err
		}
		cleaned = append(cleaned, segment)
	}
	if len(cleaned) == 0 {
		return NotePath{}, ErrInvalidPath
	}
	if isReservedTopLevel(cleaned[0]) {
		return NotePath{}, fmt.Errorf("reserved top-level segment %q: %w", cleaned[0], ErrInvalidPath)
	}

	return NotePath{value: strings.Join(cleaned, "/")}, nil
}

// MustParseNotePath parses a trusted path literal in tests or fixtures.
func MustParseNotePath(raw string) NotePath {
	parsed, err := ParseNotePath(raw)
	if err != nil {
		panic(err)
	}
	return parsed
}

func (p NotePath) String() string {
	return p.value
}

func (p NotePath) IsZero() bool {
	return p.value == ""
}

// Segments returns a fresh slice containing each path component.
func (p NotePath) Segments() []string {
	if p.value == "" {
		return nil
	}
	return strings.Split(p.value, "/")
}

// EncodedURL returns the path with each segment percent-encoded for safe URL redirection.
func (p NotePath) EncodedURL() string {
	segments := p.Segments()
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	return "/" + strings.Join(segments, "/")
}

// Note represents a persisted personal note.
type Note struct {
	Path      NotePath
	Title     string
	Content   string
	UpdatedAt time.Time
}

// Summary contains lightweight metadata for sidebar listings and tree views.
type Summary struct {
	Path      NotePath
	Title     string
	UpdatedAt time.Time
}

// SearchResult represents a single full-text/trigram search hit with sanitized highlights.
type SearchResult struct {
	Path        NotePath
	Title       string
	SnippetHTML template.HTML
	UpdatedAt   time.Time
}

// ExtractTitle derives a display title from the first non-empty line of content,
// falling back to the final segment of notePath when content is blank.
func ExtractTitle(content string, notePath NotePath) string {
	for _, line := range strings.Split(content, "\n") {
		candidate := cleanTitleLine(line)
		if candidate != "" {
			return truncateRunes(candidate, maxTitleRunes)
		}
	}
	if !notePath.IsZero() {
		return path.Base(notePath.String())
	}
	return untitledLabel
}

func validatePathSegment(segment string) error {
	if segment == "." || segment == ".." {
		return ErrInvalidPath
	}
	for i := 0; i < len(segment); i++ {
		ch := segment[i]
		if ch < 0x20 || ch == 0x7f || ch == '\\' {
			return ErrInvalidPath
		}
	}
	return nil
}

func isReservedTopLevel(segment string) bool {
	switch strings.ToLower(segment) {
	case "login", "logout", "static", "_api", "_partials", "favicon.ico", "robots.txt":
		return true
	default:
		return false
	}
}

func cleanTitleLine(line string) string {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return ""
	}
	trimmed = strings.TrimSpace(strings.TrimLeft(trimmed, "#>* \t"))
	trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
	return trimmed
}

func truncateRunes(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	runes := []rune(text)
	return strings.TrimSpace(string(runes[:limit-1])) + "…"
}
