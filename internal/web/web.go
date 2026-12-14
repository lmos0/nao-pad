package web

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"nao-pad/internal/auth"
	"nao-pad/internal/db"
)

//go:embed templates static
var assetsFS embed.FS

const (
	maxNoteBodyBytes = 5 << 20 // 5 MiB
	viewCookieName   = "naopad_view"
	modeCookieName   = "naopad_mode"
)

type Server struct {
	store        db.Store
	auth         *auth.Manager
	templates    *templateSet
	assetVersion string
	handler      http.Handler
}

type templateSet struct {
	login           *template.Template
	home            *template.Template
	note            *template.Template
	sidebarList     *template.Template
	searchResults   *template.Template
	markdownPreview *template.Template
}

type Breadcrumb struct {
	Name     string
	FullPath string
	IsLast   bool
}

type SidebarData struct {
	View        string
	CurrentPath string
	Notes       []db.NoteSummary
	Tree        []*TreeNode
}

type BasePageData struct {
	PageTitle         string
	IncludeAppScripts bool
	CurrentPath       string
	View              string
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

type NotePageData struct {
	BasePageData
	Sidebar      SidebarData
	NotePath     string
	Content      string
	Exists       bool
	UpdatedAt    time.Time
	Breadcrumbs  []Breadcrumb
	Mode         string
	Preview      PreviewPartialData
}

type PreviewPartialData struct {
	HTML template.HTML
}

type SearchPartialData struct {
	Query       string
	CurrentPath string
	Results     []db.SearchResult
}

func NewServer(store db.Store, authMgr *auth.Manager) (*Server, error) {
	tmpls, err := parseTemplates()
	if err != nil {
		return nil, err
	}

	s := &Server{
		store:        store,
		auth:         authMgr,
		templates:    tmpls,
		assetVersion: computeAssetVersion(),
	}

	mux := http.NewServeMux()
	staticSub, err := fs.Sub(assetsFS, "static")
	if err != nil {
		return nil, fmt.Errorf("carregar arquivos estáticos: %w", err)
	}
	staticHandler := http.StripPrefix("/static/", http.FileServer(http.FS(staticSub)))

	mux.Handle("GET /static/{file...}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		staticHandler.ServeHTTP(w, r)
	}))

	mux.HandleFunc("GET /login", s.handleLoginGet)
	mux.HandleFunc("POST /login", s.handleLoginPost)
	mux.HandleFunc("POST /logout", s.handleLogout)

	mux.HandleFunc("GET /_partials/notes", s.handlePartialNotes)
	mux.HandleFunc("GET /_partials/search", s.handlePartialSearch)
	mux.HandleFunc("POST /_partials/preview", s.handlePartialPreview)

	mux.HandleFunc("PUT /_api/notes/{path...}", s.handleNoteSave)
	mux.HandleFunc("DELETE /_api/notes/{path...}", s.handleNoteDelete)

	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/static/favicon.svg", http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /robots.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("User-agent: *\nDisallow: /\n"))
	})

	mux.HandleFunc("GET /{$}", s.handleHome)
	mux.HandleFunc("GET /{path...}", s.handleNoteGet)

	s.handler = securityHeaders(authMgr.Middleware(mux))
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

func computeAssetVersion() string {
	h := sha256.New()
	for _, name := range []string{"static/style.css", "static/app.js"} {
		if b, err := assetsFS.ReadFile(name); err == nil {
			h.Write(b)
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:10]
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func parseTemplates() (*templateSet, error) {
	funcs := template.FuncMap{
		"dict": func(values ...any) (map[string]any, error) {
			if len(values)%2 != 0 {
				return nil, errors.New("dict requer número par de argumentos")
			}
			m := make(map[string]any, len(values)/2)
			for i := 0; i < len(values); i += 2 {
				key, ok := values[i].(string)
				if !ok {
					return nil, errors.New("chave de dict deve ser string")
				}
				m[key] = values[i+1]
			}
			return m, nil
		},
		"formatTime": formatRelativeTime,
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

func formatRelativeTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "agora"
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%d d", int(d.Hours()/24))
	case t.Year() == time.Now().Year():
		return t.Format("02/01")
	default:
		return t.Format("02/01/2006")
	}
}

func (s *Server) render(w http.ResponseWriter, status int, tmpl *template.Template, name string, data any) {
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		log.Printf("erro ao renderizar template %s: %v", name, err)
		http.Error(w, "Erro interno ao renderizar página", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

func (s *Server) handleLoginGet(w http.ResponseWriter, r *http.Request) {
	nextTarget := auth.SafeRedirectTarget(r.URL.Query().Get("next"))
	if s.auth.IsAuthenticated(r) {
		http.Redirect(w, r, nextTarget, http.StatusSeeOther)
		return
	}
	s.render(w, http.StatusOK, s.templates.login, "base", LoginPageData{
		BasePageData: BasePageData{
			PageTitle:    "Entrar · nao-pad",
			AssetVersion: s.assetVersion,
		},
		Next: nextTarget,
	})
}

func (s *Server) handleLoginPost(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Requisição inválida", http.StatusBadRequest)
		return
	}
	nextTarget := auth.SafeRedirectTarget(r.FormValue("next"))

	if allowed, retryAfter := s.auth.AllowLoginAttempt(r); !allowed {
		secs := int(retryAfter.Seconds())
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		s.render(w, http.StatusTooManyRequests, s.templates.login, "base", LoginPageData{
			BasePageData: BasePageData{PageTitle: "Entrar · nao-pad", AssetVersion: s.assetVersion},
			Next:         nextTarget,
			Error:        fmt.Sprintf("Muitas tentativas de login. Aguarde %d segundos e tente novamente.", secs),
		})
		return
	}

	password := r.FormValue("password")
	if !s.auth.VerifyPassword(password) {
		s.render(w, http.StatusUnauthorized, s.templates.login, "base", LoginPageData{
			BasePageData: BasePageData{PageTitle: "Entrar · nao-pad", AssetVersion: s.assetVersion},
			Next:         nextTarget,
			Error:        "Senha incorreta.",
		})
		return
	}

	if err := s.auth.SetSessionCookie(w); err != nil {
		log.Printf("erro ao gerar sessão: %v", err)
		http.Error(w, "Erro interno", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, nextTarget, http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.ClearSessionCookie(w)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) resolveView(r *http.Request) string {
	if q := r.URL.Query().Get("view"); q == "tree" || q == "list" {
		return q
	}
	if c, err := r.Cookie(viewCookieName); err == nil {
		if c.Value == "tree" || c.Value == "list" {
			return c.Value
		}
	}
	return "list"
}

func (s *Server) loadSidebarData(r *http.Request, view, currentPath string) (SidebarData, error) {
	notes, err := s.store.List(r.Context())
	if err != nil {
		return SidebarData{}, err
	}
	data := SidebarData{
		View:        view,
		CurrentPath: currentPath,
		Notes:       notes,
	}
	if view == "tree" {
		data.Tree = BuildNoteTree(notes, currentPath)
	}
	return data, nil
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	view := s.resolveView(r)
	sidebar, err := s.loadSidebarData(r, view, "")
	if err != nil {
		log.Printf("erro ao listar notas na home: %v", err)
		http.Error(w, "Erro ao carregar notas", http.StatusInternalServerError)
		return
	}

	s.render(w, http.StatusOK, s.templates.home, "base", HomePageData{
		BasePageData: BasePageData{
			PageTitle:         "nao-pad",
			IncludeAppScripts: true,
			View:              view,
			AssetVersion:      s.assetVersion,
		},
		Sidebar: sidebar,
	})
}

func (s *Server) resolveMode(r *http.Request, hasContent bool) string {
	if !hasContent {
		return "edit"
	}
	if q := r.URL.Query().Get("mode"); q == "preview" || q == "edit" {
		return q
	}
	if c, err := r.Cookie(modeCookieName); err == nil {
		if c.Value == "preview" || c.Value == "edit" {
			return c.Value
		}
	}
	return "edit"
}

func (s *Server) handleNoteGet(w http.ResponseWriter, r *http.Request) {
	rawPath := r.PathValue("path")
	notePath, err := db.NormalizePath(rawPath)
	if err != nil {
		http.Error(w, "Caminho de nota inválido", http.StatusBadRequest)
		return
	}

	// Redirect non-canonical URLs (e.g. trailing slash or duplicate slashes).
	if rawPath != notePath {
		http.Redirect(w, r, "/"+encodeNotePath(notePath), http.StatusFound)
		return
	}

	note, err := s.store.Get(r.Context(), notePath)
	exists := true
	if errors.Is(err, db.ErrNotFound) {
		exists = false
		note = &db.Note{
			Path:  notePath,
			Title: db.ExtractTitle("", notePath),
		}
	} else if err != nil {
		log.Printf("erro ao carregar nota %q: %v", notePath, err)
		http.Error(w, "Erro ao carregar nota", http.StatusInternalServerError)
		return
	}

	view := s.resolveView(r)
	sidebar, err := s.loadSidebarData(r, view, notePath)
	if err != nil {
		log.Printf("erro ao carregar sidebar: %v", err)
		http.Error(w, "Erro ao carregar lista de notas", http.StatusInternalServerError)
		return
	}

	mode := s.resolveMode(r, exists && strings.TrimSpace(note.Content) != "")
	var previewHTML template.HTML
	if mode == "preview" {
		previewHTML, err = RenderMarkdown(note.Content)
		if err != nil {
			log.Printf("erro ao renderizar markdown da nota %q: %v", notePath, err)
			mode = "edit"
		}
	}

	s.render(w, http.StatusOK, s.templates.note, "base", NotePageData{
		BasePageData: BasePageData{
			PageTitle:         note.Title + " · nao-pad",
			IncludeAppScripts: true,
			CurrentPath:       notePath,
			View:              view,
			AssetVersion:      s.assetVersion,
		},
		Sidebar:     sidebar,
		NotePath:    notePath,
		Content:     note.Content,
		Exists:      exists,
		UpdatedAt:   note.UpdatedAt,
		Breadcrumbs: buildBreadcrumbs(notePath),
		Mode:        mode,
		Preview:     PreviewPartialData{HTML: previewHTML},
	})
}

func (s *Server) handlePartialNotes(w http.ResponseWriter, r *http.Request) {
	view := s.resolveView(r)
	currentPath := strings.Trim(strings.TrimSpace(r.URL.Query().Get("current")), "/")
	sidebar, err := s.loadSidebarData(r, view, currentPath)
	if err != nil {
		log.Printf("erro ao carregar partial de notas: %v", err)
		http.Error(w, "Erro ao carregar notas", http.StatusInternalServerError)
		return
	}
	s.render(w, http.StatusOK, s.templates.sidebarList, "sidebar_list", sidebar)
}

func (s *Server) handlePartialSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		s.handlePartialNotes(w, r)
		return
	}

	currentPath := strings.Trim(strings.TrimSpace(r.URL.Query().Get("current")), "/")
	results, err := s.store.Search(r.Context(), q)
	if err != nil {
		log.Printf("erro ao buscar %q: %v", q, err)
		http.Error(w, "Erro ao pesquisar notas", http.StatusInternalServerError)
		return
	}

	s.render(w, http.StatusOK, s.templates.searchResults, "search_results", SearchPartialData{
		Query:       q,
		CurrentPath: currentPath,
		Results:     results,
	})
}

func (s *Server) handlePartialPreview(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxNoteBodyBytes)
	var content string

	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var req saveNoteRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "Corpo JSON inválido", http.StatusBadRequest)
			return
		}
		content = req.Content
	} else {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Formulário inválido", http.StatusBadRequest)
			return
		}
		content = r.FormValue("content")
	}

	rendered, err := RenderMarkdown(content)
	if err != nil {
		log.Printf("erro ao renderizar preview markdown: %v", err)
		http.Error(w, "Erro ao renderizar Markdown", http.StatusInternalServerError)
		return
	}

	s.render(w, http.StatusOK, s.templates.markdownPreview, "markdown_preview", PreviewPartialData{
		HTML: rendered,
	})
}

type saveNoteRequest struct {
	Content string `json:"content"`
}

func (s *Server) handleNoteSave(w http.ResponseWriter, r *http.Request) {
	notePath, err := db.NormalizePath(r.PathValue("path"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "caminho inválido")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxNoteBodyBytes)
	var req saveNoteRequest
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "corpo JSON inválido")
		return
	}

	note, err := s.store.Upsert(r.Context(), notePath, req.Content)
	if err != nil {
		log.Printf("erro ao salvar nota %q: %v", notePath, err)
		writeJSONError(w, http.StatusInternalServerError, "erro ao salvar nota")
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"path":       note.Path,
		"title":      note.Title,
		"updated_at": note.UpdatedAt.UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleNoteDelete(w http.ResponseWriter, r *http.Request) {
	notePath, err := db.NormalizePath(r.PathValue("path"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "caminho inválido")
		return
	}

	if err := s.store.Delete(r.Context(), notePath); err != nil {
		log.Printf("erro ao excluir nota %q: %v", notePath, err)
		writeJSONError(w, http.StatusInternalServerError, "erro ao excluir nota")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func buildBreadcrumbs(notePath string) []Breadcrumb {
	segs := strings.Split(notePath, "/")
	crumbs := make([]Breadcrumb, 0, len(segs))
	var acc []string
	for i, seg := range segs {
		acc = append(acc, seg)
		crumbs = append(crumbs, Breadcrumb{
			Name:     seg,
			FullPath: strings.Join(acc, "/"),
			IsLast:   i == len(segs)-1,
		})
	}
	return crumbs
}

func encodeNotePath(notePath string) string {
	segs := strings.Split(notePath, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}
