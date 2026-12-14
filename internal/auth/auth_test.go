package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSafeRedirectTarget(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"", "/"},
		{"/", "/"},
		{"/trabalho/notas", "/trabalho/notas"},
		{"/trabalho/notas?foo=bar", "/trabalho/notas?foo=bar"},
		{"https://evil.com/phish", "/"},
		{"http://evil.com", "/"},
		{"//evil.com/path", "/"},
		{"/\\evil.com", "/"},
		{"/foo\\bar", "/"},
		{"javascript:alert(1)", "/"},
		{"/login", "/"},
		{"/login?next=/a", "/"},
		{"/nota\r\nSet-Cookie: a=b", "/"},
	}

	for _, tc := range tests {
		if got := SafeRedirectTarget(tc.input); got != tc.want {
			t.Errorf("SafeRedirectTarget(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestSessionTokenLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 13, 21, 0, 0, 0, time.UTC)
	mgr := NewManager(Options{
		PasswordHash:  "$2a$10$dummy",
		SessionSecret: []byte("super-secret-signing-key-32-bytes!"),
		SessionTTL:    30 * 24 * time.Hour,
	})
	mgr.nowFunc = func() time.Time { return now }

	tok, err := mgr.CreateSessionToken()
	if err != nil {
		t.Fatalf("CreateSessionToken failed: %v", err)
	}
	if !mgr.ValidateSessionToken(tok) {
		t.Fatal("expected freshly minted token to be valid")
	}

	// Tampered token must fail.
	tampered := tok[:len(tok)-1] + "X"
	if tampered == tok {
		tampered = tok[:len(tok)-1] + "Y"
	}
	if mgr.ValidateSessionToken(tampered) {
		t.Fatal("expected tampered token to be invalid")
	}

	// Different secret must fail.
	otherMgr := NewManager(Options{
		SessionSecret: []byte("different-secret-signing-key-32!!"),
	})
	otherMgr.nowFunc = func() time.Time { return now }
	if otherMgr.ValidateSessionToken(tok) {
		t.Fatal("expected token signed with different secret to be invalid")
	}

	// Expired token must fail.
	mgr.nowFunc = func() time.Time { return now.Add(30*24*time.Hour + time.Second) }
	if mgr.ValidateSessionToken(tok) {
		t.Fatal("expected expired token to be invalid")
	}
}

func TestPasswordHashAndVerify(t *testing.T) {
	hash, err := HashPassword("minha-senha-forte")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}
	mgr := NewManager(Options{
		PasswordHash:  hash,
		SessionSecret: []byte("super-secret-signing-key-32-bytes!"),
	})
	if !mgr.VerifyPassword("minha-senha-forte") {
		t.Fatal("expected correct password to verify")
	}
	if mgr.VerifyPassword("senha-errada") {
		t.Fatal("expected wrong password to fail")
	}
}

func TestRateLimiter(t *testing.T) {
	now := time.Date(2026, 12, 13, 21, 0, 0, 0, time.UTC)
	rl := NewRateLimiter(2, 6) // 2 burst, 1 token every 10s
	rl.nowFunc = func() time.Time { return now }

	if ok, _ := rl.Allow("1.2.3.4"); !ok {
		t.Fatal("1st attempt should pass")
	}
	if ok, _ := rl.Allow("1.2.3.4"); !ok {
		t.Fatal("2nd attempt should pass")
	}
	if ok, retry := rl.Allow("1.2.3.4"); ok || retry <= 0 {
		t.Fatalf("3rd attempt should be rate-limited, got ok=%v retry=%v", ok, retry)
	}
	// Different IP is unaffected.
	if ok, _ := rl.Allow("5.6.7.8"); !ok {
		t.Fatal("other IP should pass")
	}

	// Advance 10 seconds -> 1 token refilled.
	now = now.Add(10 * time.Second)
	if ok, _ := rl.Allow("1.2.3.4"); !ok {
		t.Fatal("attempt after refill should pass")
	}
}

func TestMiddlewareProtection(t *testing.T) {
	mgr := NewManager(Options{
		PasswordHash:  "$2a$10$dummy",
		SessionSecret: []byte("super-secret-signing-key-32-bytes!"),
		CookieSecure:  true,
	})

	protected := mgr.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))

	// /login is public
	rec := httptest.NewRecorder()
	protected.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/login", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected /login 200, got %d", rec.Code)
	}

	// /static/* is public
	rec = httptest.NewRecorder()
	protected.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/style.css", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected /static/style.css 200, got %d", rec.Code)
	}

	// Unauthenticated note route redirects to /login?next=...
	rec = httptest.NewRecorder()
	protected.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/projetos/ideias", nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 redirect, got %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/login?next=%2Fprojetos%2Fideias" {
		t.Fatalf("unexpected Location: %q", loc)
	}

	// Unauthenticated API request gets 401 JSON
	rec = httptest.NewRecorder()
	protected.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/_api/notes/projetos/ideias", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for API, got %d", rec.Code)
	}

	// Unauthenticated htmx request gets HX-Redirect
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/_partials/search?q=test", nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Current-URL", "https://example.com/projetos/ideias")
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for htmx, got %d", rec.Code)
	}
	if hx := rec.Header().Get("HX-Redirect"); hx != "/login?next=%2Fprojetos%2Fideias" {
		t.Fatalf("unexpected HX-Redirect: %q", hx)
	}

	// Authenticated request passes through
	tok, err := mgr.CreateSessionToken()
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/projetos/ideias", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: tok})
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 when authenticated, got %d", rec.Code)
	}
}
