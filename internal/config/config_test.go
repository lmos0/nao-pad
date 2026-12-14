package config

import (
	"os"
	"path/filepath"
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

	// Ensure clean env for test keys
	for _, k := range []string{"DATABASE_URL", "PASSWORD_HASH", "SESSION_SECRET", "COOKIE_SECURE"} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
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
