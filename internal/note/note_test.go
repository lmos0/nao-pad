package note

import (
	"errors"
	"strings"
	"testing"
)

func TestParseNotePath(t *testing.T) {
	t.Parallel()

	validCases := []struct {
		name  string
		input string
		want  string
	}{
		{name: "single segment", input: "ideias", want: "ideias"},
		{name: "leading and trailing slashes", input: "/ideias/", want: "ideias"},
		{name: "duplicate slashes collapsed", input: "///a//b///c/", want: "a/b/c"},
		{name: "nested path", input: "trabalho/2026/nota", want: "trabalho/2026/nota"},
	}

	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseNotePath(tc.input)
			if err != nil {
				t.Fatalf("ParseNotePath(%q) unexpected error: %v", tc.input, err)
			}
			if got.String() != tc.want {
				t.Fatalf("ParseNotePath(%q) = %q, want %q", tc.input, got.String(), tc.want)
			}
		})
	}

	invalidCases := []struct {
		name  string
		input string
	}{
		{name: "empty", input: ""},
		{name: "only slash", input: "/"},
		{name: "multiple slashes", input: "///"},
		{name: "parent traversal root", input: "../segredo"},
		{name: "parent traversal nested", input: "a/../b"},
		{name: "current dot segment", input: "a/./b"},
		{name: "reserved login", input: "login"},
		{name: "reserved login nested", input: "login/teste"},
		{name: "reserved static", input: "static/app.js"},
		{name: "reserved api", input: "_api/notes"},
		{name: "reserved partials", input: "_partials/search"},
		{name: "reserved favicon", input: "favicon.ico"},
		{name: "reserved robots", input: "robots.txt"},
		{name: "backslash", input: `a\b`},
		{name: "control character", input: "nota\x00x"},
		{name: "exceeds max bytes", input: strings.Repeat("a", maxPathBytes+1)},
	}

	for _, tc := range invalidCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseNotePath(tc.input)
			if !errors.Is(err, ErrInvalidPath) {
				t.Fatalf("ParseNotePath(%q) error = %v (got %q), want ErrInvalidPath", tc.input, err, got.String())
			}
		})
	}
}

func TestExtractTitle(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		content  string
		notePath NotePath
		want     string
	}{
		{
			name:     "markdown heading",
			content:  "# Minha Lista de Compras\n- Leite",
			notePath: MustParseNotePath("casa/compras"),
			want:     "Minha Lista de Compras",
		},
		{
			name:     "leading blank lines",
			content:  "\n\n  Reunião com o time\nDetalhes...",
			notePath: MustParseNotePath("trabalho/reuniao"),
			want:     "Reunião com o time",
		},
		{
			name:     "bullet list first line",
			content:  "- Primeiro item\n- Segundo",
			notePath: MustParseNotePath("todo"),
			want:     "Primeiro item",
		},
		{
			name:     "blank content falls back to path base",
			content:  "   \n\t\n",
			notePath: MustParseNotePath("trabalho/reuniao"),
			want:     "reuniao",
		},
		{
			name:     "empty content and zero path",
			content:  "",
			notePath: NotePath{},
			want:     untitledLabel,
		},
		{
			name:     "long title truncated",
			content:  strings.Repeat("á", maxTitleRunes+10),
			notePath: MustParseNotePath("longa"),
			want:     strings.Repeat("á", maxTitleRunes-1) + "…",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ExtractTitle(tc.content, tc.notePath); got != tc.want {
				t.Fatalf("ExtractTitle = %q, want %q", got, tc.want)
			}
		})
	}
}
