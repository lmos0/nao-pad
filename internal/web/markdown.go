package web

import (
	"bytes"
	"html/template"
	"regexp"
	"strings"

	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	gmhtml "github.com/yuin/goldmark/renderer/html"
)

// MarkdownRenderer converts GitHub-Flavored Markdown into sanitized HTML.
type MarkdownRenderer struct {
	engine    goldmark.Markdown
	sanitizer *bluemonday.Policy
}

func NewMarkdownRenderer() *MarkdownRenderer {
	engine := goldmark.New(
		goldmark.WithExtensions(extension.GFM),
		goldmark.WithRendererOptions(gmhtml.WithHardWraps()),
	)

	policy := bluemonday.UGCPolicy()
	// Allow GFM task list checkboxes (<input type="checkbox" disabled checked>).
	policy.AllowAttrs("type").Matching(regexp.MustCompile(`^checkbox$`)).OnElements("input")
	policy.AllowAttrs("checked", "disabled").OnElements("input")
	// Preserve fenced code block language classes.
	policy.AllowAttrs("class").Matching(regexp.MustCompile(`^language-[a-zA-Z0-9_+-]+$`)).OnElements("code")
	// External links open in a new tab with rel="noopener noreferrer";
	// relative internal note links stay in the same tab.
	policy.AddTargetBlankToFullyQualifiedLinks(true)

	return &MarkdownRenderer{
		engine:    engine,
		sanitizer: policy,
	}
}

// Render converts Markdown (GFM) into sanitized HTML safe for rendering.
func (r *MarkdownRenderer) Render(source string) (template.HTML, error) {
	if strings.TrimSpace(source) == "" {
		return "", nil
	}
	var buf bytes.Buffer
	if err := r.engine.Convert([]byte(source), &buf); err != nil {
		return "", err
	}
	safe := r.sanitizer.SanitizeBytes(buf.Bytes())
	return template.HTML(safe), nil
}
