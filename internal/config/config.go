package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultSessionTTL     = 30 * 24 * time.Hour
	defaultPort           = "8080"
	minSessionSecretBytes = 16
	redactedValue         = "[REDACTED]"
)

// Secret wraps sensitive configuration values so they are never leaked in
// structured logs or string formatting.
type Secret struct {
	value string
}

func NewSecret(raw string) Secret {
	return Secret{value: raw}
}

func (s Secret) Value() string {
	return s.value
}

func (s Secret) Bytes() []byte {
	return []byte(s.value)
}

func (s Secret) String() string {
	return redactedValue
}

func (s Secret) LogValue() slog.Value {
	return slog.StringValue(redactedValue)
}

type Config struct {
	Port          string
	DatabaseURL   Secret
	PasswordHash  Secret
	SessionSecret Secret
	CookieSecure  bool
	TrustProxy    bool
	SessionTTL    time.Duration
}

// Load reads configuration from the process environment (loading .env first
// when present without overwriting already-defined variables) and validates
// all required invariants before startup.
func Load() (Config, error) {
	if err := loadDotEnv(".env"); err != nil {
		return Config{}, fmt.Errorf("load .env file: %w", err)
	}

	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = defaultPort
	}

	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	passwordHash := strings.TrimSpace(os.Getenv("PASSWORD_HASH"))
	sessionSecret := strings.TrimSpace(os.Getenv("SESSION_SECRET"))

	cookieSecure, err := parseBoolEnv("COOKIE_SECURE", true)
	if err != nil {
		return Config{}, err
	}

	trustProxy, err := parseBoolEnv("TRUST_PROXY", true)
	if err != nil {
		return Config{}, err
	}

	if err := validateRequired(databaseURL, passwordHash, sessionSecret); err != nil {
		return Config{}, err
	}

	return Config{
		Port:          port,
		DatabaseURL:   NewSecret(databaseURL),
		PasswordHash:  NewSecret(passwordHash),
		SessionSecret: NewSecret(sessionSecret),
		CookieSecure:  cookieSecure,
		TrustProxy:    trustProxy,
		SessionTTL:    DefaultSessionTTL,
	}, nil
}

func validateRequired(databaseURL, passwordHash, sessionSecret string) error {
	var missing []string
	if databaseURL == "" {
		missing = append(missing, "DATABASE_URL")
	}
	if passwordHash == "" {
		missing = append(missing, "PASSWORD_HASH")
	}
	if sessionSecret == "" {
		missing = append(missing, "SESSION_SECRET")
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required environment variables: %s", strings.Join(missing, ", "))
	}
	if len(sessionSecret) < minSessionSecretBytes {
		return errors.New("SESSION_SECRET must be at least 16 bytes (32+ recommended)")
	}
	return nil
}

func parseBoolEnv(key string, defaultVal bool) (bool, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return defaultVal, nil
	}
	parsed, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("invalid boolean for %s: %w", key, err)
	}
	return parsed, nil
}
