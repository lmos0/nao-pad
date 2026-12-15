package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"nao-pad/internal/auth"
	"nao-pad/internal/config"
	"nao-pad/internal/db"
	"nao-pad/internal/web"
)

const (
	sessionSecretEntropyBytes = 32
	startupTimeout            = 20 * time.Second
	shutdownTimeout           = 10 * time.Second
	httpReadHeaderTimeout     = 5 * time.Second
	httpReadTimeout           = 30 * time.Second
	httpWriteTimeout          = 30 * time.Second
	httpIdleTimeout           = 60 * time.Second
)

func main() {
	hashFlag := flag.Bool("hash", false, "Gera o hash bcrypt para usar em PASSWORD_HASH e encerra")
	secretFlag := flag.Bool("gen-secret", false, "Gera um SESSION_SECRET aleatório e encerra")
	flag.Parse()

	if *secretFlag {
		if err := runGenerateSecret(); err != nil {
			// Best-effort CLI error output before exiting non-zero.
			_, _ = fmt.Fprintf(os.Stderr, "erro ao gerar segredo: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if *hashFlag {
		if err := runHashPassword(); err != nil {
			// Best-effort CLI error output before exiting non-zero.
			_, _ = fmt.Fprintf(os.Stderr, "erro ao gerar hash: %v\n", err)
			os.Exit(1)
		}
		return
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	if err := runServer(logger); err != nil {
		logger.Error("server_exited_with_error", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

func runGenerateSecret() error {
	buf := make([]byte, sessionSecretEntropyBytes)
	if _, err := rand.Read(buf); err != nil {
		return err
	}
	fmt.Println(base64.RawURLEncoding.EncodeToString(buf))
	return nil
}

func runHashPassword() error {
	// Prompt written to stderr so stdout only emits the generated bcrypt hash.
	_, _ = fmt.Fprint(os.Stderr, "Digite a senha e pressione Enter: ")
	scanner := bufio.NewScanner(os.Stdin)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return err
		}
		return errors.New("nenhuma senha informada")
	}
	password := strings.TrimRight(scanner.Text(), "\r\n")
	if password == "" {
		return errors.New("a senha não pode ser vazia")
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	fmt.Println(hash)
	return nil
}

func runServer(logger *slog.Logger) error {
	appConfig, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store, err := initStore(ctx, appConfig.DatabaseURL.Value())
	if err != nil {
		return err
	}
	defer store.Close()

	clock := func() time.Time { return time.Now().UTC() }

	authManager := auth.NewManager(auth.Options{
		PasswordHash:  appConfig.PasswordHash.Value(),
		SessionSecret: appConfig.SessionSecret.Bytes(),
		CookieSecure:  appConfig.CookieSecure,
		TrustProxy:    appConfig.TrustProxy,
		SessionTTL:    appConfig.SessionTTL,
		Clock:         clock,
	})

	webServer, err := web.NewServer(store, authManager, web.ServerOptions{
		Logger:   logger,
		Clock:    clock,
		Markdown: web.NewMarkdownRenderer(),
		Images:   store,
	})
	if err != nil {
		return fmt.Errorf("initialize web server: %w", err)
	}

	httpServer := &http.Server{
		Addr:              ":" + appConfig.Port,
		Handler:           webServer,
		ReadHeaderTimeout: httpReadHeaderTimeout,
		ReadTimeout:       httpReadTimeout,
		WriteTimeout:      httpWriteTimeout,
		IdleTimeout:       httpIdleTimeout,
	}

	return serveWithGracefulShutdown(ctx, logger, httpServer, appConfig.Port)
}

func initStore(ctx context.Context, databaseURL string) (*db.PostgresStore, error) {
	initCtx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()

	store, err := db.NewPostgresStore(initCtx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("connect database: %w", err)
	}
	if err := store.Migrate(initCtx); err != nil {
		store.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	return store, nil
}

func serveWithGracefulShutdown(ctx context.Context, logger *slog.Logger, httpServer *http.Server, port string) error {
	errCh := make(chan error, 1)
	go func() {
		logger.Info("server_started", slog.String("port", port))
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return fmt.Errorf("http listen: %w", err)
	case <-ctx.Done():
		logger.Info("server_shutting_down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("http shutdown: %w", err)
		}
		logger.Info("server_stopped")
		return nil
	}
}
