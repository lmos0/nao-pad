package db

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"html"
	"html/template"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schemaSQL string

const (
	hlStartToken = "___NAOPAD_HL_START___"
	hlEndToken   = "___NAOPAD_HL_END___"
)

type Note struct {
	Path      string    `json:"path"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	UpdatedAt time.Time `json:"updated_at"`
}

type NoteSummary struct {
	Path      string    `json:"path"`
	Title     string    `json:"title"`
	UpdatedAt time.Time `json:"updated_at"`
}

type SearchResult struct {
	Path        string
	Title       string
	SnippetHTML template.HTML
	UpdatedAt   time.Time
}

type Store interface {
	Get(ctx context.Context, notePath string) (*Note, error)
	Upsert(ctx context.Context, notePath, content string) (*Note, error)
	Delete(ctx context.Context, notePath string) error
	List(ctx context.Context) ([]NoteSummary, error)
	Search(ctx context.Context, query string) ([]SearchResult, error)
	Close()
}

type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(ctx context.Context, databaseURL string) (*PostgresStore, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse DATABASE_URL: %w", err)
	}
	// Tuned for Neon serverless autosuspend + Render free tier.
	cfg.MaxConns = 5
	cfg.MinConns = 0
	cfg.MaxConnIdleTime = 2 * time.Minute
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.HealthCheckPeriod = 1 * time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("conectar ao Postgres: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping Postgres: %w", err)
	}
	return &PostgresStore{pool: pool}, nil
}

func (s *PostgresStore) Migrate(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, schemaSQL); err != nil {
		return fmt.Errorf("executar migração inicial: %w", err)
	}
	return nil
}

func (s *PostgresStore) Close() {
	s.pool.Close()
}

func (s *PostgresStore) Get(ctx context.Context, notePath string) (*Note, error) {
	var n Note
	err := s.pool.QueryRow(ctx, `
		SELECT path, title, content, updated_at
		FROM notes
		WHERE path = $1
	`, notePath).Scan(&n.Path, &n.Title, &n.Content, &n.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("buscar nota %q: %w", notePath, err)
	}
	return &n, nil
}

func (s *PostgresStore) Upsert(ctx context.Context, notePath, content string) (*Note, error) {
	title := ExtractTitle(content, notePath)
	var n Note
	err := s.pool.QueryRow(ctx, `
		INSERT INTO notes (path, title, content, updated_at)
		VALUES ($1, $2, $3, NOW())
		ON CONFLICT (path) DO UPDATE
		SET title = EXCLUDED.title,
		    content = EXCLUDED.content,
		    updated_at = NOW()
		RETURNING path, title, content, updated_at
	`, notePath, title, content).Scan(&n.Path, &n.Title, &n.Content, &n.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("salvar nota %q: %w", notePath, err)
	}
	return &n, nil
}

func (s *PostgresStore) Delete(ctx context.Context, notePath string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM notes WHERE path = $1`, notePath)
	if err != nil {
		return fmt.Errorf("excluir nota %q: %w", notePath, err)
	}
	return nil
}

func (s *PostgresStore) List(ctx context.Context) ([]NoteSummary, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT path, title, updated_at
		FROM notes
		ORDER BY updated_at DESC
	`)
	if err != nil {
		return nil, fmt.Errorf("listar notas: %w", err)
	}
	defer rows.Close()

	var notes []NoteSummary
	for rows.Next() {
		var item NoteSummary
		if err := rows.Scan(&item.Path, &item.Title, &item.UpdatedAt); err != nil {
			return nil, fmt.Errorf("ler linha de nota: %w", err)
		}
		notes = append(notes, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterar notas: %w", err)
	}
	return notes, nil
}

func (s *PostgresStore) Search(ctx context.Context, query string) ([]SearchResult, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}

	likePattern := "%" + escapeLike(q) + "%"
	headlineOpts := fmt.Sprintf(
		"StartSel=%s, StopSel=%s, MaxWords=26, MinWords=10, ShortWord=2, MaxFragments=2, FragmentDelimiter= ... ",
		hlStartToken,
		hlEndToken,
	)

	rows, err := s.pool.Query(ctx, `
		WITH q AS (
			SELECT websearch_to_tsquery('portuguese', $1) AS tsq
		)
		SELECT
			n.path,
			n.title,
			n.updated_at,
			ts_headline('portuguese', n.content, q.tsq, $3) AS snippet,
			(
				ts_rank_cd(n.search_vector, q.tsq) * 2.0 +
				GREATEST(
					similarity(n.title, $1),
					similarity(n.path, $1),
					similarity(left(n.content, 500), $1) * 0.5
				)
			) AS rank
		FROM notes n, q
		WHERE
			(q.tsq <> ''::tsquery AND n.search_vector @@ q.tsq)
			OR n.title ILIKE $2 ESCAPE '\'
			OR n.path ILIKE $2 ESCAPE '\'
			OR n.content ILIKE $2 ESCAPE '\'
		ORDER BY rank DESC, n.updated_at DESC
		LIMIT 30
	`, q, likePattern, headlineOpts)
	if err != nil {
		return nil, fmt.Errorf("pesquisar notas: %w", err)
	}
	defer rows.Close()

	var results []SearchResult
	for rows.Next() {
		var r SearchResult
		var rawSnippet string
		var rank float64
		if err := rows.Scan(&r.Path, &r.Title, &r.UpdatedAt, &rawSnippet, &rank); err != nil {
			return nil, fmt.Errorf("ler resultado da busca: %w", err)
		}
		r.SnippetHTML = formatHeadlineHTML(rawSnippet)
		results = append(results, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterar resultados da busca: %w", err)
	}
	return results, nil
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// formatHeadlineHTML escapes raw content first to prevent XSS, then turns the
// ts_headline sentinel tokens into safe <mark> tags.
func formatHeadlineHTML(raw string) template.HTML {
	escaped := html.EscapeString(raw)
	replacer := strings.NewReplacer(
		hlStartToken, "<mark>",
		hlEndToken, "</mark>",
	)
	return template.HTML(replacer.Replace(escaped))
}
