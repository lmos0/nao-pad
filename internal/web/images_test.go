package web

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"nao-pad/internal/note"
)

func makeTestPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(1, 1, color.RGBA{R: 37, G: 99, B: 235, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode test png: %v", err)
	}
	return buf.Bytes()
}

func newImageUploadRequest(t *testing.T, fieldName, filename string, data []byte, notePath string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	if notePath != "" {
		if err := writer.WriteField("note_path", notePath); err != nil {
			t.Fatalf("write note_path field: %v", err)
		}
	}
	if fieldName != "" {
		part, err := writer.CreateFormFile(fieldName, filename)
		if err != nil {
			t.Fatalf("create form file: %v", err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatalf("write form file data: %v", err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/_api/images", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req
}

func TestImageUploadServeCacheAndPreview(t *testing.T) {
	t.Parallel()

	server, _, cookie := newTestServer(t)
	pngBytes := makeTestPNGBytes(t)

	// 1. Upload valid PNG
	uploadReq := newImageUploadRequest(t, "image", "print.png", pngBytes, "prints/tela")
	uploadReq.AddCookie(cookie)
	uploadRec := httptest.NewRecorder()
	server.ServeHTTP(uploadRec, uploadReq)

	if uploadRec.Code != http.StatusCreated {
		t.Fatalf("upload status = %d, want 201; body=%s", uploadRec.Code, uploadRec.Body.String())
	}

	var uploaded uploadImageResponse
	if err := json.Unmarshal(uploadRec.Body.Bytes(), &uploaded); err != nil {
		t.Fatalf("decode upload response: %v", err)
	}
	if uploaded.ContentType != "image/png" || uploaded.SizeBytes != int64(len(pngBytes)) {
		t.Fatalf("unexpected upload response: %+v", uploaded)
	}
	wantURL := "/_api/images/" + uploaded.ID
	if uploaded.URL != wantURL {
		t.Fatalf("uploaded URL = %q, want %q", uploaded.URL, wantURL)
	}

	// 2. Fetch uploaded image with security and cache headers
	getReq := httptest.NewRequest(http.MethodGet, uploaded.URL, nil)
	getReq.AddCookie(cookie)
	getRec := httptest.NewRecorder()
	server.ServeHTTP(getRec, getReq)

	if getRec.Code != http.StatusOK {
		t.Fatalf("get image status = %d, want 200", getRec.Code)
	}
	if !bytes.Equal(getRec.Body.Bytes(), pngBytes) {
		t.Fatal("downloaded image bytes do not match uploaded PNG")
	}
	if ct := getRec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("Content-Type = %q, want image/png", ct)
	}
	if csp := getRec.Header().Get("Content-Security-Policy"); csp != "default-src 'none'; sandbox" {
		t.Fatalf("CSP = %q, want sandbox policy", csp)
	}
	if cc := getRec.Header().Get("Cache-Control"); !strings.Contains(cc, "private") || !strings.Contains(cc, "immutable") {
		t.Fatalf("Cache-Control = %q, want private + immutable", cc)
	}
	etag := getRec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag header on image response")
	}

	// 3. Conditional request with ETag returns 304 Not Modified
	condReq := httptest.NewRequest(http.MethodGet, uploaded.URL, nil)
	condReq.AddCookie(cookie)
	condReq.Header.Set("If-None-Match", "W/"+etag)
	condRec := httptest.NewRecorder()
	server.ServeHTTP(condRec, condReq)

	if condRec.Code != http.StatusNotModified {
		t.Fatalf("conditional GET status = %d, want 304", condRec.Code)
	}
	if condRec.Body.Len() != 0 {
		t.Fatalf("expected empty 304 body, got %d bytes", condRec.Body.Len())
	}

	// 4. Markdown preview preserves relative /_api/images/{id} <img>
	form := url.Values{"content": {"![print](" + uploaded.URL + ")"}}
	prevReq := httptest.NewRequest(http.MethodPost, "/_partials/preview", strings.NewReader(form.Encode()))
	prevReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	prevReq.AddCookie(cookie)
	prevRec := httptest.NewRecorder()
	server.ServeHTTP(prevRec, prevReq)

	if prevRec.Code != http.StatusOK {
		t.Fatalf("preview status = %d, want 200", prevRec.Code)
	}
	if !strings.Contains(prevRec.Body.String(), `<img src="`+uploaded.URL+`" alt="print">`) {
		t.Fatalf("expected rendered <img> in preview, got:\n%s", prevRec.Body.String())
	}
}

func TestImageEndpointsRejectInvalidAndUnauthenticatedRequests(t *testing.T) {
	t.Parallel()

	server, _, cookie := newTestServer(t)
	pngBytes := makeTestPNGBytes(t)

	t.Run("unauthenticated upload returns 401", func(t *testing.T) {
		t.Parallel()
		req := newImageUploadRequest(t, "image", "print.png", pngBytes, "prints/a")
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("unauthenticated download returns 401", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/_api/images/0123456789abcdef0123456789abcdef", nil)
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("svg disguised as png returns 415", func(t *testing.T) {
		t.Parallel()
		svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
		req := newImageUploadRequest(t, "image", "fake.png", svg, "prints/a")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Fatalf("status = %d, want 415; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("oversized image returns 413", func(t *testing.T) {
		t.Parallel()
		big := make([]byte, note.MaxImageBytes+10)
		copy(big, pngBytes)
		req := newImageUploadRequest(t, "image", "huge.png", big, "prints/a")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want 413; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("invalid note path returns 400", func(t *testing.T) {
		t.Parallel()
		req := newImageUploadRequest(t, "image", "print.png", pngBytes, "login")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("missing image field returns 400", func(t *testing.T) {
		t.Parallel()
		req := newImageUploadRequest(t, "", "", nil, "prints/a")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("invalid image id returns 400 and missing returns 404", func(t *testing.T) {
		t.Parallel()
		badReq := httptest.NewRequest(http.MethodGet, "/_api/images/invalido", nil)
		badReq.AddCookie(cookie)
		badRec := httptest.NewRecorder()
		server.ServeHTTP(badRec, badReq)
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("bad id status = %d, want 400", badRec.Code)
		}

		missingReq := httptest.NewRequest(http.MethodGet, "/_api/images/0123456789abcdef0123456789abcdef", nil)
		missingReq.AddCookie(cookie)
		missingRec := httptest.NewRecorder()
		server.ServeHTTP(missingRec, missingReq)
		if missingRec.Code != http.StatusNotFound {
			t.Fatalf("missing id status = %d, want 404", missingRec.Code)
		}
	})
}
