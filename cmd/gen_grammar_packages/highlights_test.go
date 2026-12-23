package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestComposeHighlightQuery(t *testing.T) {
	queries := highlightQueries{
		"c":          {text: "(c) @c\n"},
		"cpp":        {text: "(cpp) @cpp\n(module_name) @module\n"},
		"cuda":       {text: "; inherits: cpp\n(cuda) @cuda\n"},
		"arduino":    {text: `(open "abc`},
		"javascript": {text: " \n"},
		"typescript": {text: "(ts) @ts\n"},
		"blank":      {text: "; inherits: c\n"},
		"empty":      {text: ""},
		"stranger":   {text: "; inherits: html_tags,c\n(s) @s\n"},
	}
	for name, want := range map[string]composedQuery{
		"c":   {"(c) @c\n", "highlightqueries.C"},
		"cpp": {"(c) @c\n\n(cpp) @cpp\n(module_name) @module\n", `highlightqueries.C + "\n" + highlightqueries.Cpp`},
		"cuda": {"(c) @c\n\n(cpp) @cpp\n\n\n; inherits: cpp\n(cuda) @cuda\n",
			`highlightquery.DropQueryPatterns(highlightqueries.C + "\n" + highlightqueries.Cpp, []string{"module_name", "\"import\"", "\"export\"", "\"module\""}) + "\n" + highlightqueries.Cuda`},
		"arduino": {"(c) @c\n\n(cpp) @cpp\n\n\n(open \"abc",
			`highlightquery.DropQueryPatterns(highlightqueries.C + "\n" + highlightqueries.Cpp, []string{"module_name", "\"import\"", "\"export\"", "\"module\""}) + "\n" + highlightqueries.Arduino`},
		"typescript": {"(ts) @ts\n", "highlightqueries.Typescript"}, // the parent is blank
		"blank":      {"(c) @c\n\n; inherits: c\n", `highlightqueries.C + "\n" + highlightqueries.Blank`},
		"empty":      {"", `""`},
		"missing":    {"", `""`},
		"stranger":   {"(c) @c\n\n; inherits: html_tags,c\n(s) @s\n", `highlightqueries.C + "\n" + highlightqueries.Stranger`},
	} {
		if got, err := queries.compose(name); err != nil || got != want {
			t.Errorf("%s: %v\ngot  %q\nwant %q", name, err, got, want)
		}
	}

	cycle := highlightQueries{"a": {text: "; inherits: b\n"}, "b": {text: "; inherits: a\n"}}
	if _, err := cycle.compose("a"); err == nil || !strings.Contains(err.Error(), "a -> b -> a") {
		t.Errorf("cycle: error %v, want the chain", err)
	}
}

func TestLoadHighlightQueriesRejectsTwoFiles(t *testing.T) {
	changeTestDirectory(t, t.TempDir())
	for _, path := range []string{"go.scm", "upstream/go.scm"} {
		path = filepath.Join(highlightQueryDir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("(comment) @comment\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := loadHighlightQueries(); err == nil || !strings.Contains(err.Error(), "go has two highlight queries") {
		t.Fatalf("error %v, want one that names both files", err)
	}
}
