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
	"nao-pad/internal/note"
)

type memoryStore struct {
	mu     sync.RWMutex
	notes  map[string]*note.Note
	images map[string]*note.Image
	clock  func() time.Time
}

func newMemoryStore(clock func() time.Time) *memoryStore {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &memoryStore{
		notes:  make(map[string]*note.Note),
		images: make(map[string]*note.Image),
		clock:  clock,
	}
}

func (m *memoryStore) Get(_ context.Context, notePath note.NotePath) (*note.Note, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	found, ok := m.notes[notePath.String()]
	if !ok {
		return nil, note.ErrNotFound
	}
	copied := *found
	return &copied, nil
}

func (m *memoryStore) Upsert(_ context.Context, notePath note.NotePath, content string) (*note.Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	saved := &note.Note{
		Path:      notePath,
		Title:     note.ExtractTitle(content, notePath),
		Content:   content,
		UpdatedAt: m.clock().UTC(),
	}
	m.notes[notePath.String()] = saved
	copied := *saved
	return &copied, nil
}

func (m *memoryStore) Delete(_ context.Context, notePath note.NotePath) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.notes, notePath.String())
	for id, img := range m.images {
		if img.NotePath != notePath {
			continue
		}
		referenced := false
		needle := "/_api/images/" + id
		for _, item := range m.notes {
			if strings.Contains(item.Content, needle) {
				referenced = true
				break
			}
		}
		if !referenced {
			delete(m.images, id)
		}
	}
	return nil
}

func (m *memoryStore) SaveImage(_ context.Context, img *note.Image) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	copied := *img
	copied.Data = append([]byte(nil), img.Data...)
	m.images[img.ID.String()] = &copied
	return nil
}

func (m *memoryStore) GetImage(_ context.Context, id note.ImageID) (*note.Image, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	found, ok := m.images[id.String()]
	if !ok {
		return nil, note.ErrNotFound
	}
	copied := *found
	copied.Data = append([]byte(nil), found.Data...)
	return &copied, nil
}

func (m *memoryStore) List(_ context.Context) ([]note.Summary, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]note.Summary, 0, len(m.notes))
	for _, item := range m.notes {
		out = append(out, note.Summary{
			Path:      item.Path,
			Title:     item.Title,
			UpdatedAt: item.UpdatedAt,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

func (m *memoryStore) Search(_ context.Context, query string) ([]note.SearchResult, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	needle := strings.ToLower(strings.TrimSpace(query))
	out := make([]note.SearchResult, 0)
	for _, item := range m.notes {
		if strings.Contains(strings.ToLower(item.Title), needle) ||
			strings.Contains(strings.ToLower(item.Content), needle) ||
			strings.Contains(strings.ToLower(item.Path.String()), needle) {
			out = append(out, note.SearchResult{
				Path:        item.Path,
				Title:       item.Title,
				SnippetHTML: template.HTML("trecho com <mark>" + template.HTMLEscapeString(query) + "</mark>"),
				UpdatedAt:   item.UpdatedAt,
			})
		}
	}
	return out, nil
}

var (
	testHashOnce sync.Once
	testHashVal  string
)

func sharedTestPasswordHash(t *testing.T) string {
	t.Helper()
	testHashOnce.Do(func() {
		hash, err := auth.HashPassword("segredo123")
		if err != nil {
			panic(err)
		}
		testHashVal = hash
	})
	return testHashVal
}

func newTestServer(t *testing.T) (*Server, *memoryStore, *http.Cookie) {
	t.Helper()
	fixedNow := time.Date(2026, 12, 13, 22, 0, 0, 0, time.UTC)
	clock := func() time.Time { return fixedNow }

	authManager := auth.NewManager(auth.Options{
		PasswordHash:  sharedTestPasswordHash(t),
		SessionSecret: []byte("test-session-secret-with-32-bytes!"),
		CookieSecure:  false,
		Clock:         clock,
	})
	store := newMemoryStore(clock)
	server, err := NewServer(store, authManager, ServerOptions{Clock: clock})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}

	form := url.Values{"password": {"segredo123"}, "next": {"/projetos/app"}}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 on login, got %d", recorder.Code)
	}
	if location := recorder.Header().Get("Location"); location != "/projetos/app" {
		t.Fatalf("expected redirect to /projetos/app, got %q", location)
	}
	response := recorder.Result()
	defer func() {
		_ = response.Body.Close()
	}()
	cookies := response.Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie after login")
	}
	return server, store, cookies[0]
}

func TestLoginEdgeAndRejectionCases(t *testing.T) {
	t.Parallel()

	t.Run("open redirect is sanitized to root", func(t *testing.T) {
		t.Parallel()
		authManager := auth.NewManager(auth.Options{
			PasswordHash:  sharedTestPasswordHash(t),
			SessionSecret: []byte("test-session-secret-with-32-bytes!"),
		})
		server, err := NewServer(newMemoryStore(nil), authManager, ServerOptions{})
		if err != nil {
			t.Fatal(err)
		}

		form := url.Values{"password": {"segredo123"}, "next": {"https://evil.example/steal"}}
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		recorder := httptest.NewRecorder()
		server.ServeHTTP(recorder, req)

		if recorder.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", recorder.Code)
		}
		if location := recorder.Header().Get("Location"); location != "/" {
			t.Fatalf("Location = %q, want '/'", location)
		}
	})

	t.Run("wrong password returns 401 and triggers rate limit on excess", func(t *testing.T) {
		t.Parallel()
		fixedNow := time.Date(2026, 12, 13, 22, 0, 0, 0, time.UTC)
		clock := func() time.Time { return fixedNow }
		authManager := auth.NewManager(auth.Options{
			PasswordHash:  sharedTestPasswordHash(t),
			SessionSecret: []byte("test-session-secret-with-32-bytes!"),
			Limiter:       auth.NewRateLimiter(1, 1, clock),
			Clock:         clock,
		})
		server, err := NewServer(newMemoryStore(clock), authManager, ServerOptions{Clock: clock})
		if err != nil {
			t.Fatal(err)
		}

		form := url.Values{"password": {"errada"}}
		req1 := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
		req1.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req1.RemoteAddr = "10.0.0.1:1234"
		rec1 := httptest.NewRecorder()
		server.ServeHTTP(rec1, req1)
		if rec1.Code != http.StatusUnauthorized {
			t.Fatalf("1st attempt status = %d, want 401", rec1.Code)
		}

		req2 := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
		req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req2.RemoteAddr = "10.0.0.1:1234"
		rec2 := httptest.NewRecorder()
		server.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusTooManyRequests {
			t.Fatalf("2nd attempt status = %d, want 429", rec2.Code)
		}
		if rec2.Header().Get("Retry-After") == "" {
			t.Fatal("expected Retry-After header on 429 response")
		}
	})
}

func TestNoteLifecycleAndSearch(t *testing.T) {
	t.Parallel()

	server, _, cookie := newTestServer(t)

	// 1. Open non-existent note -> 200 with "Nova nota"
	req := httptest.NewRequest(http.MethodGet, "/trabalho/reuniao", nil)
	req.AddCookie(cookie)
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET new note: status = %d, want 200", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), "Nova nota") {
		t.Fatal("expected 'Nova nota' in body")
	}

	// 2. Autosave via PUT /_api/notes/trabalho/reuniao
	body := `{"content":"# Pauta Semanal\nDiscutir arquitetura em Go e Postgres."}`
	req = httptest.NewRequest(http.MethodPut, "/_api/notes/trabalho/reuniao", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(cookie)
	recorder = httptest.NewRecorder()
	server.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("PUT note: status = %d, want 200 (%s)", recorder.Code, recorder.Body.String())
	}
	var saved saveNoteResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Title != "Pauta Semanal" {
		t.Fatalf("saved title = %q, want 'Pauta Semanal'", saved.Title)
	}

	// 3. Reject unknown JSON field (fail fast at boundary)
	req = httptest.NewRequest(http.MethodPut, "/_api/notes/trabalho/reuniao", strings.NewReader(`{"content":"ok","extra":1}`))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(cookie)
	recorder = httptest.NewRecorder()
	server.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("PUT unknown field: status = %d, want 400", recorder.Code)
	}

	// 4. Sidebar list partial (list & tree)
	for _, view := range []SidebarView{SidebarViewList, SidebarViewTree} {
		req = httptest.NewRequest(http.MethodGet, "/_partials/notes?view="+string(view)+"&current=trabalho/reuniao", nil)
		req.AddCookie(cookie)
		recorder = httptest.NewRecorder()
		server.ServeHTTP(recorder, req)
		if recorder.Code != http.StatusOK {
			t.Fatalf("GET sidebar partial (%s): status = %d, want 200", view, recorder.Code)
		}
		if !strings.Contains(recorder.Body.String(), "Pauta Semanal") {
			t.Fatalf("expected note title in sidebar (%s)", view)
		}
	}

	// 5. Live search partial
	req = httptest.NewRequest(http.MethodGet, "/_partials/search?q=Postgres", nil)
	req.AddCookie(cookie)
	recorder = httptest.NewRecorder()
	server.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET search partial: status = %d, want 200", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), "<mark>Postgres</mark>") {
		t.Fatalf("expected highlighted match in search results, got: %s", recorder.Body.String())
	}

	// 6. Delete note
	req = httptest.NewRequest(http.MethodDelete, "/_api/notes/trabalho/reuniao", nil)
	req.AddCookie(cookie)
	recorder = httptest.NewRecorder()
	server.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("DELETE note: status = %d, want 204", recorder.Code)
	}
}

func TestRecoverPanicMiddleware(t *testing.T) {
	t.Parallel()

	server, _, _ := newTestServer(t)
	handler := server.recoverPanicMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("unexpected boom")
	}))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/boom", nil))
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", recorder.Code)
	}
}

func TestBuildNoteTree(t *testing.T) {
	t.Parallel()

	summaries := []note.Summary{
		{Path: note.MustParseNotePath("trabalho/reunioes/segunda"), Title: "Segunda"},
		{Path: note.MustParseNotePath("trabalho"), Title: "Trabalho Raiz"},
		{Path: note.MustParseNotePath("pessoal/livros"), Title: "Livros"},
		{Path: note.MustParseNotePath("ideias"), Title: "Ideias"},
	}

	tree := BuildNoteTree(summaries, "trabalho/reunioes/segunda")
	if len(tree) != 3 {
		t.Fatalf("expected 3 top-level nodes (pessoal, trabalho, ideias), got %d", len(tree))
	}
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
