package web

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"strings"
	"time"

	"nao-pad/internal/note"
)

//go:embed templates static
var assetsFS embed.FS

// SidebarView defines the closed set of sidebar display modes.
type SidebarView string

const (
	SidebarViewList SidebarView = "list"
	SidebarViewTree SidebarView = "tree"
)

func ParseSidebarView(raw string) (SidebarView, bool) {
	switch SidebarView(strings.TrimSpace(raw)) {
	case SidebarViewList:
		return SidebarViewList, true
	case SidebarViewTree:
		return SidebarViewTree, true
	default:
		return SidebarViewList, false
	}
}

func (v SidebarView) IsTree() bool {
	return v == SidebarViewTree
}

// EditorMode defines the closed set of note view modes.
type EditorMode string

const (
	EditorModeEdit    EditorMode = "edit"
	EditorModePreview EditorMode = "preview"
)

func ParseEditorMode(raw string) (EditorMode, bool) {
	switch EditorMode(strings.TrimSpace(raw)) {
	case EditorModeEdit:
		return EditorModeEdit, true
	case EditorModePreview:
		return EditorModePreview, true
	default:
		return EditorModeEdit, false
	}
}

func (m EditorMode) IsPreview() bool {
	return m == EditorModePreview
}

type templateSet struct {
	login           *template.Template
	home            *template.Template
	note            *template.Template
	sidebarList     *template.Template
	searchResults   *template.Template
	markdownPreview *template.Template
}

type treeNodeContext struct {
	Node        *TreeNode
	CurrentPath string
}

type Breadcrumb struct {
	Name     string
	FullPath string
	IsLast   bool
}

type SidebarData struct {
	View        SidebarView
	CurrentPath string
	Notes       []note.Summary
	Tree        []*TreeNode
}

type BasePageData struct {
	PageTitle         string
	IncludeAppScripts bool
	CurrentPath       string
	View              SidebarView
	AssetVersion      string
}

type LoginPageData struct {
	BasePageData
	Next  string
	Error string
}

type HomePageData struct {
	BasePageData
	Sidebar SidebarData
}

type PreviewPartialData struct {
	HTML template.HTML
}

type NotePageData struct {
	BasePageData
	Sidebar     SidebarData
	NotePath    string
	Content     string
	Exists      bool
	UpdatedAt   time.Time
	Breadcrumbs []Breadcrumb
	Mode        EditorMode
	Preview     PreviewPartialData
}

type SearchPartialData struct {
	Query       string
	CurrentPath string
	Results     []note.SearchResult
}

func parseTemplates(clock func() time.Time) (*templateSet, error) {
	funcs := template.FuncMap{
		"treeCtx": func(node *TreeNode, currentPath string) treeNodeContext {
			return treeNodeContext{Node: node, CurrentPath: currentPath}
		},
		"formatTime": func(timestamp time.Time) string {
			return formatRelativeTime(timestamp, clock().UTC())
		},
	}

	parse := func(files ...string) (*template.Template, error) {
		return template.New("").Funcs(funcs).ParseFS(assetsFS, files...)
	}

	loginTmpl, err := parse("templates/base.html", "templates/login.html")
	if err != nil {
		return nil, fmt.Errorf("parse login template: %w", err)
	}
	homeTmpl, err := parse(
		"templates/base.html",
		"templates/home.html",
		"templates/partials/sidebar.html",
		"templates/partials/sidebar_list.html",
		"templates/partials/tree_node.html",
	)
	if err != nil {
		return nil, fmt.Errorf("parse home template: %w", err)
	}
	noteTmpl, err := parse(
		"templates/base.html",
		"templates/note.html",
		"templates/partials/sidebar.html",
		"templates/partials/sidebar_list.html",
		"templates/partials/tree_node.html",
		"templates/partials/markdown_preview.html",
	)
	if err != nil {
		return nil, fmt.Errorf("parse note template: %w", err)
	}
	sidebarListTmpl, err := parse(
		"templates/partials/sidebar_list.html",
		"templates/partials/tree_node.html",
	)
	if err != nil {
		return nil, fmt.Errorf("parse sidebar_list template: %w", err)
	}
	searchResultsTmpl, err := parse("templates/partials/search_results.html")
	if err != nil {
		return nil, fmt.Errorf("parse search_results template: %w", err)
	}
	markdownPreviewTmpl, err := parse("templates/partials/markdown_preview.html")
	if err != nil {
		return nil, fmt.Errorf("parse markdown_preview template: %w", err)
	}

	return &templateSet{
		login:           loginTmpl,
		home:            homeTmpl,
		note:            noteTmpl,
		sidebarList:     sidebarListTmpl,
		searchResults:   searchResultsTmpl,
		markdownPreview: markdownPreviewTmpl,
	}, nil
}

func formatRelativeTime(timestamp, now time.Time) string {
	if timestamp.IsZero() {
		return ""
	}
	utcTimestamp := timestamp.UTC()
	elapsed := now.UTC().Sub(utcTimestamp)
	if elapsed < 0 {
		elapsed = 0
	}

	switch {
	case elapsed < time.Minute:
		return "agora"
	case elapsed < time.Hour:
		return fmt.Sprintf("%d min", int(elapsed.Minutes()))
	case elapsed < 24*time.Hour:
		return fmt.Sprintf("%d h", int(elapsed.Hours()))
	case elapsed < 7*24*time.Hour:
		return fmt.Sprintf("%d d", int(elapsed.Hours()/24))
	case utcTimestamp.Year() == now.UTC().Year():
		return utcTimestamp.Format("02/01")
	default:
		return utcTimestamp.Format("02/01/2006")
	}
}

func computeAssetVersion() string {
	hasher := sha256.New()
	for _, name := range []string{"static/style.css", "static/app.js"} {
		if data, err := assetsFS.ReadFile(name); err == nil {
			hasher.Write(data)
		}
	}
	return hex.EncodeToString(hasher.Sum(nil))[:10]
}

func buildBreadcrumbs(notePath note.NotePath) []Breadcrumb {
	segments := notePath.Segments()
	crumbs := make([]Breadcrumb, 0, len(segments))
	accumulated := make([]string, 0, len(segments))

	for idx, segment := range segments {
		accumulated = append(accumulated, segment)
		crumbs = append(crumbs, Breadcrumb{
			Name:     segment,
			FullPath: strings.Join(accumulated, "/"),
			IsLast:   idx == len(segments)-1,
		})
	}
	return crumbs
}
