package web

import (
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"nao-pad/internal/note"
)

type saveNoteRequest struct {
	Content string `json:"content"`
}

type saveNoteResponse struct {
	Path      string `json:"path"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updated_at"`
}

func (s *Server) resolveView(r *http.Request) SidebarView {
	if view, ok := ParseSidebarView(r.URL.Query().Get("view")); ok {
		return view
	}
	if cookie, err := r.Cookie(viewCookieName); err == nil {
		if view, ok := ParseSidebarView(cookie.Value); ok {
			return view
		}
	}
	return SidebarViewList
}

func (s *Server) resolveMode(r *http.Request, hasContent bool) EditorMode {
	if !hasContent {
		return EditorModeEdit
	}
	if mode, ok := ParseEditorMode(r.URL.Query().Get("mode")); ok {
		return mode
	}
	if cookie, err := r.Cookie(modeCookieName); err == nil {
		if mode, ok := ParseEditorMode(cookie.Value); ok {
			return mode
		}
	}
	return EditorModeEdit
}

func (s *Server) loadSidebarData(r *http.Request, view SidebarView, currentPath string) (SidebarData, error) {
	summaries, err := s.store.List(r.Context())
	if err != nil {
		return SidebarData{}, err
	}
	data := SidebarData{
		View:        view,
		CurrentPath: currentPath,
		Notes:       summaries,
	}
	if view.IsTree() {
		data.Tree = BuildNoteTree(summaries, currentPath)
	}
	return data, nil
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	view := s.resolveView(r)
	sidebar, err := s.loadSidebarData(r, view, "")
	if err != nil {
		s.logger.ErrorContext(r.Context(), "sidebar_load_failed",
			slog.String("request_id", requestIDFromContext(r.Context())),
		)
		http.Error(w, "Erro ao carregar notas", http.StatusInternalServerError)
		return
	}

	s.render(w, r, http.StatusOK, s.templates.home, "base", HomePageData{
		BasePageData: BasePageData{
			PageTitle:         "nao-pad",
			IncludeAppScripts: true,
			View:              view,
			AssetVersion:      s.assetVersion,
		},
		Sidebar: sidebar,
	})
}

func (s *Server) handleNoteGet(w http.ResponseWriter, r *http.Request) {
	rawPath := r.PathValue("path")
	notePath, err := note.ParseNotePath(rawPath)
	if err != nil {
		http.Error(w, "Caminho de nota inválido", http.StatusBadRequest)
		return
	}

	if rawPath != notePath.String() {
		http.Redirect(w, r, notePath.EncodedURL(), http.StatusFound)
		return
	}

	currentNote, exists, err := s.loadOrDefaultNote(r, notePath)
	if err != nil {
		s.logger.ErrorContext(r.Context(), "note_load_failed",
			slog.String("request_id", requestIDFromContext(r.Context())),
			slog.String("note_path", sanitizeLogPath(notePath.String())),
		)
		http.Error(w, "Erro ao carregar nota", http.StatusInternalServerError)
		return
	}

	view := s.resolveView(r)
	sidebar, err := s.loadSidebarData(r, view, notePath.String())
	if err != nil {
		s.logger.ErrorContext(r.Context(), "sidebar_load_failed",
			slog.String("request_id", requestIDFromContext(r.Context())),
		)
		http.Error(w, "Erro ao carregar lista de notas", http.StatusInternalServerError)
		return
	}

	mode, previewHTML := s.resolveNotePreview(r, currentNote, exists)

	s.render(w, r, http.StatusOK, s.templates.note, "base", NotePageData{
		BasePageData: BasePageData{
			PageTitle:         currentNote.Title + " · nao-pad",
			IncludeAppScripts: true,
			CurrentPath:       notePath.String(),
			View:              view,
			AssetVersion:      s.assetVersion,
		},
		Sidebar:     sidebar,
		NotePath:    notePath.String(),
		Content:     currentNote.Content,
		Exists:      exists,
		UpdatedAt:   currentNote.UpdatedAt,
		Breadcrumbs: buildBreadcrumbs(notePath),
		Mode:        mode,
		Preview:     PreviewPartialData{HTML: previewHTML},
	})
}

func (s *Server) loadOrDefaultNote(r *http.Request, notePath note.NotePath) (*note.Note, bool, error) {
	found, err := s.store.Get(r.Context(), notePath)
	if errors.Is(err, note.ErrNotFound) {
		return &note.Note{
			Path:  notePath,
			Title: note.ExtractTitle("", notePath),
		}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return found, true, nil
}

func (s *Server) resolveNotePreview(r *http.Request, currentNote *note.Note, exists bool) (EditorMode, template.HTML) {
	mode := s.resolveMode(r, exists && strings.TrimSpace(currentNote.Content) != "")
	if !mode.IsPreview() {
		return EditorModeEdit, ""
	}
	rendered, err := s.markdown.Render(currentNote.Content)
	if err != nil {
		s.logger.ErrorContext(r.Context(), "markdown_render_failed",
			slog.String("request_id", requestIDFromContext(r.Context())),
		)
		return EditorModeEdit, ""
	}
	return EditorModePreview, rendered
}

func (s *Server) handlePartialNotes(w http.ResponseWriter, r *http.Request) {
	view := s.resolveView(r)
	currentPath := strings.Trim(strings.TrimSpace(r.URL.Query().Get("current")), "/")
	sidebar, err := s.loadSidebarData(r, view, currentPath)
	if err != nil {
		s.logger.ErrorContext(r.Context(), "sidebar_partial_failed",
			slog.String("request_id", requestIDFromContext(r.Context())),
		)
		http.Error(w, "Erro ao carregar notas", http.StatusInternalServerError)
		return
	}
	s.render(w, r, http.StatusOK, s.templates.sidebarList, "sidebar_list", sidebar)
}

func (s *Server) handlePartialSearch(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" {
		s.handlePartialNotes(w, r)
		return
	}

	currentPath := strings.Trim(strings.TrimSpace(r.URL.Query().Get("current")), "/")
	results, err := s.store.Search(r.Context(), query)
	if err != nil {
		s.logger.ErrorContext(r.Context(), "search_failed",
			slog.String("request_id", requestIDFromContext(r.Context())),
		)
		http.Error(w, "Erro ao pesquisar notas", http.StatusInternalServerError)
		return
	}

	s.render(w, r, http.StatusOK, s.templates.searchResults, "search_results", SearchPartialData{
		Query:       query,
		CurrentPath: currentPath,
		Results:     results,
	})
}

func (s *Server) handlePartialPreview(w http.ResponseWriter, r *http.Request) {
	content, err := decodePreviewContent(w, r)
	if err != nil {
		http.Error(w, "Corpo da requisição inválido", http.StatusBadRequest)
		return
	}

	rendered, err := s.markdown.Render(content)
	if err != nil {
		s.logger.ErrorContext(r.Context(), "markdown_preview_failed",
			slog.String("request_id", requestIDFromContext(r.Context())),
		)
		http.Error(w, "Erro ao renderizar Markdown", http.StatusInternalServerError)
		return
	}

	s.render(w, r, http.StatusOK, s.templates.markdownPreview, "markdown_preview", PreviewPartialData{
		HTML: rendered,
	})
}

func decodePreviewContent(w http.ResponseWriter, r *http.Request) (string, error) {
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		payload, err := decodeStrictJSON[saveNoteRequest](w, r, maxNoteBodyBytes)
		if err != nil {
			return "", err
		}
		return payload.Content, nil
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxNoteBodyBytes)
	if err := r.ParseForm(); err != nil {
		return "", err
	}
	return r.FormValue("content"), nil
}

func (s *Server) handleNoteSave(w http.ResponseWriter, r *http.Request) {
	notePath, err := note.ParseNotePath(r.PathValue("path"))
	if err != nil {
		s.writeJSONError(w, r, http.StatusBadRequest, "caminho inválido")
		return
	}

	payload, err := decodeStrictJSON[saveNoteRequest](w, r, maxNoteBodyBytes)
	if err != nil {
		s.writeJSONError(w, r, http.StatusBadRequest, "corpo JSON inválido")
		return
	}

	saved, err := s.store.Upsert(r.Context(), notePath, payload.Content)
	if err != nil {
		s.logger.ErrorContext(r.Context(), "note_save_failed",
			slog.String("request_id", requestIDFromContext(r.Context())),
			slog.String("note_path", sanitizeLogPath(notePath.String())),
		)
		s.writeJSONError(w, r, http.StatusInternalServerError, "erro ao salvar nota")
		return
	}

	s.writeJSON(w, r, http.StatusOK, saveNoteResponse{
		Path:      saved.Path.String(),
		Title:     saved.Title,
		UpdatedAt: saved.UpdatedAt.UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleNoteDelete(w http.ResponseWriter, r *http.Request) {
	notePath, err := note.ParseNotePath(r.PathValue("path"))
	if err != nil {
		s.writeJSONError(w, r, http.StatusBadRequest, "caminho inválido")
		return
	}

	if err := s.store.Delete(r.Context(), notePath); err != nil {
		s.logger.ErrorContext(r.Context(), "note_delete_failed",
			slog.String("request_id", requestIDFromContext(r.Context())),
			slog.String("note_path", sanitizeLogPath(notePath.String())),
		)
		s.writeJSONError(w, r, http.StatusInternalServerError, "erro ao excluir nota")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
