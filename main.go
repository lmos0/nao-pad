package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"log"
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

func main() {
	hashFlag := flag.Bool("hash", false, "Gera o hash bcrypt para usar em PASSWORD_HASH e encerra")
	secretFlag := flag.Bool("gen-secret", false, "Gera um SESSION_SECRET aleatório e encerra")
	flag.Parse()

	if *secretFlag {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			log.Fatalf("erro ao gerar segredo: %v", err)
		}
		fmt.Println(base64.RawURLEncoding.EncodeToString(buf))
		return
	}

	if *hashFlag {
		fmt.Fprint(os.Stderr, "Digite a senha e pressione Enter: ")
		scanner := bufio.NewScanner(os.Stdin)
		if !scanner.Scan() {
			log.Fatal("nenhuma senha informada")
		}
		password := strings.TrimRight(scanner.Text(), "\r\n")
		if password == "" {
			log.Fatal("a senha não pode ser vazia")
		}
		hash, err := auth.HashPassword(password)
		if err != nil {
			log.Fatalf("erro ao gerar hash bcrypt: %v", err)
		}
		fmt.Println(hash)
		return
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("configuração inválida: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	initCtx, cancelInit := context.WithTimeout(ctx, 20*time.Second)
	store, err := db.NewPostgresStore(initCtx, cfg.DatabaseURL)
	if err != nil {
		cancelInit()
		log.Fatalf("erro ao conectar no banco: %v", err)
	}
	defer store.Close()

	if err := store.Migrate(initCtx); err != nil {
		cancelInit()
		log.Fatalf("erro ao aplicar schema no banco: %v", err)
	}
	cancelInit()

	authMgr := auth.NewManager(auth.Options{
		PasswordHash:  cfg.PasswordHash,
		SessionSecret: cfg.SessionSecret,
		CookieSecure:  cfg.CookieSecure,
		TrustProxy:    cfg.TrustProxy,
		SessionTTL:    cfg.SessionTTL,
	})

	webSrv, err := web.NewServer(store, authMgr)
	if err != nil {
		log.Fatalf("erro ao inicializar servidor web: %v", err)
	}

	httpSrv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           webSrv,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("nao-pad ouvindo em http://localhost:%s", cfg.Port)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		log.Fatalf("erro no servidor HTTP: %v", err)
	case <-ctx.Done():
		log.Println("encerrando servidor...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			log.Printf("erro ao encerrar servidor: %v", err)
		}
	}
}
