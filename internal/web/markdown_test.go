package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"nao-pad/internal/note"
)

func TestMarkdownRendererGFMAndSanitization(t *testing.T) {
	t.Parallel()

	renderer := NewMarkdownRenderer()
	input := strings.Join([]string{
		"# Título Principal",
		"",
		"Texto com **negrito**, <u>sublinhado</u>, **<u>ambos</u>**, ~~riscado~~ e [link interno](/outra/nota) e [link externo](https://example.com).",
		"",
		"<u>**negrito dentro do sublinhado**</u>, `<u>literal em código</u>` e <u>sem fechar.",
		"",
		"![print|420](/_api/images/0123456789abcdef0123456789abcdef) ![|300](/_api/images/abcdef0123456789abcdef0123456789) ![ignorado|99999](/_api/images/11111111111111111111111111111111)",
		"",
		"<u onclick=\"alert(1)\" style=\"color:red\">atributos bloqueados</u>",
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

	rendered, err := renderer.Render(input)
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	htmlStr := string(rendered)

	mustContain := []string{
		"<h1>Título Principal</h1>",
		"<strong>negrito</strong>",
		"<u>sublinhado</u>",
		"<strong><u>ambos</u></strong>",
		"<u><strong>negrito dentro do sublinhado</strong></u>",
		"<code>&lt;u&gt;literal em código&lt;/u&gt;</code>",
		"&lt;u&gt;sem fechar.",
		`<img src="/_api/images/0123456789abcdef0123456789abcdef" alt="print" width="420">`,
		`<img src="/_api/images/abcdef0123456789abcdef0123456789" alt="" width="300">`,
		`<img src="/_api/images/11111111111111111111111111111111">`,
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
		"onclick=",
		"style=",
		"javascript:alert",
		`width="99999"`,
	}
	for _, bad := range mustNotContain {
		if strings.Contains(strings.ToLower(htmlStr), bad) {
			t.Errorf("expected sanitized HTML NOT to contain %q\ngot:\n%s", bad, htmlStr)
		}
	}
}

func TestPartialPreviewEndpointAndSSRMode(t *testing.T) {
	t.Parallel()

	server, store, cookie := newTestServer(t)

	// 1. Authenticated POST /_partials/preview (htmx form submit)
	form := url.Values{"content": {"# Lista\n\n- [ ] Comprar café"}}
	req := httptest.NewRequest(http.MethodPost, "/_partials/preview", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusOK {
		t.Fatalf("preview endpoint status = %d, want 200", recorder.Code)
	}
	body := recorder.Body.String()
	if !strings.Contains(body, "<h1>Lista</h1>") || !strings.Contains(body, `type="checkbox"`) {
		t.Fatalf("unexpected preview HTML: %s", body)
	}

	// 2. Empty content renders friendly empty message
	req = httptest.NewRequest(http.MethodPost, "/_partials/preview", strings.NewReader("content="))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	recorder = httptest.NewRecorder()
	server.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "Nota vazia") {
		t.Fatalf("expected empty preview message, got %d: %s", recorder.Code, recorder.Body.String())
	}

	// 3. Unknown JSON field rejected
	req = httptest.NewRequest(http.MethodPost, "/_partials/preview", strings.NewReader(`{"content":"oi","unknown":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(cookie)
	recorder = httptest.NewRecorder()
	server.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("unknown JSON field status = %d, want 400", recorder.Code)
	}

	// 4. Unauthenticated preview request is rejected
	req = httptest.NewRequest(http.MethodPost, "/_partials/preview", strings.NewReader("content=# oi"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	recorder = httptest.NewRecorder()
	server.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated preview status = %d, want 401", recorder.Code)
	}

	// 5. SSR renders preview directly when naopad_mode=preview cookie is set on an existing note
	if _, err := store.Upsert(req.Context(), note.MustParseNotePath("docs/guia"), "# Guia\nConteúdo em **markdown**."); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, "/docs/guia", nil)
	req.AddCookie(cookie)
	req.AddCookie(&http.Cookie{Name: modeCookieName, Value: string(EditorModePreview)})
	recorder = httptest.NewRecorder()
	server.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("SSR preview status = %d, want 200", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), "<h1>Guia</h1>") {
		t.Fatal("expected SSR markdown preview in note page")
	}
}
