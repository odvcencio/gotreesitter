package query_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// captureOrderRoots parses src and returns the two roots a query cursor can
// run on: the tree's root (direct core cursor) and RootNodeWithOffset(1, ...)
// over " "+src (an offset tree, which runs on the *Node root cursor). Each
// root comes with the source its spans index.
func captureOrderRoots(t *testing.T, lang *gotreesitter.Language, src string) (*gotreesitter.Tree, map[string]*gotreesitter.Node, map[string][]byte) {
	t.Helper()
	tree, err := gotreesitter.NewParser(lang).Parse([]byte(src))
	if err != nil {
		t.Fatalf("parse %q: %v", src, err)
	}
	roots := map[string]*gotreesitter.Node{
		"direct": tree.RootNode(),
		"offset": tree.RootNodeWithOffset(1, gotreesitter.Point{Column: 1}),
	}
	sources := map[string][]byte{"direct": []byte(src), "offset": []byte(" " + src)}
	return tree, roots, sources
}

// captureOrderRun runs ops on one cursor: 'c' is one NextCapture, 'm' is one
// NextMatch, 'C' drains NextCapture and 'M' drains NextMatch. Captures print
// as name:text; matches print as [p<pattern> name:text ...].
func captureOrderRun(c *gotreesitter.QueryCursor, src []byte, ops string) []string {
	var out []string
	match := func(m gotreesitter.QueryMatch) string {
		parts := []string{fmt.Sprintf("p%d", m.PatternIndex)}
		for _, cp := range m.Captures {
			parts = append(parts, cp.Name+":"+cp.Text(src))
		}
		return "[" + strings.Join(parts, " ") + "]"
	}
	for _, op := range ops {
		switch op {
		case 'c', 'C':
			for {
				cp, ok := c.NextCapture()
				if !ok {
					break
				}
				out = append(out, cp.Name+":"+cp.Text(src))
				if op == 'c' {
					break
				}
			}
		case 'm', 'M':
			for {
				m, ok := c.NextMatch()
				if !ok {
					break
				}
				out = append(out, match(m))
				if op == 'm' {
					break
				}
			}
		}
	}
	return out
}

const captureOrderCallQuery = "(call_expression function: (identifier) @fn arguments: (arguments (identifier) @arg))\n(identifier) @id\n"

func TestQueryCursorNextCaptureCapturePaths(t *testing.T) {
	lang := grammars.JavascriptLanguage()
	cases := []struct {
		name, src, query string
		lang             *gotreesitter.Language
		setup            func(q *gotreesitter.Query, c *gotreesitter.QueryCursor)
		ops              string
		want             []string
		exceeded         bool
	}{
		// C/query.c:535-549, 4736-4872: by start byte, then pattern index.
		{name: "document_order", src: "f(x)", query: captureOrderCallQuery, ops: "C",
			want: []string{"fn:f", "id:f", "arg:x", "id:x"}},
		// The C bindings check text predicates on the captures the match holds
		// when a capture is returned (cgo_harness/internal/coracle/query.go:1034-1053).
		{name: "predicate_on_returned_captures", src: "a + b;",
			query: `((binary_expression left: (_) right: [(identifier) @r (_)]) @x (#not-eq? @x @r))`, ops: "C",
			want: nil},
		{name: "predicate_on_returned_captures_match", src: "a + b;",
			query: `((binary_expression left: (_) right: [(identifier) @r (_)]) @x (#not-eq? @x @r))`, ops: "M",
			want: []string{"[p0 x:a + b r:b]"}},
		{name: "match_limit_counts_matches", src: "f(x)", query: captureOrderCallQuery, ops: "C",
			setup: func(_ *gotreesitter.Query, c *gotreesitter.QueryCursor) { c.SetMatchLimit(2) },
			want:  []string{"fn:f", "id:f", "arg:x"}, exceeded: true},
		{name: "match_limit_exact", src: "bad1; ok1; ok2;", query: `((identifier) @x (#match? @x "^ok"))`, ops: "C",
			setup: func(_ *gotreesitter.Query, c *gotreesitter.QueryCursor) { c.SetMatchLimit(2) },
			want:  []string{"x:ok1", "x:ok2"}},
		{name: "next_match_skips_started_matches", src: "f(x)", query: captureOrderCallQuery, ops: "cM",
			want: []string{"fn:f", "[p1 id:f]", "[p1 id:x]"}},
		{name: "next_match_skips_unfinished_started_match", src: "a + b;",
			query: `((binary_expression left: (_) right: [(identifier) @r (_)]) @x)`, ops: "cM",
			want: []string{"x:a + b"}},
		{name: "next_capture_after_next_match", src: "f(x)", query: captureOrderCallQuery, ops: "mC",
			want: []string{"[p1 id:f]", "fn:f", "arg:x", "id:x"}},
		{name: "disable_pattern", src: "f(x)", query: captureOrderCallQuery, ops: "C",
			setup: func(q *gotreesitter.Query, _ *gotreesitter.QueryCursor) { q.DisablePattern(1) },
			want:  []string{"fn:f", "arg:x"}},
		{name: "disable_capture", src: "f(x)", query: captureOrderCallQuery, ops: "C",
			setup: func(q *gotreesitter.Query, _ *gotreesitter.QueryCursor) { q.DisableCapture("fn") },
			want:  []string{"id:f", "arg:x", "id:x"}},
		{name: "has_parent", src: "f(x)", query: "((identifier) @x (#has-parent? @x call_expression))\n(identifier) @id\n", ops: "C",
			want: []string{"x:f", "id:f", "id:x"}},
		{name: "select_adjacent_drops_capture", src: "f (x)",
			query: `((call_expression function: (identifier) @fn arguments: (arguments) @args) (#select-adjacent! @fn @args))`, ops: "C",
			want: []string{"args:(x)"}},
		// Guards a directive whose anchors were filtered by an earlier directive.
		{name: "select_adjacent_chain_uses_whole_match", lang: grammars.JsonLanguage(), src: "[,1,2, 3 ,4]",
			query: `((array ["[" @o "," @c (number) @n]*) (#select-adjacent! @c @o) (#select-adjacent! @n @c))`, ops: "C",
			want: []string{"o:["}},
		// Guards adjacency on either side of a capture.
		{name: "select_adjacent_either_side", src: "f(x); g (y);",
			query: `((call_expression function: (identifier) @fn arguments: (arguments) @args) (#select-adjacent! @args @fn))`, ops: "C",
			want: []string{"fn:f", "args:(x)", "fn:g"}},
		{name: "strip", src: "bad1; ok1;", query: `((identifier) @x (#strip! @x "^b"))`, ops: "C",
			want: []string{"x:ad1", "x:ok1"}},
		{name: "offset", src: "bad1; ok1;", query: `((identifier) @x (#offset! @x 0 1 0 0))`, ops: "C",
			want: []string{"x:ad1", "x:k1"}},
		{name: "shared_match_id_predicate", lang: grammars.PythonLanguage(), src: "def f(a, b):\n  pass\n",
			query: `((function_definition name: (identifier) @n parameters: (parameters (identifier)? @p)) (#eq? @p "a"))`, ops: "C",
			want: []string{"n:f", "p:a"}},
		{name: "match_limit_counts_dropped_first_capture", src: "f (x)",
			query: `((call_expression function: (identifier) @fn arguments: (arguments) @args) (#select-adjacent! @fn @args))` + "\n(identifier) @id\n", ops: "C",
			setup: func(_ *gotreesitter.Query, c *gotreesitter.QueryCursor) { c.SetMatchLimit(2) },
			want:  []string{"id:f", "args:(x)"}, exceeded: true},
		// A directive can start with a matcher in place of a keyword, so @d has to wait for @k. The grammar has
		// two symbols named "directive". C gives the same (cgo_harness/parity_query_capture_order_test.go).
		{name: "capture_waits_for_an_uncertain_child", lang: grammars.CaddyLanguage(), src: "a.b {\n\t@m {\n\t\tpath /x\n\t}\n}\n",
			query: `(directive (keyword) @k) @d`, ops: "C",
			want: []string{"d:path /x\n", "k:path"}},
		{name: "empty_input", src: "", query: captureOrderCallQuery, ops: "C", want: nil},
	}
	ran := 0
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ran++
			caseLang := lang
			if tc.lang != nil {
				caseLang = tc.lang
			}
			tree, roots, sources := captureOrderRoots(t, caseLang, tc.src)
			defer tree.Release()
			for _, path := range []string{"direct", "offset"} {
				q, err := gotreesitter.NewQuery(tc.query, caseLang)
				if err != nil {
					t.Fatalf("NewQuery: %v", err)
				}
				c := q.Exec(roots[path], caseLang, sources[path])
				if tc.setup != nil {
					tc.setup(q, c)
				}
				got := captureOrderRun(c, sources[path], tc.ops)
				if !slices.Equal(got, tc.want) {
					t.Errorf("%s: got %q, want %q", path, got, tc.want)
				}
				if c.DidExceedMatchLimit() != tc.exceeded {
					t.Errorf("%s: DidExceedMatchLimit = %v, want %v", path, c.DidExceedMatchLimit(), tc.exceeded)
				}
			}
		})
	}
	if ran == 0 {
		t.Fatal("ran no cases")
	}
}
