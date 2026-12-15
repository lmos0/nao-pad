CREATE TABLE IF NOT EXISTS note_images (
    id TEXT PRIMARY KEY,
    note_path TEXT NOT NULL DEFAULT '',
    content_type TEXT NOT NULL,
    size_bytes BIGINT NOT NULL,
    sha256 TEXT NOT NULL,
    data BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_note_images_note_path
    ON note_images (note_path);
