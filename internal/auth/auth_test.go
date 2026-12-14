package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSafeRedirectTarget(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		input string
		want  string
	}{
		{name: "empty defaults to root", input: "", want: "/"},
		{name: "root", input: "/", want: "/"},
		{name: "relative note path", input: "/trabalho/notas", want: "/trabalho/notas"},
		{name: "relative path with query", input: "/trabalho/notas?foo=bar", want: "/trabalho/notas?foo=bar"},
		{name: "https external blocked", input: "https://evil.com/phish", want: "/"},
		{name: "http external blocked", input: "http://evil.com", want: "/"},
		{name: "protocol-relative blocked", input: "//evil.com/path", want: "/"},
		{name: "slash-backslash blocked", input: `/\evil.com`, want: "/"},
		{name: "embedded backslash blocked", input: `/foo\bar`, want: "/"},
		{name: "javascript scheme blocked", input: "javascript:alert(1)", want: "/"},
		{name: "login loop blocked", input: "/login", want: "/"},
		{name: "login with query blocked", input: "/login?next=/a", want: "/"},
		{name: "CRLF injection blocked", input: "/nota\r\nSet-Cookie: a=b", want: "/"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := SafeRedirectTarget(tc.input); got != tc.want {
				t.Fatalf("SafeRedirectTarget(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestSessionTokenLifecycle(t *testing.T) {
	t.Parallel()

	currentTime := time.Date(2026, 12, 13, 21, 0, 0, 0, time.UTC)
	manager := NewManager(Options{
		PasswordHash:  "$2a$10$dummy",
		SessionSecret: []byte("super-secret-signing-key-32-bytes!"),
		SessionTTL:    30 * 24 * time.Hour,
		Clock:         func() time.Time { return currentTime },
	})

	token, err := manager.CreateSessionToken()
	if err != nil {
		t.Fatalf("CreateSessionToken failed: %v", err)
	}
	if !manager.ValidateSessionToken(token) {
		t.Fatal("expected freshly minted token to be valid")
	}

	tampered := token[:len(token)-1] + "X"
	if tampered == token {
		tampered = token[:len(token)-1] + "Y"
	}
	if manager.ValidateSessionToken(tampered) {
		t.Fatal("expected tampered token to be invalid")
	}

	otherManager := NewManager(Options{
		SessionSecret: []byte("different-secret-signing-key-32!!"),
		Clock:         func() time.Time { return currentTime },
	})
	if otherManager.ValidateSessionToken(token) {
		t.Fatal("expected token signed with different secret to be invalid")
	}

	currentTime = currentTime.Add(30*24*time.Hour + time.Second)
	if manager.ValidateSessionToken(token) {
		t.Fatal("expected expired token to be invalid")
	}
}

func TestPasswordHashAndVerify(t *testing.T) {
	t.Parallel()

	hash, err := HashPassword("minha-senha-forte")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}
	manager := NewManager(Options{
		PasswordHash:  hash,
		SessionSecret: []byte("super-secret-signing-key-32-bytes!"),
	})

	if !manager.VerifyPassword("minha-senha-forte") {
		t.Fatal("expected correct password to verify")
	}
	if manager.VerifyPassword("senha-errada") {
		t.Fatal("expected wrong password to fail")
	}
	if manager.VerifyPassword("") {
		t.Fatal("expected empty password to fail")
	}
}

func TestRateLimiter(t *testing.T) {
	t.Parallel()

	currentTime := time.Date(2026, 12, 13, 21, 0, 0, 0, time.UTC)
	limiter := NewRateLimiter(2, 6, func() time.Time { return currentTime })

	if allowed, _ := limiter.Allow("1.2.3.4"); !allowed {
		t.Fatal("1st attempt should pass")
	}
	if allowed, _ := limiter.Allow("1.2.3.4"); !allowed {
		t.Fatal("2nd attempt should pass")
	}
	if allowed, retryAfter := limiter.Allow("1.2.3.4"); allowed || retryAfter <= 0 {
		t.Fatalf("3rd attempt should be rate-limited, got allowed=%v retryAfter=%v", allowed, retryAfter)
	}
	if allowed, _ := limiter.Allow("5.6.7.8"); !allowed {
		t.Fatal("other IP should pass")
	}

	currentTime = currentTime.Add(10 * time.Second)
	if allowed, _ := limiter.Allow("1.2.3.4"); !allowed {
		t.Fatal("attempt after refill should pass")
	}
}

func TestMiddlewareProtection(t *testing.T) {
	t.Parallel()

	manager := NewManager(Options{
		PasswordHash:  "$2a$10$dummy",
		SessionSecret: []byte("super-secret-signing-key-32-bytes!"),
		CookieSecure:  true,
	})

	protected := manager.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	validToken, err := manager.CreateSessionToken()
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name          string
		method        string
		target        string
		headers       map[string]string
		cookie        *http.Cookie
		wantStatus    int
		wantHeaderKey string
		wantHeaderVal string
	}{
		{
			name:       "login route is public",
			method:     http.MethodGet,
			target:     "/login",
			wantStatus: http.StatusOK,
		},
		{
			name:       "static asset is public",
			method:     http.MethodGet,
			target:     "/static/style.css",
			wantStatus: http.StatusOK,
		},
		{
			name:          "unauthenticated browser redirects to login",
			method:        http.MethodGet,
			target:        "/projetos/ideias",
			wantStatus:    http.StatusSeeOther,
			wantHeaderKey: "Location",
			wantHeaderVal: "/login?next=%2Fprojetos%2Fideias",
		},
		{
			name:       "unauthenticated API gets 401",
			method:     http.MethodPut,
			target:     "/_api/notes/projetos/ideias",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:   "unauthenticated htmx gets HX-Redirect",
			method: http.MethodGet,
			target: "/_partials/search?q=test",
			headers: map[string]string{
				"HX-Request":     "true",
				"HX-Current-URL": "https://example.com/projetos/ideias",
			},
			wantStatus:    http.StatusUnauthorized,
			wantHeaderKey: "HX-Redirect",
			wantHeaderVal: "/login?next=%2Fprojetos%2Fideias",
		},
		{
			name:       "authenticated request succeeds",
			method:     http.MethodGet,
			target:     "/projetos/ideias",
			cookie:     &http.Cookie{Name: SessionCookieName, Value: validToken},
			wantStatus: http.StatusOK,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(tc.method, tc.target, nil)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			if tc.cookie != nil {
				req.AddCookie(tc.cookie)
			}

			recorder := httptest.NewRecorder()
			protected.ServeHTTP(recorder, req)

			if recorder.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", recorder.Code, tc.wantStatus)
			}
			if tc.wantHeaderKey != "" {
				if got := recorder.Header().Get(tc.wantHeaderKey); got != tc.wantHeaderVal {
					t.Fatalf("header %s = %q, want %q", tc.wantHeaderKey, got, tc.wantHeaderVal)
				}
			}
		})
	}
}
