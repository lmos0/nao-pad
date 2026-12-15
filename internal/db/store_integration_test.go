//go:build integration

package db

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	"nao-pad/internal/note"
)

func TestPostgresStoreLifecycleAndPortugueseSearch(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if databaseURL == "" {
		t.Skip("DATABASE_URL not set; skipping Postgres integration test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	store, err := NewPostgresStore(ctx, databaseURL)
	if err != nil {
		t.Fatalf("NewPostgresStore failed: %v", err)
	}
	t.Cleanup(store.Close)

	// Run Migrate twice to verify idempotency.
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("first Migrate failed: %v", err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate failed: %v", err)
	}

	pathA := note.MustParseNotePath("ci/integracao/fts")
	pathB := note.MustParseNotePath("ci/integracao/trigram")
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		_ = store.Delete(cleanupCtx, pathA)
		_ = store.Delete(cleanupCtx, pathB)
	})

	// 1. Missing note returns note.ErrNotFound
	if _, err := store.Get(ctx, pathA); !errors.Is(err, note.ErrNotFound) {
		t.Fatalf("Get missing note error = %v, want note.ErrNotFound", err)
	}

	// 2. Upsert + Get + Title extraction
	savedA, err := store.Upsert(ctx, pathA, "# Anotações de Arquitetura\nEstudando buscas em português com <script>alert(1)</script> e PostgreSQL.")
	if err != nil {
		t.Fatalf("Upsert pathA failed: %v", err)
	}
	if savedA.Title != "Anotações de Arquitetura" {
		t.Fatalf("savedA.Title = %q, want %q", savedA.Title, "Anotações de Arquitetura")
	}

	fetchedA, err := store.Get(ctx, pathA)
	if err != nil {
		t.Fatalf("Get pathA failed: %v", err)
	}
	if fetchedA.Content != savedA.Content {
		t.Fatalf("fetched content mismatch: got %q, want %q", fetchedA.Content, savedA.Content)
	}

	// 3. Second note for ordering & trigram partial search
	if _, err := store.Upsert(ctx, pathB, "# Compras da Semana\nComprar cafeteira italiana e filtros."); err != nil {
		t.Fatalf("Upsert pathB failed: %v", err)
	}

	summaries, err := store.List(ctx)
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(summaries) < 2 {
		t.Fatalf("expected at least 2 summaries, got %d", len(summaries))
	}

	// 4. Accent-insensitive Portuguese FTS ("anotacoes portugues" matches "Anotações" + "português")
	//    and preserves accents + escapes XSS in ts_headline.
	ftsResults, err := store.Search(ctx, "anotacoes portugues")
	if err != nil {
		t.Fatalf("Search FTS failed: %v", err)
	}
	if len(ftsResults) == 0 || ftsResults[0].Path.String() != pathA.String() {
		t.Fatalf("expected pathA as top FTS result, got %+v", ftsResults)
	}
	snippet := string(ftsResults[0].SnippetHTML)
	if !strings.Contains(snippet, "<mark>português</mark>") {
		t.Fatalf("expected accented <mark>português</mark> highlight in snippet, got %q", snippet)
	}
	if strings.Contains(snippet, "<script>") {
		t.Fatalf("raw <script> tag leaked in snippet: %q", snippet)
	}

	// 5. Portuguese stemming ("estudar busca" matches "Estudando buscas")
	stemResults, err := store.Search(ctx, "estudar busca")
	if err != nil {
		t.Fatalf("Search stemming failed: %v", err)
	}
	if len(stemResults) == 0 || stemResults[0].Path.String() != pathA.String() {
		t.Fatalf("expected pathA from Portuguese stemming search, got %+v", stemResults)
	}

	// 6. Partial-word trigram search ("feteir" matches "cafeteira", "portug" matches "português")
	trigramResults, err := store.Search(ctx, "feteir")
	if err != nil {
		t.Fatalf("Search trigram failed: %v", err)
	}
	if len(trigramResults) == 0 || trigramResults[0].Path.String() != pathB.String() {
		t.Fatalf("expected pathB from trigram partial search, got %+v", trigramResults)
	}

	unaccentPartial, err := store.Search(ctx, "portug")
	if err != nil {
		t.Fatalf("Search unaccent partial failed: %v", err)
	}
	if len(unaccentPartial) == 0 || unaccentPartial[0].Path.String() != pathA.String() {
		t.Fatalf("expected pathA from unaccent partial search, got %+v", unaccentPartial)
	}

	// 7. Image persistence + orphan cleanup when note is deleted
	var pngBuf bytes.Buffer
	imgRect := image.NewRGBA(image.Rect(0, 0, 2, 2))
	imgRect.Set(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	if err := png.Encode(&pngBuf, imgRect); err != nil {
		t.Fatalf("encode test png: %v", err)
	}
	exclusiveImg, err := note.NewImage(pathA, pngBuf.Bytes(), time.Now().UTC())
	if err != nil {
		t.Fatalf("NewImage exclusive failed: %v", err)
	}
	sharedImg, err := note.NewImage(pathA, pngBuf.Bytes(), time.Now().UTC())
	if err != nil {
		t.Fatalf("NewImage shared failed: %v", err)
	}
	if err := store.SaveImage(ctx, exclusiveImg); err != nil {
		t.Fatalf("SaveImage exclusive failed: %v", err)
	}
	if err := store.SaveImage(ctx, sharedImg); err != nil {
		t.Fatalf("SaveImage shared failed: %v", err)
	}
	fetchedImg, err := store.GetImage(ctx, exclusiveImg.ID)
	if err != nil {
		t.Fatalf("GetImage failed: %v", err)
	}
	if !bytes.Equal(fetchedImg.Data, pngBuf.Bytes()) || fetchedImg.ContentType != "image/png" {
		t.Fatalf("fetched image mismatch: type=%q len=%d", fetchedImg.ContentType, len(fetchedImg.Data))
	}

	// Reference sharedImg from pathB so deleting pathA keeps sharedImg alive.
	if _, err := store.Upsert(ctx, pathB, "# Compras\n![print](/_api/images/"+sharedImg.ID.String()+")"); err != nil {
		t.Fatalf("Upsert pathB with shared image failed: %v", err)
	}

	// 8. Delete removes pathA and its exclusive image, preserving sharedImg
	if err := store.Delete(ctx, pathA); err != nil {
		t.Fatalf("Delete pathA failed: %v", err)
	}
	if _, err := store.Get(ctx, pathA); !errors.Is(err, note.ErrNotFound) {
		t.Fatalf("Get deleted note error = %v, want note.ErrNotFound", err)
	}
	if _, err := store.GetImage(ctx, exclusiveImg.ID); !errors.Is(err, note.ErrNotFound) {
		t.Fatalf("expected exclusive image to be deleted, got err = %v", err)
	}
	if _, err := store.GetImage(ctx, sharedImg.ID); err != nil {
		t.Fatalf("expected shared image to survive pathA deletion, got err = %v", err)
	}
}
