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

	"nao-pad/internal/note"
)

//go:embed schema.sql
var schemaSQL string

const (
	hlStartToken = "___NAOPAD_HL_START___"
	hlEndToken   = "___NAOPAD_HL_END___"

	poolMaxConns         = 5
	poolMinConns         = 0
	poolMaxConnIdleTime  = 2 * time.Minute
	poolMaxConnLifetime  = 30 * time.Minute
	poolHealthCheckEvery = 1 * time.Minute
	maxSearchResults     = 30
)

// PostgresStore implements note persistence and Portuguese FTS + trigram search.
type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(ctx context.Context, databaseURL string) (*PostgresStore, error) {
	poolConfig, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}

	// Tuned for Neon serverless autosuspend and Render free tier limits.
	poolConfig.MaxConns = poolMaxConns
	poolConfig.MinConns = poolMinConns
	poolConfig.MaxConnIdleTime = poolMaxConnIdleTime
	poolConfig.MaxConnLifetime = poolMaxConnLifetime
	poolConfig.HealthCheckPeriod = poolHealthCheckEvery

	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return nil, fmt.Errorf("create postgres pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	return &PostgresStore{pool: pool}, nil
}

func (s *PostgresStore) Migrate(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, schemaSQL); err != nil {
		return fmt.Errorf("apply initial schema: %w", err)
	}
	return nil
}

func (s *PostgresStore) Close() {
	s.pool.Close()
}

func (s *PostgresStore) Get(ctx context.Context, notePath note.NotePath) (*note.Note, error) {
	var rawPath string
	var result note.Note
	err := s.pool.QueryRow(ctx, `
		SELECT path, title, content, updated_at
		FROM notes
		WHERE path = $1
	`, notePath.String()).Scan(&rawPath, &result.Title, &result.Content, &result.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, note.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get note: %w", err)
	}

	parsedPath, err := note.ParseNotePath(rawPath)
	if err != nil {
		return nil, fmt.Errorf("parse stored note path: %w", err)
	}
	result.Path = parsedPath
	result.UpdatedAt = result.UpdatedAt.UTC()
	return &result, nil
}

func (s *PostgresStore) Upsert(ctx context.Context, notePath note.NotePath, content string) (*note.Note, error) {
	title := note.ExtractTitle(content, notePath)
	var rawPath string
	var result note.Note
	err := s.pool.QueryRow(ctx, `
		INSERT INTO notes (path, title, content, updated_at)
		VALUES ($1, $2, $3, NOW())
		ON CONFLICT (path) DO UPDATE
		SET title = EXCLUDED.title,
		    content = EXCLUDED.content,
		    updated_at = NOW()
		RETURNING path, title, content, updated_at
	`, notePath.String(), title, content).Scan(&rawPath, &result.Title, &result.Content, &result.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("upsert note: %w", err)
	}

	parsedPath, err := note.ParseNotePath(rawPath)
	if err != nil {
		return nil, fmt.Errorf("parse stored note path: %w", err)
	}
	result.Path = parsedPath
	result.UpdatedAt = result.UpdatedAt.UTC()
	return &result, nil
}

func (s *PostgresStore) Delete(ctx context.Context, notePath note.NotePath) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM notes WHERE path = $1`, notePath.String()); err != nil {
		return fmt.Errorf("delete note: %w", err)
	}
	return nil
}

func (s *PostgresStore) List(ctx context.Context) ([]note.Summary, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT path, title, updated_at
		FROM notes
		ORDER BY updated_at DESC
	`)
	if err != nil {
		return nil, fmt.Errorf("list notes: %w", err)
	}
	defer rows.Close()

	summaries := make([]note.Summary, 0)
	for rows.Next() {
		var rawPath string
		var item note.Summary
		if err := rows.Scan(&rawPath, &item.Title, &item.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan note summary: %w", err)
		}
		parsedPath, err := note.ParseNotePath(rawPath)
		if err != nil {
			return nil, fmt.Errorf("parse stored note path: %w", err)
		}
		item.Path = parsedPath
		item.UpdatedAt = item.UpdatedAt.UTC()
		summaries = append(summaries, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate note summaries: %w", err)
	}
	return summaries, nil
}

func (s *PostgresStore) Search(ctx context.Context, query string) ([]note.SearchResult, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return nil, nil
	}

	likePattern := "%" + escapeLike(trimmed) + "%"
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
		LIMIT $4
	`, trimmed, likePattern, headlineOpts, maxSearchResults)
	if err != nil {
		return nil, fmt.Errorf("search notes: %w", err)
	}
	defer rows.Close()

	results := make([]note.SearchResult, 0)
	for rows.Next() {
		var rawPath string
		var rawSnippet string
		var rank float64
		var item note.SearchResult
		if err := rows.Scan(&rawPath, &item.Title, &item.UpdatedAt, &rawSnippet, &rank); err != nil {
			return nil, fmt.Errorf("scan search result: %w", err)
		}
		parsedPath, err := note.ParseNotePath(rawPath)
		if err != nil {
			return nil, fmt.Errorf("parse stored note path: %w", err)
		}
		item.Path = parsedPath
		item.UpdatedAt = item.UpdatedAt.UTC()
		item.SnippetHTML = formatHeadlineHTML(rawSnippet)
		results = append(results, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate search results: %w", err)
	}
	return results, nil
}

func escapeLike(input string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(input)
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
