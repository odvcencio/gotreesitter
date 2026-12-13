package parse_test

import (
	"os"
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// TestForestGapRejection locks the fix for tree-sitter's binary repeat
// (`X_repeat1 -> X_repeat1 X_repeat1`). The forest forks on every grouping of a
// statement list; some binary merges combine two halves with a DROPPED statement
// in the hole between them, and because the (symbol, start, end) dedup ignores
// internal coverage, a gapped grouping could win and silently drop a statement
// (lua small__functions.lua dropped `local func_two = function() end` and
// `tbl.func_one()`). The reduce now rejects any reduction whose children leave a
// non-trivia hole. These corpora dispatch with NO non-trivia inter-child gap;
// bash/python regression-guard that line-continuation trivia is still accepted.
//
// Fixtures: the bash case reads the committed
// testdata/incremental_gate/bash_clean_old.sh and the python case reads
// testdata/incremental_gate/python_large_indent.py, both via repoRootPath.
// The lua case is a small inline reproducer carrying the two statements
// the original bug dropped, and mustCover asserts those statements are
// retained inside a root child. A missing or empty fixture fails the
// test (t.Fatalf) rather than being skipped, and the test asserts that
// every listed case ran.
func TestForestGapRejection(t *testing.T) {
	cases := []struct {
		name      string
		path      string // empty for an inline src case
		src       string
		lang      func() *gts.Language
		mustCover []string
	}{
		{
			name: "lua_functions",
			src: "local tbl = {}\n" +
				"local func_one = function() end\n" +
				"local func_two = function() end\n" +
				"local func_three = function() end\n" +
				"tbl.func_one = function() end\n" +
				"tbl.func_one()\n" +
				"func_one()\n" +
				"func_two()\n" +
				"tbl.func_one()\n" +
				"local func_four = function() end\n" +
				"func_three()\n",
			lang:      grammars.LuaLanguage,
			mustCover: []string{"local func_two = function() end", "tbl.func_one()"},
		},
		{name: "bash_clean", path: repoRootPath("testdata", "incremental_gate", "bash_clean_old.sh"), lang: grammars.BashLanguage},
		{name: "python_grammar", path: repoRootPath("testdata", "incremental_gate", "python_large_indent.py"), lang: grammars.PythonLanguage},
	}
	if len(cases) == 0 {
		t.Fatal("no forest-gap cases listed")
	}
	ran := 0
	for _, c := range cases {
		var src []byte
		if c.path != "" {
			data, err := os.ReadFile(c.path)
			if err != nil {
				t.Fatalf("%s: read fixture %s: %v", c.name, c.path, err)
			}
			src = data
		} else {
			src = []byte(c.src)
		}
		if len(src) == 0 {
			t.Fatalf("%s: empty fixture source", c.name)
		}
		ran++
		lang := c.lang()
		tr, err := gts.NewParser(lang).Parse(src)
		if err != nil || tr == nil {
			if tr != nil {
				tr.Release()
			}
			t.Fatalf("%s: parse failed: %v", c.name, err)
		}
		r := tr.RootNode()
		if r == nil {
			tr.Release()
			t.Fatalf("%s: parse returned a tree with a nil root", c.name)
		}
		prev := r.StartByte()
		for i := 0; i < int(r.ChildCount()); i++ {
			ch := r.Child(i)
			if ch.StartByte() > prev && strings.TrimSpace(string(src[prev:ch.StartByte()])) != "" {
				t.Errorf("%s: dispatched a tree with a non-trivia gap before child[%d] %s (bytes %d-%d) — a statement was dropped",
					c.name, i, ch.Type(lang), prev, ch.StartByte())
				break
			}
			if ch.EndByte() > prev {
				prev = ch.EndByte()
			}
		}
		for _, want := range c.mustCover {
			idx := strings.Index(string(src), want)
			if idx < 0 {
				t.Fatalf("%s: test bug: %q not present in fixture source", c.name, want)
			}
			end := idx + len(want)
			covered := false
			for i := 0; i < int(r.ChildCount()); i++ {
				ch := r.Child(i)
				if int(ch.StartByte()) <= idx && end <= int(ch.EndByte()) {
					covered = true
					break
				}
			}
			if !covered {
				t.Errorf("%s: statement %q (bytes %d-%d) is not covered by any root child — a statement was dropped", c.name, want, idx, end)
			}
		}
		tr.Release()
	}
	if ran != len(cases) {
		t.Fatalf("ran %d of %d forest-gap cases", ran, len(cases))
	}
}
