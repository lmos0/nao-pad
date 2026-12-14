CREATE EXTENSION IF NOT EXISTS unaccent;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_ts_config c
        JOIN pg_namespace n ON n.oid = c.cfgnamespace
        WHERE n.nspname = 'public' AND c.cfgname = 'portuguese_unaccent'
    ) THEN
        CREATE TEXT SEARCH CONFIGURATION public.portuguese_unaccent (COPY = pg_catalog.portuguese);
        ALTER TEXT SEARCH CONFIGURATION public.portuguese_unaccent
            ALTER MAPPING FOR hword, hword_part, word
            WITH public.unaccent, pg_catalog.portuguese_stem;
    END IF;
END
$$;

CREATE OR REPLACE FUNCTION public.immutable_unaccent(text)
RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE STRICT AS
$$ SELECT public.unaccent('public.unaccent'::regdictionary, $1) $$;

DROP INDEX IF EXISTS idx_notes_search_vector;
ALTER TABLE notes DROP COLUMN IF EXISTS search_vector;
ALTER TABLE notes ADD COLUMN search_vector tsvector GENERATED ALWAYS AS (
    setweight(to_tsvector('public.portuguese_unaccent'::regconfig, coalesce(title, '')), 'A') ||
    setweight(to_tsvector('public.portuguese_unaccent'::regconfig, coalesce(content, '')), 'B')
) STORED;

CREATE INDEX IF NOT EXISTS idx_notes_search_vector
    ON notes USING GIN (search_vector);

CREATE INDEX IF NOT EXISTS idx_notes_title_unaccent_trgm
    ON notes USING GIN (public.immutable_unaccent(title) gin_trgm_ops);

CREATE INDEX IF NOT EXISTS idx_notes_content_unaccent_trgm
    ON notes USING GIN (public.immutable_unaccent(content) gin_trgm_ops);

CREATE INDEX IF NOT EXISTS idx_notes_path_unaccent_trgm
    ON notes USING GIN (public.immutable_unaccent(path) gin_trgm_ops);
