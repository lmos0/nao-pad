package db

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"nao-pad/internal/note"
)

func (s *PostgresStore) SaveImage(ctx context.Context, img *note.Image) error {
	if img == nil || img.ID.IsZero() {
		return note.ErrInvalidImageID
	}

	_, err := s.pool.Exec(ctx, `
		INSERT INTO note_images (id, note_path, content_type, size_bytes, sha256, data, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`,
		img.ID.String(),
		img.NotePath.String(),
		img.ContentType,
		img.SizeBytes,
		img.SHA256,
		img.Data,
		img.CreatedAt.UTC(),
	)
	if err != nil {
		return fmt.Errorf("save image: %w", err)
	}
	return nil
}

func (s *PostgresStore) GetImage(ctx context.Context, id note.ImageID) (*note.Image, error) {
	var rawID string
	var rawNotePath string
	var result note.Image

	err := s.pool.QueryRow(ctx, `
		SELECT id, note_path, content_type, size_bytes, sha256, data, created_at
		FROM note_images
		WHERE id = $1
	`, id.String()).Scan(
		&rawID,
		&rawNotePath,
		&result.ContentType,
		&result.SizeBytes,
		&result.SHA256,
		&result.Data,
		&result.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, note.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get image: %w", err)
	}

	parsedID, err := note.ParseImageID(rawID)
	if err != nil {
		return nil, fmt.Errorf("parse stored image id: %w", err)
	}
	result.ID = parsedID

	if rawNotePath != "" {
		parsedPath, err := note.ParseNotePath(rawNotePath)
		if err != nil {
			return nil, fmt.Errorf("parse stored image note path: %w", err)
		}
		result.NotePath = parsedPath
	}

	result.CreatedAt = result.CreatedAt.UTC()
	return &result, nil
}
