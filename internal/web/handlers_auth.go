package web

import (
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"nao-pad/internal/auth"
)

func (s *Server) handleLoginGet(w http.ResponseWriter, r *http.Request) {
	nextTarget := auth.SafeRedirectTarget(r.URL.Query().Get("next"))
	if s.auth.IsAuthenticated(r) {
		http.Redirect(w, r, nextTarget, http.StatusSeeOther)
		return
	}
	s.render(w, r, http.StatusOK, s.templates.login, "base", LoginPageData{
		BasePageData: BasePageData{
			PageTitle:    "Entrar · nao-pad",
			AssetVersion: s.assetVersion,
		},
		Next: nextTarget,
	})
}

func (s *Server) handleLoginPost(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxLoginBodyBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Requisição inválida", http.StatusBadRequest)
		return
	}
	nextTarget := auth.SafeRedirectTarget(r.FormValue("next"))

	if allowed, retryAfter := s.auth.AllowLoginAttempt(r); !allowed {
		retrySeconds := max(1, int(retryAfter.Seconds()))
		s.logger.WarnContext(r.Context(), "login_rate_limited",
			slog.String("request_id", requestIDFromContext(r.Context())),
			slog.Int("retry_after_seconds", retrySeconds),
		)
		w.Header().Set("Retry-After", strconv.Itoa(retrySeconds))
		s.render(w, r, http.StatusTooManyRequests, s.templates.login, "base", LoginPageData{
			BasePageData: BasePageData{PageTitle: "Entrar · nao-pad", AssetVersion: s.assetVersion},
			Next:         nextTarget,
			Error:        fmt.Sprintf("Muitas tentativas de login. Aguarde %d segundos e tente novamente.", retrySeconds),
		})
		return
	}

	if !s.auth.VerifyPassword(r.FormValue("password")) {
		s.logger.WarnContext(r.Context(), "login_failed",
			slog.String("request_id", requestIDFromContext(r.Context())),
			slog.String("reason", "wrong_password"),
		)
		s.render(w, r, http.StatusUnauthorized, s.templates.login, "base", LoginPageData{
			BasePageData: BasePageData{PageTitle: "Entrar · nao-pad", AssetVersion: s.assetVersion},
			Next:         nextTarget,
			Error:        "Senha incorreta.",
		})
		return
	}

	if err := s.auth.SetSessionCookie(w); err != nil {
		s.logger.ErrorContext(r.Context(), "session_creation_failed",
			slog.String("request_id", requestIDFromContext(r.Context())),
		)
		http.Error(w, "Erro interno", http.StatusInternalServerError)
		return
	}

	s.logger.InfoContext(r.Context(), "login_succeeded",
		slog.String("request_id", requestIDFromContext(r.Context())),
	)
	http.Redirect(w, r, nextTarget, http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.ClearSessionCookie(w)
	s.logger.InfoContext(r.Context(), "logout_succeeded",
		slog.String("request_id", requestIDFromContext(r.Context())),
	)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
