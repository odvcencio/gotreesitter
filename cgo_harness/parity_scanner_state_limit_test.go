//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"fmt"
	"strings"
	"testing"
)

// TestParityScannerStateLimit parses and edits texts for which a scanner does not save all
// of its state, and compares the trees with C's. C gives a scanner 1,024 bytes
// (C/parser.c:404-409). When a state is larger, or one of its numbers does not fit into the
// byte that it gets, these C scanners save a part of it or nothing, and C goes on with that.
// Every text is just above the limit of its language, except for the one with 900 tags.
func TestParityScannerStateLimit(t *testing.T) {
	times := strings.Repeat
	levels := func(n, first int, line string) string { // n lines, each one column further in
		var b strings.Builder
		for i := range n {
			b.WriteString(times(" ", first+i) + line + "\n")
		}
		return b.String()
	}
	heredocs := func(n int) (tags, bodies string) {
		for i := range n {
			tags += fmt.Sprintf(", <<A%03d", i)
			bodies += fmt.Sprintf("x\nA%03d\n", i)
		}
		return tags, bodies
	}
	tags, bodies := heredocs(100)
	component := "wc-" + times("a", 252)
	for _, tc := range []struct{ lang, source string }{
		{"bitbake", "def a():\n" + times(" ", 256) + "return 1\n"},
		{"fsharp", "let a =\n" + times(" ", 256) + "b\n"},
		{"haskell", "module M where\nf = " + times("let { x = ", 128) + "1" + times(" } in x", 128) + "\n"},
		{"hcl", "}" + times("a \"b\" {\n  c = \"d\"\n}\n", 16)},
		{"html", "<div>" + times("<abc>", 204) + "x" + times("</abc>", 204) + "</div>\n"},
		{"html", "<div>\n" + times("<abc>", 900) + "\n</div>\n"},
		{"php", "<?php\n" + times("$a = <<<EOT\nx\nEOT;\n", 204)},
		{"python", levels(512, 0, "if a:") + times(" ", 512) + "pass\n"},
		{"ruby", "a(1" + tags + ")\n" + bodies},
		{"scala", "object A:\n" + levels(510, 1, "if a then") + times(" ", 511) + "b\n"},
		{"starlark", "def a():\n" + times(" ", 256) + "return 1\n"},
		{"svelte", "<div>" + times("<"+component+">", 4) + "x" + times("</"+component+">", 4) + "</div>\n"},
		{"templ", "package a\n\ntempl A() {\n\t<p>x</p>\n\t@B()\n}\n\nscript c() {\n\talert(\"y\");\n}\n"},
		{"vue", "<div>" + times("<"+component+">", 4) + "x" + times("</"+component+">", 4) + "</div>\n"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			source := []byte(tc.source)
			s := newEditSession(t, tc.lang, source)
			for _, at := range []int{0, len(source) / 2, len(source)} {
				s.replace(at, at, " ")
				s.replace(at, at+1, "")
			}
			for _, at := range []int{len(source) / 4, 0} { // a text below the limit, no text, and back
				s.replace(at, len(source), "")
				s.replace(at, at, string(source[at:]))
			}
		})
	}
}
