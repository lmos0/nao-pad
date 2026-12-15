package note

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	// MaxImageBytes caps individual uploaded images at 5 MiB.
	MaxImageBytes = 5 << 20

	imageIDEntropyBytes = 16
	imageIDHexLength    = imageIDEntropyBytes * 2
	webpMinHeaderBytes  = 12
)

var (
	ErrInvalidImageID       = errors.New("invalid image id")
	ErrEmptyImage           = errors.New("image is empty")
	ErrImageTooLarge        = errors.New("image exceeds maximum size")
	ErrUnsupportedImageType = errors.New("unsupported image content type")
)

// ImageID is a validated, 32-character lowercase hex identifier for a stored image.
type ImageID struct {
	value string
}

// NewImageID generates a cryptographically random ImageID.
func NewImageID() (ImageID, error) {
	buf := make([]byte, imageIDEntropyBytes)
	if _, err := rand.Read(buf); err != nil {
		return ImageID{}, fmt.Errorf("generate image id: %w", err)
	}
	return ImageID{value: hex.EncodeToString(buf)}, nil
}

// ParseImageID validates a raw hex identifier into an ImageID.
func ParseImageID(raw string) (ImageID, error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != imageIDHexLength {
		return ImageID{}, ErrInvalidImageID
	}
	for i := 0; i < len(trimmed); i++ {
		if !isLowerHex(trimmed[i]) {
			return ImageID{}, ErrInvalidImageID
		}
	}
	return ImageID{value: trimmed}, nil
}

// MustParseImageID parses a trusted ImageID literal in tests or fixtures.
func MustParseImageID(raw string) ImageID {
	parsed, err := ParseImageID(raw)
	if err != nil {
		panic(err)
	}
	return parsed
}

func (id ImageID) String() string {
	return id.value
}

func (id ImageID) IsZero() bool {
	return id.value == ""
}

// Image represents a validated raster image persisted in PostgreSQL.
type Image struct {
	ID          ImageID
	NotePath    NotePath
	ContentType string
	Data        []byte
	SizeBytes   int64
	SHA256      string
	CreatedAt   time.Time
}

// NewImage validates raw image bytes, detects their real raster MIME type,
// computes the SHA-256 digest, and mints a fresh ImageID.
func NewImage(notePath NotePath, data []byte, createdAt time.Time) (*Image, error) {
	if len(data) == 0 {
		return nil, ErrEmptyImage
	}
	if len(data) > MaxImageBytes {
		return nil, ErrImageTooLarge
	}

	contentType, err := detectAllowedImageType(data)
	if err != nil {
		return nil, err
	}

	id, err := NewImageID()
	if err != nil {
		return nil, err
	}

	sum := sha256.Sum256(data)
	return &Image{
		ID:          id,
		NotePath:    notePath,
		ContentType: contentType,
		Data:        slices.Clone(data),
		SizeBytes:   int64(len(data)),
		SHA256:      hex.EncodeToString(sum[:]),
		CreatedAt:   createdAt.UTC(),
	}, nil
}

func detectAllowedImageType(data []byte) (string, error) {
	detected := http.DetectContentType(data)
	switch detected {
	case "image/png", "image/jpeg", "image/gif":
		if _, _, err := image.DecodeConfig(bytes.NewReader(data)); err != nil {
			return "", fmt.Errorf("invalid %s header: %w", detected, ErrUnsupportedImageType)
		}
		return detected, nil
	case "image/webp":
		if !hasValidWebPHeader(data) {
			return "", ErrUnsupportedImageType
		}
		return detected, nil
	default:
		return "", ErrUnsupportedImageType
	}
}

func hasValidWebPHeader(data []byte) bool {
	if len(data) < webpMinHeaderBytes {
		return false
	}
	return bytes.Equal(data[0:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP"))
}

func isLowerHex(ch byte) bool {
	return (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')
}
