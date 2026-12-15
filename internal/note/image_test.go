package note

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
	"time"
)

func encodeTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 37, G: 99, B: 235, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func encodeTestJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

func encodeTestGIF(t *testing.T) []byte {
	t.Helper()
	img := image.NewPaletted(image.Rect(0, 0, 2, 2), color.Palette{color.White, color.Black})
	var buf bytes.Buffer
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatalf("encode gif: %v", err)
	}
	return buf.Bytes()
}

func TestParseImageID(t *testing.T) {
	t.Parallel()

	generated, err := NewImageID()
	if err != nil {
		t.Fatalf("NewImageID failed: %v", err)
	}
	if generated.IsZero() {
		t.Fatal("generated ImageID should not be zero")
	}
	parsed, err := ParseImageID(generated.String())
	if err != nil || parsed != generated {
		t.Fatalf("ParseImageID(%q) = (%q, %v), want %q", generated.String(), parsed, err, generated)
	}

	invalidCases := []string{
		"",
		"abc",
		"0123456789abcdef0123456789abcde",   // 31 chars
		"0123456789abcdef0123456789abcdef0", // 33 chars
		"0123456789ABCDEF0123456789abcdef",  // uppercase rejected
		"0123456789abcdef0123456789abcdeg",  // non-hex char
		"../../etc/passwd0123456789abcdef",
	}
	for _, raw := range invalidCases {
		if _, err := ParseImageID(raw); !errors.Is(err, ErrInvalidImageID) {
			t.Errorf("ParseImageID(%q) error = %v, want ErrInvalidImageID", raw, err)
		}
	}
}

func TestNewImageValidationAndFormats(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 14, 22, 30, 0, 0, time.UTC)
	notePath := MustParseNotePath("prints/demo")

	validCases := []struct {
		name     string
		data     []byte
		wantType string
	}{
		{name: "png", data: encodeTestPNG(t), wantType: "image/png"},
		{name: "jpeg", data: encodeTestJPEG(t), wantType: "image/jpeg"},
		{name: "gif", data: encodeTestGIF(t), wantType: "image/gif"},
		{name: "webp", data: []byte("RIFF\x14\x00\x00\x00WEBPVP8 \x08\x00\x00\x00\x00\x00\x00\x00"), wantType: "image/webp"},
	}

	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			original := append([]byte(nil), tc.data...)
			img, err := NewImage(notePath, original, now)
			if err != nil {
				t.Fatalf("NewImage(%s) failed: %v", tc.name, err)
			}
			if img.ContentType != tc.wantType {
				t.Fatalf("ContentType = %q, want %q", img.ContentType, tc.wantType)
			}
			if img.SizeBytes != int64(len(tc.data)) {
				t.Fatalf("SizeBytes = %d, want %d", img.SizeBytes, len(tc.data))
			}
			if len(img.SHA256) != 64 {
				t.Fatalf("SHA256 length = %d, want 64", len(img.SHA256))
			}
			// Mutating caller slice must not affect Image.Data.
			original[0] ^= 0xff
			if !bytes.Equal(img.Data, tc.data) {
				t.Fatal("Image.Data was mutated through caller slice")
			}
		})
	}

	t.Run("empty rejected", func(t *testing.T) {
		t.Parallel()
		if _, err := NewImage(notePath, nil, now); !errors.Is(err, ErrEmptyImage) {
			t.Fatalf("error = %v, want ErrEmptyImage", err)
		}
	})

	t.Run("oversized rejected", func(t *testing.T) {
		t.Parallel()
		oversized := make([]byte, MaxImageBytes+1)
		copy(oversized, encodeTestPNG(t))
		if _, err := NewImage(notePath, oversized, now); !errors.Is(err, ErrImageTooLarge) {
			t.Fatalf("error = %v, want ErrImageTooLarge", err)
		}
	})

	t.Run("svg and html rejected", func(t *testing.T) {
		t.Parallel()
		svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
		if _, err := NewImage(notePath, svg, now); !errors.Is(err, ErrUnsupportedImageType) {
			t.Fatalf("svg error = %v, want ErrUnsupportedImageType", err)
		}
		htmlDoc := []byte(`<html><body><script>alert(1)</script></body></html>`)
		if _, err := NewImage(notePath, htmlDoc, now); !errors.Is(err, ErrUnsupportedImageType) {
			t.Fatalf("html error = %v, want ErrUnsupportedImageType", err)
		}
	})

	t.Run("corrupted png header rejected", func(t *testing.T) {
		t.Parallel()
		fakePNG := []byte("\x89PNG\r\n\x1a\nnot-a-valid-png-body")
		if _, err := NewImage(notePath, fakePNG, now); !errors.Is(err, ErrUnsupportedImageType) {
			t.Fatalf("corrupted png error = %v, want ErrUnsupportedImageType", err)
		}
	})
}
