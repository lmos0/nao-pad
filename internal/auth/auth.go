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
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	SessionCookieName  = "naopad_session"
	tokenVersion       = "v1"
	bcryptCost         = 12
	sessionNonceBytes  = 16
	defaultSessionTTL  = 30 * 24 * time.Hour
	clockSkewTolerance = 60 * time.Second
)

type Options struct {
	PasswordHash  string
	SessionSecret []byte
	CookieSecure  bool
	TrustProxy    bool
	SessionTTL    time.Duration
	Limiter       *RateLimiter
	Clock         func() time.Time
}

// Manager handles single-user password verification, stateless HMAC-signed
// session cookies, per-IP login rate limiting, and route protection.
type Manager struct {
	passwordHash  []byte
	sessionSecret []byte
	cookieSecure  bool
	trustProxy    bool
	sessionTTL    time.Duration
	limiter       *RateLimiter
	clock         func() time.Time
}

func NewManager(opts Options) *Manager {
	clock := opts.Clock
	if clock == nil {
		clock = utcNow
	}
	ttl := opts.SessionTTL
	if ttl <= 0 {
		ttl = defaultSessionTTL
	}
	limiter := opts.Limiter
	if limiter == nil {
		limiter = NewRateLimiter(defaultLoginBurst, defaultLoginRatePerMinute, clock)
	}
	return &Manager{
		passwordHash:  []byte(opts.PasswordHash),
		sessionSecret: slices.Clone(opts.SessionSecret),
		cookieSecure:  opts.CookieSecure,
		trustProxy:    opts.TrustProxy,
		sessionTTL:    ttl,
		limiter:       limiter,
		clock:         clock,
	}
}

// HashPassword generates a bcrypt hash suitable for PASSWORD_HASH.
func HashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return "", fmt.Errorf("generate bcrypt hash: %w", err)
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
	nonce := make([]byte, sessionNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("generate session nonce: %w", err)
	}

	now := m.clock().UTC()
	expiresAt := now.Add(m.sessionTTL)
	payload := fmt.Sprintf("%s:%d:%d:%s",
		tokenVersion,
		now.Unix(),
		expiresAt.Unix(),
		base64.RawURLEncoding.EncodeToString(nonce),
	)
	signature := m.sign([]byte(payload))

	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." +
		base64.RawURLEncoding.EncodeToString(signature), nil
}

// ValidateSessionToken verifies the HMAC signature (constant-time) and expiration.
func (m *Manager) ValidateSessionToken(token string) bool {
	encodedPayload, encodedSignature, ok := strings.Cut(token, ".")
	if !ok || strings.Contains(encodedSignature, ".") {
		return false
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(encodedPayload)
	if err != nil {
		return false
	}
	signatureBytes, err := base64.RawURLEncoding.DecodeString(encodedSignature)
	if err != nil {
		return false
	}

	if !hmac.Equal(signatureBytes, m.sign(payloadBytes)) {
		return false
	}

	return m.validateSessionPayload(string(payloadBytes))
}

func (m *Manager) validateSessionPayload(payload string) bool {
	fields := strings.Split(payload, ":")
	if len(fields) != 4 || fields[0] != tokenVersion || fields[3] == "" {
		return false
	}
	issuedAtUnix, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return false
	}
	expiresAtUnix, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil {
		return false
	}

	now := m.clock().UTC()
	if issuedAtUnix > now.Add(clockSkewTolerance).Unix() {
		return false
	}
	return now.Unix() < expiresAtUnix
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
		Expires:  time.Unix(0, 0).UTC(),
		HttpOnly: true,
		Secure:   m.cookieSecure,
		SameSite: http.SameSiteStrictMode,
	})
}

func (m *Manager) IsAuthenticated(r *http.Request) bool {
	cookie, err := r.Cookie(SessionCookieName)
	if err != nil || cookie.Value == "" {
		return false
	}
	return m.ValidateSessionToken(cookie.Value)
}

// Middleware protects every route except /login and /static/*.
func (m *Manager) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isPublicPath(r.URL.Path) || m.IsAuthenticated(r) {
			next.ServeHTTP(w, r)
			return
		}
		writeUnauthenticatedResponse(w, r)
	})
}

func isPublicPath(requestPath string) bool {
	return requestPath == "/login" || strings.HasPrefix(requestPath, "/static/")
}

func writeUnauthenticatedResponse(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("HX-Request") == "true" {
		nextTarget := extractHTMXRedirectTarget(r.Header.Get("HX-Current-URL"))
		w.Header().Set("HX-Redirect", loginRedirectURL(nextTarget))
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	if strings.HasPrefix(r.URL.Path, "/_api/") {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		// Status header already committed; write failure only indicates client disconnect.
		_, _ = w.Write([]byte(`{"error":"sessão expirada"}`))
		return
	}

	nextTarget := SafeRedirectTarget(r.URL.RequestURI())
	http.Redirect(w, r, loginRedirectURL(nextTarget), http.StatusSeeOther)
}

func extractHTMXRedirectTarget(currentURL string) string {
	if currentURL == "" {
		return "/"
	}
	parsed, err := url.Parse(currentURL)
	if err != nil {
		return "/"
	}
	return SafeRedirectTarget(parsed.RequestURI())
}

func loginRedirectURL(nextTarget string) string {
	if nextTarget == "" || nextTarget == "/" {
		return "/login"
	}
	return "/login?next=" + url.QueryEscape(nextTarget)
}

// SafeRedirectTarget validates the next parameter to prevent open redirects,
// permitting only relative same-origin paths outside /login.
func SafeRedirectTarget(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !strings.HasPrefix(trimmed, "/") {
		return "/"
	}
	if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, `/\`) {
		return "/"
	}
	if hasUnsafeRedirectChar(trimmed) {
		return "/"
	}

	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" || parsed.User != nil {
		return "/"
	}
	if parsed.Path == "/login" || strings.HasPrefix(parsed.Path, "/login/") {
		return "/"
	}
	return trimmed
}

func hasUnsafeRedirectChar(raw string) bool {
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if ch < 0x20 || ch == 0x7f || ch == '\\' {
			return true
		}
	}
	return false
}

// ClientIP extracts the caller IP address for rate limiting.
func (m *Manager) ClientIP(r *http.Request) string {
	if m.trustProxy {
		if ip := firstValidIPFromHeader(r.Header.Get("X-Forwarded-For")); ip != "" {
			return ip
		}
		if ip := strings.TrimSpace(r.Header.Get("X-Real-IP")); net.ParseIP(ip) != nil {
			return ip
		}
	}

	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

func firstValidIPFromHeader(headerValue string) string {
	if headerValue == "" {
		return ""
	}
	for _, part := range strings.Split(headerValue, ",") {
		candidate := strings.TrimSpace(part)
		if net.ParseIP(candidate) != nil {
			return candidate
		}
	}
	return ""
}
