package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const DefaultSessionTTL = 30 * 24 * time.Hour

type Config struct {
	Port          string
	DatabaseURL   string
	PasswordHash  string
	SessionSecret []byte
	CookieSecure  bool
	TrustProxy    bool
	SessionTTL    time.Duration
}

func Load() (Config, error) {
	if err := loadDotEnv(".env"); err != nil {
		return Config{}, fmt.Errorf("ler arquivo .env: %w", err)
	}

	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = "8080"
	}

	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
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

	var missing []string
	if dbURL == "" {
		missing = append(missing, "DATABASE_URL")
	}
	if passwordHash == "" {
		missing = append(missing, "PASSWORD_HASH")
	}
	if sessionSecret == "" {
		missing = append(missing, "SESSION_SECRET")
	}
	if len(missing) > 0 {
		return Config{}, fmt.Errorf("variáveis de ambiente obrigatórias ausentes: %s", strings.Join(missing, ", "))
	}
	if len(sessionSecret) < 16 {
		return Config{}, errors.New("SESSION_SECRET deve ter pelo menos 16 caracteres (recomendado 32+)")
	}

	return Config{
		Port:          port,
		DatabaseURL:   dbURL,
		PasswordHash:  passwordHash,
		SessionSecret: []byte(sessionSecret),
		CookieSecure:  cookieSecure,
		TrustProxy:    trustProxy,
		SessionTTL:    DefaultSessionTTL,
	}, nil
}

func parseBoolEnv(key string, defaultVal bool) (bool, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return defaultVal, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("valor inválido para %s: %w", key, err)
	}
	return v, nil
}
