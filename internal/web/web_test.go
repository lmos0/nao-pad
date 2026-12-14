package web

import (
	"context"
	"encoding/json"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"nao-pad/internal/auth"
	"nao-pad/internal/db"
)

type memoryStore struct {
	mu    sync.RWMutex
	notes map[string]*db.Note
}

func newMemoryStore() *memoryStore {
	return &memoryStore{notes: make(map[string]*db.Note)}
}

func (m *memoryStore) Get(_ context.Context, path string) (*db.Note, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n, ok := m.notes[path]
	if !ok {
		return nil, db.ErrNotFound
	}
	cp := *n
	return &cp, nil
}

func (m *memoryStore) Upsert(_ context.Context, path, content string) (*db.Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := &db.Note{
		Path:      path,
		Title:     db.ExtractTitle(content, path),
		Content:   content,
		UpdatedAt: time.Now().UTC(),
	}
	m.notes[path] = n
	cp := *n
	return &cp, nil
}

func (m *memoryStore) Delete(_ context.Context, path string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.notes, path)
	return nil
}

func (m *memoryStore) List(_ context.Context) ([]db.NoteSummary, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]db.NoteSummary, 0, len(m.notes))
	for _, n := range m.notes {
		out = append(out, db.NoteSummary{
			Path:      n.Path,
			Title:     n.Title,
			UpdatedAt: n.UpdatedAt,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

func (m *memoryStore) Search(_ context.Context, query string) ([]db.SearchResult, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(query))
	var out []db.SearchResult
	for _, n := range m.notes {
		if strings.Contains(strings.ToLower(n.Title), q) ||
			strings.Contains(strings.ToLower(n.Content), q) ||
			strings.Contains(strings.ToLower(n.Path), q) {
			out = append(out, db.SearchResult{
				Path:        n.Path,
				Title:       n.Title,
				SnippetHTML: template.HTML("trecho com <mark>" + template.HTMLEscapeString(query) + "</mark>"),
				UpdatedAt:   n.UpdatedAt,
			})
		}
	}
	return out, nil
}

func (m *memoryStore) Close() {}

func newTestServer(t *testing.T) (*Server, *memoryStore, *http.Cookie) {
	t.Helper()
	hash, err := auth.HashPassword("segredo123")
	if err != nil {
		t.Fatal(err)
	}
	mgr := auth.NewManager(auth.Options{
		PasswordHash:  hash,
		SessionSecret: []byte("test-session-secret-with-32-bytes!"),
		CookieSecure:  false,
	})
	store := newMemoryStore()
	srv, err := NewServer(store, mgr)
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}

	// Authenticate via POST /login
	form := url.Values{"password": {"segredo123"}, "next": {"/projetos/app"}}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 on login, got %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/projetos/app" {
		t.Fatalf("expected redirect to /projetos/app, got %q", loc)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie after login")
	}
	return srv, store, cookies[0]
}

func TestLoginOpenRedirectBlocked(t *testing.T) {
	hash, _ := auth.HashPassword("segredo123")
	mgr := auth.NewManager(auth.Options{
		PasswordHash:  hash,
		SessionSecret: []byte("test-session-secret-with-32-bytes!"),
	})
	srv, err := NewServer(newMemoryStore(), mgr)
	if err != nil {
		t.Fatal(err)
	}

	form := url.Values{"password": {"segredo123"}, "next": {"https://evil.example/steal"}}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303, got %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/" {
		t.Fatalf("expected open redirect to be sanitized to '/', got %q", loc)
	}
}

func TestNoteLifecycleAndSearch(t *testing.T) {
	srv, _, cookie := newTestServer(t)

	// 1. Open non-existent note -> 200 with "Nova nota"
	req := httptest.NewRequest(http.MethodGet, "/trabalho/reuniao", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET new note: expected 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Nova nota") {
		t.Fatalf("expected 'Nova nota' in body")
	}

	// 2. Autosave via PUT /_api/notes/trabalho/reuniao
	body := `{"content":"# Pauta Semanal\nDiscutir arquitetura em Go e Postgres."}`
	req = httptest.NewRequest(http.MethodPut, "/_api/notes/trabalho/reuniao", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT note: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	var saved map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved["title"] != "Pauta Semanal" {
		t.Fatalf("expected title 'Pauta Semanal', got %q", saved["title"])
	}

	// 3. Sidebar list partial (list & tree)
	for _, view := range []string{"list", "tree"} {
		req = httptest.NewRequest(http.MethodGet, "/_partials/notes?view="+view+"&current=trabalho/reuniao", nil)
		req.AddCookie(cookie)
		rec = httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET sidebar partial (%s): expected 200, got %d", view, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Pauta Semanal") {
			t.Fatalf("expected note title in sidebar (%s)", view)
		}
	}

	// 4. Live search partial
	req = httptest.NewRequest(http.MethodGet, "/_partials/search?q=Postgres", nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET search partial: expected 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "<mark>Postgres</mark>") {
		t.Fatalf("expected highlighted match in search results, got: %s", rec.Body.String())
	}

	// 5. Delete note
	req = httptest.NewRequest(http.MethodDelete, "/_api/notes/trabalho/reuniao", nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE note: expected 204, got %d", rec.Code)
	}
}

func TestBuildNoteTree(t *testing.T) {
	notes := []db.NoteSummary{
		{Path: "trabalho/reunioes/segunda", Title: "Segunda"},
		{Path: "trabalho", Title: "Trabalho Raiz"},
		{Path: "pessoal/livros", Title: "Livros"},
		{Path: "ideias", Title: "Ideias"},
	}

	tree := BuildNoteTree(notes, "trabalho/reunioes/segunda")
	if len(tree) != 3 {
		t.Fatalf("expected 3 top-level nodes (pessoal, trabalho, ideias), got %d", len(tree))
	}
	// Folders come before leaf files, alphabetically.
	if tree[0].Name != "pessoal" || tree[1].Name != "trabalho" || tree[2].Name != "ideias" {
		t.Fatalf("unexpected ordering: %s, %s, %s", tree[0].Name, tree[1].Name, tree[2].Name)
	}
	if tree[1].Note == nil || tree[1].Note.Title != "Trabalho Raiz" {
		t.Fatal("expected 'trabalho' node to retain both its note and children")
	}
	if !tree[1].Open {
		t.Fatal("expected 'trabalho' folder to be expanded for currentPath")
	}
	if tree[0].Open {
		t.Fatal("expected unrelated 'pessoal' folder to remain collapsed")
	}
}
