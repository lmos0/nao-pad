package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	SessionCookieName = "naopad_session"
	tokenVersion      = "v1"
	bcryptCost        = 12
)

type Manager struct {
	passwordHash  []byte
	sessionSecret []byte
	cookieSecure  bool
	trustProxy    bool
	sessionTTL    time.Duration
	limiter       *RateLimiter
	nowFunc       func() time.Time
}

type Options struct {
	PasswordHash  string
	SessionSecret []byte
	CookieSecure  bool
	TrustProxy    bool
	SessionTTL    time.Duration
	Limiter       *RateLimiter
}

func NewManager(opts Options) *Manager {
	ttl := opts.SessionTTL
	if ttl <= 0 {
		ttl = 30 * 24 * time.Hour
	}
	limiter := opts.Limiter
	if limiter == nil {
		// Burst of 5 attempts, refilling at 5 per minute per IP.
		limiter = NewRateLimiter(5, 5)
	}
	return &Manager{
		passwordHash:  []byte(opts.PasswordHash),
		sessionSecret: append([]byte(nil), opts.SessionSecret...),
		cookieSecure:  opts.CookieSecure,
		trustProxy:    opts.TrustProxy,
		sessionTTL:    ttl,
		limiter:       limiter,
		nowFunc:       time.Now,
	}
}

// HashPassword generates a bcrypt hash suitable for PASSWORD_HASH.
func HashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// VerifyPassword compares a plaintext password with the configured bcrypt hash.
func (m *Manager) VerifyPassword(password string) bool {
	if len(m.passwordHash) == 0 || password == "" {
		return false
	}
	return bcrypt.CompareHashAndPassword(m.passwordHash, []byte(password)) == nil
}

// AllowLoginAttempt checks the per-IP rate limiter for POST /login.
func (m *Manager) AllowLoginAttempt(r *http.Request) (bool, time.Duration) {
	return m.limiter.Allow(m.ClientIP(r))
}

// CreateSessionToken mints a stateless HMAC-SHA256 signed session token.
func (m *Manager) CreateSessionToken() (string, error) {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("gerar nonce de sessão: %w", err)
	}
	now := m.nowFunc().UTC()
	exp := now.Add(m.sessionTTL)
	payload := fmt.Sprintf("%s:%d:%d:%s",
		tokenVersion,
		now.Unix(),
		exp.Unix(),
		base64.RawURLEncoding.EncodeToString(nonce),
	)
	sig := m.sign([]byte(payload))
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." +
		base64.RawURLEncoding.EncodeToString(sig), nil
}

// ValidateSessionToken verifies the HMAC signature and expiration of a session token.
func (m *Manager) ValidateSessionToken(token string) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return false
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return false
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}

	expectedSig := m.sign(payloadBytes)
	if !hmac.Equal(sigBytes, expectedSig) {
		return false
	}

	fields := strings.Split(string(payloadBytes), ":")
	if len(fields) != 4 || fields[0] != tokenVersion {
		return false
	}
	iat, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return false
	}
	exp, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil {
		return false
	}
	if fields[3] == "" {
		return false
	}

	nowUnix := m.nowFunc().UTC().Unix()
	// Allow small clock skew (60s) on iat, strictly enforce expiration.
	if iat > nowUnix+60 {
		return false
	}
	return nowUnix < exp
}

func (m *Manager) sign(payload []byte) []byte {
	mac := hmac.New(sha256.New, m.sessionSecret)
	mac.Write(payload)
	return mac.Sum(nil)
}

func (m *Manager) SetSessionCookie(w http.ResponseWriter) error {
	token, err := m.CreateSessionToken()
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(m.sessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   m.cookieSecure,
		SameSite: http.SameSiteStrictMode,
	})
	return nil
}

func (m *Manager) ClearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		Secure:   m.cookieSecure,
		SameSite: http.SameSiteStrictMode,
	})
}

func (m *Manager) IsAuthenticated(r *http.Request) bool {
	c, err := r.Cookie(SessionCookieName)
	if err != nil || c.Value == "" {
		return false
	}
	return m.ValidateSessionToken(c.Value)
}

// Middleware protects every route except /login and /static/*.
func (m *Manager) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" || strings.HasPrefix(r.URL.Path, "/static/") {
			next.ServeHTTP(w, r)
			return
		}

		if m.IsAuthenticated(r) {
			next.ServeHTTP(w, r)
			return
		}

		// htmx partial requests should trigger a full-page redirect to /login.
		if r.Header.Get("HX-Request") == "true" {
			nextTarget := "/"
			if cur := r.Header.Get("HX-Current-URL"); cur != "" {
				if parsed, err := url.Parse(cur); err == nil {
					nextTarget = SafeRedirectTarget(parsed.RequestURI())
				}
			}
			w.Header().Set("HX-Redirect", loginRedirectURL(nextTarget))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		// JSON API requests (e.g. autosave) get a 401 JSON response.
		if strings.HasPrefix(r.URL.Path, "/_api/") {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"sessão expirada"}`))
			return
		}

		nextTarget := SafeRedirectTarget(r.URL.RequestURI())
		http.Redirect(w, r, loginRedirectURL(nextTarget), http.StatusSeeOther)
	})
}

func loginRedirectURL(nextTarget string) string {
	if nextTarget == "" || nextTarget == "/" {
		return "/login"
	}
	return "/login?next=" + url.QueryEscape(nextTarget)
}

// SafeRedirectTarget validates the `next` parameter to prevent open redirects.
// It only permits relative paths on the same origin.
func SafeRedirectTarget(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") {
		return "/"
	}
	if strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, `/\`) {
		return "/"
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c < 0x20 || c == 0x7f || c == '\\' {
			return "/"
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "/"
	}
	if u.Scheme != "" || u.Host != "" || u.User != nil {
		return "/"
	}
	if u.Path == "/login" || strings.HasPrefix(u.Path, "/login/") {
		return "/"
	}
	return raw
}

// ClientIP extracts the caller IP address for rate limiting.
func (m *Manager) ClientIP(r *http.Request) string {
	if m.trustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			for _, part := range parts {
				ip := strings.TrimSpace(part)
				if net.ParseIP(ip) != nil {
					return ip
				}
			}
		}
		if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
			if net.ParseIP(xri) != nil {
				return xri
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}
