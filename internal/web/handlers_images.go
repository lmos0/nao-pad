package web

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"nao-pad/internal/note"
)

const (
	multipartImageOverheadBytes = 128 << 10 // 128 KiB for multipart boundaries/headers
	maxImageUploadBodyBytes     = note.MaxImageBytes + multipartImageOverheadBytes
	imageCacheMaxAgeSeconds     = 31_536_000 // 1 year (immutable random ID)
	imageFormFieldName          = "image"
	notePathFormFieldName       = "note_path"
)

type uploadImageResponse struct {
	ID          string `json:"id"`
	URL         string `json:"url"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
}

func (s *Server) handleImageUpload(w http.ResponseWriter, r *http.Request) {
	if s.images == nil {
		s.writeJSONError(w, r, http.StatusServiceUnavailable, "armazenamento de imagens indisponível")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxImageUploadBodyBytes)
	if err := r.ParseMultipartForm(note.MaxImageBytes); err != nil {
		s.writeMultipartError(w, r, err)
		return
	}
	if r.MultipartForm != nil {
		defer func() {
			// Best-effort cleanup of any temporary multipart files on disk.
			_ = r.MultipartForm.RemoveAll()
		}()
	}

	notePath, ok := s.parseOptionalNotePath(w, r)
	if !ok {
		return
	}

	data, ok := s.readUploadedImageBytes(w, r)
	if !ok {
		return
	}

	img, err := note.NewImage(notePath, data, s.clock())
	if err != nil {
		s.writeImageDomainError(w, r, err)
		return
	}

	if err := s.images.SaveImage(r.Context(), img); err != nil {
		s.logger.ErrorContext(r.Context(), "image_save_failed",
			slog.String("request_id", requestIDFromContext(r.Context())),
			slog.String("note_path", sanitizeLogPath(notePath.String())),
		)
		s.writeJSONError(w, r, http.StatusInternalServerError, "erro ao salvar imagem")
		return
	}

	s.writeJSON(w, r, http.StatusCreated, uploadImageResponse{
		ID:          img.ID.String(),
		URL:         "/_api/images/" + img.ID.String(),
		ContentType: img.ContentType,
		SizeBytes:   img.SizeBytes,
	})
}

func (s *Server) handleImageGet(w http.ResponseWriter, r *http.Request) {
	if s.images == nil {
		http.Error(w, "Armazenamento de imagens indisponível", http.StatusServiceUnavailable)
		return
	}

	imageID, err := note.ParseImageID(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Identificador de imagem inválido", http.StatusBadRequest)
		return
	}

	img, err := s.images.GetImage(r.Context(), imageID)
	if errors.Is(err, note.ErrNotFound) {
		http.Error(w, "Imagem não encontrada", http.StatusNotFound)
		return
	}
	if err != nil {
		s.logger.ErrorContext(r.Context(), "image_load_failed",
			slog.String("request_id", requestIDFromContext(r.Context())),
			slog.String("image_id", imageID.String()),
		)
		http.Error(w, "Erro ao carregar imagem", http.StatusInternalServerError)
		return
	}

	etag := `"` + img.SHA256 + `"`
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", fmt.Sprintf("private, max-age=%d, immutable", imageCacheMaxAgeSeconds))
	w.Header().Set("ETag", etag)

	if matchesETag(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	w.Header().Set("Content-Type", img.ContentType)
	w.Header().Set("Content-Disposition", "inline")
	w.Header().Set("Content-Length", strconv.Itoa(len(img.Data)))
	w.WriteHeader(http.StatusOK)
	// Response headers already committed; write failure only indicates client disconnect.
	_, _ = w.Write(img.Data)
}

func (s *Server) parseOptionalNotePath(w http.ResponseWriter, r *http.Request) (note.NotePath, bool) {
	rawPath := strings.TrimSpace(r.FormValue(notePathFormFieldName))
	if rawPath == "" {
		return note.NotePath{}, true
	}
	parsed, err := note.ParseNotePath(rawPath)
	if err != nil {
		s.writeJSONError(w, r, http.StatusBadRequest, "caminho de nota inválido")
		return note.NotePath{}, false
	}
	return parsed, true
}

func (s *Server) readUploadedImageBytes(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	file, _, err := r.FormFile(imageFormFieldName)
	if err != nil {
		s.writeJSONError(w, r, http.StatusBadRequest, "arquivo de imagem obrigatório")
		return nil, false
	}
	defer func() {
		// Read-only uploaded part; close error is not actionable after read.
		_ = file.Close()
	}()

	data, err := io.ReadAll(io.LimitReader(file, note.MaxImageBytes+1))
	if err != nil {
		s.writeMultipartError(w, r, err)
		return nil, false
	}
	if len(data) > note.MaxImageBytes {
		s.writeJSONError(w, r, http.StatusRequestEntityTooLarge, "imagem excede o limite de 5 MB")
		return nil, false
	}
	return data, true
}

func (s *Server) writeMultipartError(w http.ResponseWriter, r *http.Request, err error) {
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		s.writeJSONError(w, r, http.StatusRequestEntityTooLarge, "imagem excede o limite de 5 MB")
		return
	}
	s.writeJSONError(w, r, http.StatusBadRequest, "formulário de imagem inválido")
}

func (s *Server) writeImageDomainError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, note.ErrEmptyImage):
		s.writeJSONError(w, r, http.StatusBadRequest, "imagem vazia")
	case errors.Is(err, note.ErrImageTooLarge):
		s.writeJSONError(w, r, http.StatusRequestEntityTooLarge, "imagem excede o limite de 5 MB")
	case errors.Is(err, note.ErrUnsupportedImageType):
		s.writeJSONError(w, r, http.StatusUnsupportedMediaType, "formato não suportado (use PNG, JPEG, WebP ou GIF)")
	default:
		s.logger.ErrorContext(r.Context(), "image_validation_unexpected_error",
			slog.String("request_id", requestIDFromContext(r.Context())),
		)
		s.writeJSONError(w, r, http.StatusInternalServerError, "erro ao processar imagem")
	}
}

func matchesETag(headerValue, etag string) bool {
	if strings.TrimSpace(headerValue) == "" {
		return false
	}
	for _, candidate := range strings.Split(headerValue, ",") {
		trimmed := strings.TrimSpace(candidate)
		if trimmed == "*" || trimmed == etag || strings.TrimPrefix(trimmed, "W/") == etag {
			return true
		}
	}
	return false
}
