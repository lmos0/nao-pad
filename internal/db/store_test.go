package db

import (
	"html/template"
	"testing"
)

func TestFormatHeadlineHTMLPreventsXSS(t *testing.T) {
	t.Parallel()

	raw := "<script>alert(1)</script> texto com " + hlStartToken + "busca" + hlEndToken + " aqui"
	got := formatHeadlineHTML(raw)
	want := template.HTML("&lt;script&gt;alert(1)&lt;/script&gt; texto com <mark>busca</mark> aqui")
	if got != want {
		t.Fatalf("formatHeadlineHTML = %q, want %q", got, want)
	}
}

func TestEscapeLike(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		input string
		want  string
	}{
		{name: "plain text", input: "golang", want: "golang"},
		{name: "percent wildcard", input: "100%", want: `100\%`},
		{name: "underscore wildcard", input: "foo_bar", want: `foo\_bar`},
		{name: "backslash", input: `a\b`, want: `a\\b`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := escapeLike(tc.input); got != tc.want {
				t.Fatalf("escapeLike(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}
