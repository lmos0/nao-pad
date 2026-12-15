package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"nao-pad/internal/auth"
	"nao-pad/internal/note"
)

const (
	maxNoteBodyBytes         = 5 << 20 // 5 MiB
	maxLoginBodyBytes        = 8 << 10 // 8 KiB
	staticCacheMaxAgeSeconds = 3_600
	requestIDBytes           = 8
	viewCookieName           = "naopad_view"
	modeCookieName           = "naopad_mode"
)

// NoteStore defines the minimal persistence contract consumed by the web layer.
type NoteStore interface {
	Get(ctx context.Context, notePath note.NotePath) (*note.Note, error)
	Upsert(ctx context.Context, notePath note.NotePath, content string) (*note.Note, error)
	Delete(ctx context.Context, notePath note.NotePath) error
	List(ctx context.Context) ([]note.Summary, error)
	Search(ctx context.Context, query string) ([]note.SearchResult, error)
}

// ImageStore defines the minimal persistence contract for note images.
type ImageStore interface {
	SaveImage(ctx context.Context, img *note.Image) error
	GetImage(ctx context.Context, id note.ImageID) (*note.Image, error)
}

type ServerOptions struct {
	Logger   *slog.Logger
	Clock    func() time.Time
	Markdown *MarkdownRenderer
	Images   ImageStore
}

type Server struct {
	store        NoteStore
	images       ImageStore
	auth         *auth.Manager
	markdown     *MarkdownRenderer
	templates    *templateSet
	logger       *slog.Logger
	clock        func() time.Time
	assetVersion string
	handler      http.Handler
}

type requestIDContextKey struct{}

func NewServer(store NoteStore, authManager *auth.Manager, opts ServerOptions) (*Server, error) {
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	markdown := opts.Markdown
	if markdown == nil {
		markdown = NewMarkdownRenderer()
	}
	images := opts.Images
	if images == nil {
		if candidate, ok := store.(ImageStore); ok {
			images = candidate
		}
	}

	templates, err := parseTemplates(clock)
	if err != nil {
		return nil, err
	}

	server := &Server{
		store:        store,
		images:       images,
		auth:         authManager,
		markdown:     markdown,
		templates:    templates,
		logger:       logger,
		clock:        clock,
		assetVersion: computeAssetVersion(),
	}

	mux, err := server.buildMux()
	if err != nil {
		return nil, err
	}

	server.handler = server.requestIDMiddleware(
		server.recoverPanicMiddleware(
			securityHeadersMiddleware(
				authManager.Middleware(mux),
			),
		),
	)
	return server, nil
}

func (s *Server) buildMux() (*http.ServeMux, error) {
	staticSub, err := fs.Sub(assetsFS, "static")
	if err != nil {
		return nil, fmt.Errorf("load embedded static assets: %w", err)
	}
	staticHandler := http.StripPrefix("/static/", http.FileServer(http.FS(staticSub)))
	cacheHeader := fmt.Sprintf("public, max-age=%d", staticCacheMaxAgeSeconds)

	mux := http.NewServeMux()
	mux.Handle("GET /static/{file...}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", cacheHeader)
		staticHandler.ServeHTTP(w, r)
	}))

	mux.HandleFunc("GET /login", s.handleLoginGet)
	mux.HandleFunc("POST /login", s.handleLoginPost)
	mux.HandleFunc("POST /logout", s.handleLogout)

	mux.HandleFunc("GET /_partials/notes", s.handlePartialNotes)
	mux.HandleFunc("GET /_partials/search", s.handlePartialSearch)
	mux.HandleFunc("POST /_partials/preview", s.handlePartialPreview)

	mux.HandleFunc("PUT /_api/notes/{path...}", s.handleNoteSave)
	mux.HandleFunc("DELETE /_api/notes/{path...}", s.handleNoteDelete)
	mux.HandleFunc("POST /_api/images", s.handleImageUpload)
	mux.HandleFunc("GET /_api/images/{id}", s.handleImageGet)

	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/static/favicon.svg", http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /robots.txt", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		// Static plain-text response; write errors only indicate client disconnect.
		_, _ = w.Write([]byte("User-agent: *\nDisallow: /\n"))
	})

	mux.HandleFunc("GET /{$}", s.handleHome)
	mux.HandleFunc("GET /{path...}", s.handleNoteGet)
	return mux, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

func (s *Server) requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestID := generateRequestID()
		ctx := context.WithValue(r.Context(), requestIDContextKey{}, requestID)
		w.Header().Set("X-Request-ID", requestID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) recoverPanicMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recovered := recover(); recovered != nil {
				s.logger.ErrorContext(r.Context(), "http_panic_recovered",
					slog.String("request_id", requestIDFromContext(r.Context())),
					slog.String("method", r.Method),
					slog.String("path", r.URL.Path),
				)
				http.Error(w, "Erro interno do servidor", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, tmpl *template.Template, name string, data any) {
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		s.logger.ErrorContext(r.Context(), "template_render_failed",
			slog.String("request_id", requestIDFromContext(r.Context())),
			slog.String("template", name),
			slog.String("error_type", fmt.Sprintf("%T", err)),
		)
		http.Error(w, "Erro interno ao renderizar página", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	// Response headers already committed; write failure only indicates client disconnect.
	_, _ = buf.WriteTo(w)
}

type apiErrorResponse struct {
	Error string `json:"error"`
}

func (s *Server) writeJSON(w http.ResponseWriter, r *http.Request, status int, payload any) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		s.logger.ErrorContext(r.Context(), "json_encode_failed",
			slog.String("request_id", requestIDFromContext(r.Context())),
			slog.String("path", r.URL.Path),
		)
		http.Error(w, "Erro interno", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	// Response headers already committed; write failure only indicates client disconnect.
	_, _ = w.Write(encoded)
}

func (s *Server) writeJSONError(w http.ResponseWriter, r *http.Request, status int, message string) {
	s.writeJSON(w, r, status, apiErrorResponse{Error: message})
}

func decodeStrictJSON[T any](w http.ResponseWriter, r *http.Request, maxBytes int64) (T, error) {
	var payload T
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&payload); err != nil {
		return payload, err
	}
	var trailing struct{}
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return payload, errors.New("unexpected trailing JSON data")
	}
	return payload, nil
}

func generateRequestID() string {
	buf := make([]byte, requestIDBytes)
	if _, err := rand.Read(buf); err != nil {
		return "req-fallback"
	}
	return hex.EncodeToString(buf)
}

func requestIDFromContext(ctx context.Context) string {
	id, ok := ctx.Value(requestIDContextKey{}).(string)
	if !ok {
		return ""
	}
	return id
}

func sanitizeLogPath(rawPath string) string {
	cleaned := strings.TrimSpace(rawPath)
	if len(cleaned) > 120 {
		return cleaned[:120]
	}
	return cleaned
}
