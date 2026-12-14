package db

import (
	"html/template"
	"testing"
)

func TestNormalizePath(t *testing.T) {
	valid := map[string]string{
		"ideias":             "ideias",
		"/ideias/":           "ideias",
		"///a//b///c/":       "a/b/c",
		"trabalho/2026/nota": "trabalho/2026/nota",
	}
	for in, want := range valid {
		got, err := NormalizePath(in)
		if err != nil {
			t.Errorf("NormalizePath(%q) unexpected error: %v", in, err)
		}
		if got != want {
			t.Errorf("NormalizePath(%q) = %q, want %q", in, got, want)
		}
	}

	invalid := []string{
		"",
		"/",
		"///",
		"../segredo",
		"a/../b",
		"login",
		"login/teste",
		"static/app.js",
		"_api/notes",
		"_partials/search",
		"favicon.ico",
		"a\\b",
	}
	for _, in := range invalid {
		if got, err := NormalizePath(in); err == nil {
			t.Errorf("NormalizePath(%q) expected error, got %q", in, got)
		}
	}
}

func TestExtractTitle(t *testing.T) {
	tests := []struct {
		content  string
		notePath string
		want     string
	}{
		{"# Minha Lista de Compras\n- Leite", "casa/compras", "Minha Lista de Compras"},
		{"\n\n  Reunião com o time\nDetalhes...", "trabalho/reuniao", "Reunião com o time"},
		{"- Primeiro item\n- Segundo", "todo", "Primeiro item"},
		{"   \n\t\n", "trabalho/reuniao", "reuniao"},
		{"", "notas/pessoal/diario", "diario"},
	}
	for _, tc := range tests {
		if got := ExtractTitle(tc.content, tc.notePath); got != tc.want {
			t.Errorf("ExtractTitle(%q, %q) = %q, want %q", tc.content, tc.notePath, got, tc.want)
		}
	}
}

func TestFormatHeadlineHTMLPreventsXSS(t *testing.T) {
	raw := "<script>alert(1)</script> texto com " + hlStartToken + "busca" + hlEndToken + " aqui"
	got := formatHeadlineHTML(raw)
	want := template.HTML("&lt;script&gt;alert(1)&lt;/script&gt; texto com <mark>busca</mark> aqui")
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
