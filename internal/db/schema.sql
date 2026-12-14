CREATE EXTENSION IF NOT EXISTS pg_trgm;

CREATE TABLE IF NOT EXISTS notes (
    path TEXT PRIMARY KEY,
    title TEXT NOT NULL DEFAULT '',
    content TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    search_vector tsvector GENERATED ALWAYS AS (
        setweight(to_tsvector('portuguese', coalesce(title, '')), 'A') ||
        setweight(to_tsvector('portuguese', coalesce(content, '')), 'B')
    ) STORED
);

CREATE INDEX IF NOT EXISTS idx_notes_updated_at
    ON notes (updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_notes_search_vector
    ON notes USING GIN (search_vector);

CREATE INDEX IF NOT EXISTS idx_notes_title_trgm
    ON notes USING GIN (title gin_trgm_ops);

CREATE INDEX IF NOT EXISTS idx_notes_content_trgm
    ON notes USING GIN (content gin_trgm_ops);

CREATE INDEX IF NOT EXISTS idx_notes_path_trgm
    ON notes USING GIN (path gin_trgm_ops);
