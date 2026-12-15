package db

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html"
	"html/template"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nao-pad/internal/note"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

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

// Migrate applies pending append-only SQL migrations in lexical order.
func (s *PostgresStore) Migrate(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)
	`); err != nil {
		return fmt.Errorf("create schema_migrations table: %w", err)
	}

	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		return fmt.Errorf("read embedded migrations: %w", err)
	}

	versions := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		versions = append(versions, entry.Name())
	}
	sort.Strings(versions)

	for _, version := range versions {
		if err := s.applyMigrationIfPending(ctx, version); err != nil {
			return err
		}
	}
	return nil
}

func (s *PostgresStore) applyMigrationIfPending(ctx context.Context, version string) error {
	var alreadyApplied bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE version = $1)
	`, version).Scan(&alreadyApplied)
	if err != nil {
		return fmt.Errorf("check migration %s: %w", version, err)
	}
	if alreadyApplied {
		return nil
	}

	sqlBytes, err := migrationsFS.ReadFile(path.Join("migrations", version))
	if err != nil {
		return fmt.Errorf("read migration %s: %w", version, err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin migration %s: %w", version, err)
	}
	defer func() {
		// Rollback is a no-op after a successful Commit.
		_ = tx.Rollback(ctx)
	}()

	if _, err := tx.Exec(ctx, string(sqlBytes)); err != nil {
		return fmt.Errorf("exec migration %s: %w", version, err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO schema_migrations (version) VALUES ($1)
		ON CONFLICT (version) DO NOTHING
	`, version); err != nil {
		return fmt.Errorf("record migration %s: %w", version, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit migration %s: %w", version, err)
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
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete note: %w", err)
	}
	defer func() {
		// Rollback is a no-op after a successful Commit.
		_ = tx.Rollback(ctx)
	}()

	if _, err := tx.Exec(ctx, `DELETE FROM notes WHERE path = $1`, notePath.String()); err != nil {
		return fmt.Errorf("delete note: %w", err)
	}

	// Clean up images uploaded for this note unless another note still references them.
	if _, err := tx.Exec(ctx, `
		DELETE FROM note_images
		WHERE note_path = $1
		  AND NOT EXISTS (
			  SELECT 1
			  FROM notes
			  WHERE content LIKE '%/_api/images/' || note_images.id || '%'
		  )
	`, notePath.String()); err != nil {
		return fmt.Errorf("delete orphan note images: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit delete note: %w", err)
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
			SELECT
				websearch_to_tsquery('public.portuguese_unaccent'::regconfig, $1) AS tsq,
				public.immutable_unaccent($1) AS unaccented_query,
				public.immutable_unaccent($2) AS unaccented_like
		)
		SELECT
			n.path,
			n.title,
			n.updated_at,
			ts_headline('public.portuguese_unaccent'::regconfig, n.content, q.tsq, $3) AS snippet,
			(
				ts_rank_cd(n.search_vector, q.tsq) * 2.0 +
				GREATEST(
					similarity(public.immutable_unaccent(n.title), q.unaccented_query),
					similarity(public.immutable_unaccent(n.path), q.unaccented_query),
					similarity(left(public.immutable_unaccent(n.content), 500), q.unaccented_query) * 0.5
				)
			) AS rank
		FROM notes n, q
		WHERE
			(q.tsq <> ''::tsquery AND n.search_vector @@ q.tsq)
			OR public.immutable_unaccent(n.title) ILIKE q.unaccented_like ESCAPE '\'
			OR public.immutable_unaccent(n.path) ILIKE q.unaccented_like ESCAPE '\'
			OR public.immutable_unaccent(n.content) ILIKE q.unaccented_like ESCAPE '\'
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
