package config

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// loadDotEnv loads KEY=VALUE pairs from path into the process environment if the
// file exists. Already-defined environment variables are never overwritten.
func loadDotEnv(filePath string) error {
	file, err := os.Open(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer func() {
		// Read-only file; close errors do not affect already-parsed environment entries.
		_ = file.Close()
	}()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		key, val, ok := parseDotEnvLine(scanner.Text())
		if !ok {
			continue
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		if err := os.Setenv(key, val); err != nil {
			return fmt.Errorf("set env %s: %w", key, err)
		}
	}
	return scanner.Err()
}

func parseDotEnvLine(rawLine string) (string, string, bool) {
	line := strings.TrimSpace(rawLine)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", false
	}
	line = strings.TrimPrefix(line, "export ")
	key, val, ok := strings.Cut(line, "=")
	if !ok {
		return "", "", false
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "", "", false
	}
	val = unquoteDotEnvValue(strings.TrimSpace(val))
	return key, val, true
}

func unquoteDotEnvValue(val string) string {
	if len(val) < 2 {
		return val
	}
	first, last := val[0], val[len(val)-1]
	if (first == '\'' && last == '\'') || (first == '"' && last == '"') {
		return val[1 : len(val)-1]
	}
	return val
}
