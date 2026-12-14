package config

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestLoadDotEnvSingleQuotesPreservesDollar(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	content := `
# comentário
DATABASE_URL="postgresql://user:pass@host/db?sslmode=require&channel_binding=require"
PASSWORD_HASH='$2a$12$abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGH'
SESSION_SECRET=0123456789abcdef0123456789abcdef
COOKIE_SECURE=false
`
	if err := os.WriteFile(envPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, key := range []string{"DATABASE_URL", "PASSWORD_HASH", "SESSION_SECRET", "COOKIE_SECURE"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}

	if err := loadDotEnv(envPath); err != nil {
		t.Fatalf("loadDotEnv failed: %v", err)
	}
	if got := os.Getenv("PASSWORD_HASH"); got != "$2a$12$abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGH" {
		t.Fatalf("PASSWORD_HASH corrupted: %q", got)
	}
	if _, err := pgxpool.ParseConfig(os.Getenv("DATABASE_URL")); err != nil {
		t.Fatalf("pgxpool.ParseConfig failed on Neon URL with channel_binding=require: %v", err)
	}
}

func TestSecretRedactedInLogs(t *testing.T) {
	t.Parallel()

	secret := NewSecret("super-sensitive-password-hash")
	if secret.String() != "[REDACTED]" {
		t.Fatalf("String() = %q, want [REDACTED]", secret.String())
	}

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	logger.Info("config_loaded", slog.Any("password_hash", secret))

	logged := buf.String()
	if strings.Contains(logged, "super-sensitive") {
		t.Fatalf("secret leaked in structured log: %s", logged)
	}
	if !strings.Contains(logged, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] in structured log: %s", logged)
	}
}

func TestValidateRequiredRejectsMissingAndShortSecret(t *testing.T) {
	t.Parallel()

	if err := validateRequired("", "", ""); err == nil {
		t.Fatal("expected error for missing env vars")
	}
	if err := validateRequired("postgres://localhost/db", "$2a$12$hash", "short"); err == nil {
		t.Fatal("expected error for short SESSION_SECRET")
	}
	if err := validateRequired("postgres://localhost/db", "$2a$12$hash", "0123456789abcdef"); err != nil {
		t.Fatalf("unexpected error for valid config: %v", err)
	}
}
