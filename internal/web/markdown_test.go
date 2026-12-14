package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestRenderMarkdownGFMAndSanitization(t *testing.T) {
	input := strings.Join([]string{
		"# Título Principal",
		"",
		"Texto com **negrito**, ~~riscado~~ e [link interno](/outra/nota) e [link externo](https://example.com).",
		"",
		"- [x] Tarefa concluída",
		"- [ ] Tarefa pendente",
		"",
		"| Coluna A | Coluna B |",
		"| --- | --- |",
		"| 1 | 2 |",
		"",
		"```go",
		"fmt.Println(\"oi\")",
		"```",
		"",
		"<script>alert('xss')</script>",
		"<img src=x onerror=alert(1)>",
		"[malicioso](javascript:alert(1))",
	}, "\n")

	out, err := RenderMarkdown(input)
	if err != nil {
		t.Fatalf("RenderMarkdown failed: %v", err)
	}
	htmlStr := string(out)

	mustContain := []string{
		"<h1>Título Principal</h1>",
		"<strong>negrito</strong>",
		"<del>riscado</del>",
		`href="/outra/nota"`,
		`href="https://example.com"`,
		`target="_blank"`,
		`type="checkbox"`,
		"<table>",
		`class="language-go"`,
	}
	for _, sub := range mustContain {
		if !strings.Contains(htmlStr, sub) {
			t.Errorf("expected rendered HTML to contain %q\ngot:\n%s", sub, htmlStr)
		}
	}

	mustNotContain := []string{
		"<script",
		"onerror=",
		"javascript:alert",
	}
	for _, bad := range mustNotContain {
		if strings.Contains(strings.ToLower(htmlStr), bad) {
			t.Errorf("expected sanitized HTML NOT to contain %q\ngot:\n%s", bad, htmlStr)
		}
	}
}

func TestPartialPreviewEndpointAndSSRMode(t *testing.T) {
	srv, store, cookie := newTestServer(t)

	// 1. Authenticated POST /_partials/preview (htmx form submit)
	form := url.Values{"content": {"# Lista\n\n- [ ] Comprar café"}}
	req := httptest.NewRequest(http.MethodPost, "/_partials/preview", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from preview endpoint, got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "<h1>Lista</h1>") || !strings.Contains(body, `type="checkbox"`) {
		t.Fatalf("unexpected preview HTML: %s", body)
	}

	// 2. Empty content renders friendly empty message
	req = httptest.NewRequest(http.MethodPost, "/_partials/preview", strings.NewReader("content="))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Nota vazia") {
		t.Fatalf("expected empty preview message, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Unauthenticated preview request is rejected
	req = httptest.NewRequest(http.MethodPost, "/_partials/preview", strings.NewReader("content=# oi"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated preview, got %d", rec.Code)
	}

	// 4. SSR renders preview directly when naopad_mode=preview cookie is set on an existing note
	_, _ = store.Upsert(req.Context(), "docs/guia", "# Guia\nConteúdo em **markdown**.")
	req = httptest.NewRequest(http.MethodGet, "/docs/guia", nil)
	req.AddCookie(cookie)
	req.AddCookie(&http.Cookie{Name: modeCookieName, Value: "preview"})
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "<h1>Guia</h1>") {
		t.Fatalf("expected SSR markdown preview in note page")
	}
}
