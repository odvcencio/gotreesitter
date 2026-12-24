//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"context"
	"slices"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// TestParityQueryNextCaptureOrder compares the public QueryCursor.NextCapture
// stream, in order and unsorted, with the pinned binding's Captures iterator:
// ts_query_cursor_next_capture followed by the binding's text predicates,
// which drop the match when they fail. Each case also pins the expected
// stream so that a change on both sides cannot pass unnoticed.
func TestParityQueryNextCaptureOrder(t *testing.T) {
	cases := []struct {
		id, lang, source, query string
		want                    []string
	}{
		// Two patterns interleave: by start byte, then pattern index.
		{id: "interleaved_patterns", lang: "javascript", source: "f(x)",
			query: "(call_expression function: (identifier) @fn arguments: (arguments (identifier) @arg))\n(identifier) @id\n",
			want:  []string{"fn:f", "id:f", "arg:x", "id:x"}},
		// @x comes back before the match finishes; the predicate then sees
		// @x without @r and fails, so the binding removes the match.
		{id: "early_capture_predicate", lang: "javascript", source: "a + b;",
			query: `((binary_expression left: (_) right: [(identifier) @r (_)]) @x (#not-eq? @x @r))`,
			want:  []string{}},
		{id: "early_capture_no_predicate", lang: "javascript", source: "a + b;",
			query: `((binary_expression left: (_) right: [(identifier) @r (_)]) @x)`,
			want:  []string{"x:a + b", "r:b"}},
		// The match for @s finishes first, but @n starts first.
		{id: "finish_order_is_not_capture_order", lang: "json", source: `[1,"x",true]`,
			query: `[(array (number) @n (true)) (array (string) @s)]`,
			want:  []string{"n:1", `s:"x"`}},
		// Definite in-progress states return @n before they finish or fail.
		{id: "unfinished_states_return_captures", lang: "python", source: "def f(a, b):\n  pass\n",
			query: `(function_definition name: (identifier) @n parameters: (parameters (identifier) @p) body: (block)? )`,
			want:  []string{"n:f", "n:f", "n:f", "n:f", "p:a", "p:b"}},
		// Two in-progress states share a match id and hold different captures:
		// the second copy must be checked against the predicate on its own.
		{id: "shared_id_states_eq_predicate", lang: "python", source: "def f(a, b):\n  pass\n",
			query: `((function_definition name: (identifier) @n parameters: (parameters (identifier)? @p)) (#eq? @p "a"))`,
			want:  []string{"n:f", "p:a"}},
		// Two in-progress states share a match id and hold different captures:
		// the copy holding p:b must not pass on the verdict for p:a or p:c.
		{id: "shared_id_states_match_predicate", lang: "python", source: "def f(a, b, c):\n  pass\n",
			query: `((function_definition name: (identifier) @n parameters: (parameters (identifier)? @p)) (#match? @p "^[ac]$"))`,
			want:  []string{"n:f", "p:a", "p:c"}},
		// Two in-progress states share a match id and hold different captures:
		// the copy holding p:b must not pass on the verdict for p:a or p:c.
		{id: "shared_id_states_not_eq_predicate", lang: "python", source: "def f(a, b, c):\n  pass\n",
			query: `((function_definition name: (identifier) @n parameters: (parameters (identifier)? @p)) (#not-eq? @p "b"))`,
			want:  []string{"n:f", "p:a", "p:c"}},
		// Two in-progress states share a match id and hold different captures:
		// the copy holding p:b must not pass on the verdict for p:a or p:c.
		{id: "shared_id_states_any_of_predicate", lang: "python", source: "def f(a, b, c):\n  pass\n",
			query: `((function_definition name: (identifier) @n parameters: (parameters (identifier)? @p)) (#any-of? @p "a" "c"))`,
			want:  []string{"n:f", "p:a", "p:c"}},
		// Two in-progress states share a match id and hold different captures:
		// the copy holding the second parameter must not pass on the first copy.
		{id: "shared_id_states_match_predicate_go", lang: "go", source: "package p\nfunc f(a int, b int) {}\n",
			query: `((parameter_list (parameter_declaration)? @p) (#match? @p "^a"))`,
			want:  []string{"p:a int"}},
		// pins how often a quantified alternation capture repeats; expectation taken from the Go stream and confirmed against C by this test
		{id: "repeated_capture_per_match", lang: "json", source: `[1,2,3]`,
			query: `(array ["," (number)]* @x)`,
			want:  []string{"x:1", "x:1", "x:1", "x:1", "x:1", "x:,", "x:2", "x:,", "x:3"}},
		// A directive can start with a matcher in place of a keyword, so @d has to wait for @k. The grammar has
		// two symbols named "directive".
		{id: "capture_waits_for_an_uncertain_child", lang: "caddy", source: "a.b {\n\t@m {\n\t\tpath /x\n\t}\n}\n",
			query: `(directive (keyword) @k) @d`,
			want:  []string{"d:path /x\n", "k:path"}},
	}
	ran := 0
	for _, tc := range cases {
		tc := tc
		t.Run(tc.id, func(t *testing.T) {
			ran++
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			deadline := func(stage string) {
				if err := ctx.Err(); err != nil {
					t.Fatalf("%s: %v", stage, err)
				}
			}
			deadline("before Go parse")
			src := []byte(tc.source)
			goTree, goLang, err := parseWithGo(parityCase{name: tc.lang, source: tc.source}, src, nil)
			if err != nil {
				t.Fatalf("Go parse error: %v", err)
			}
			defer releaseGoTree(goTree)
			deadline("after Go parse")
			cLang, err := ParityCLanguage(tc.lang)
			if err != nil {
				t.Fatalf("load C parser: %v", err)
			}
			cParser := sitter.NewParser()
			defer cParser.Close()
			cParser.SetTimeoutMicros(uint64(time.Minute.Microseconds()))
			if err := cParser.SetLanguage(cLang); err != nil {
				t.Fatalf("C SetLanguage: %v", err)
			}
			cTree := cParser.Parse(src, nil)
			if cTree == nil || cTree.RootNode() == nil {
				t.Fatal("C parser returned nil tree")
			}
			defer cTree.Close()
			deadline("after C parse")
			goQuery, err := gotreesitter.NewQuery(tc.query, goLang)
			if err != nil {
				t.Fatalf("Go NewQuery: %v", err)
			}
			cQuery, queryErr := sitter.NewQuery(cLang, tc.query)
			if queryErr != nil {
				t.Fatalf("C NewQuery: %v", queryErr)
			}
			defer cQuery.Close()

			var goStream []string
			cursor := goQuery.Exec(goTree.RootNode(), goLang, src)
			for {
				deadline("while reading Go captures")
				capture, ok := cursor.NextCapture()
				if !ok {
					break
				}
				goStream = append(goStream, capture.Name+":"+capture.Text(src))
			}
			deadline("after Go captures")
			cStream := cCaptureStream(ctx, cQuery, cTree, src)
			deadline("after C captures")
			if !slices.Equal(goStream, cStream) || !slices.Equal(goStream, tc.want) {
				t.Fatalf("captures Go=%q C=%q want=%q", goStream, cStream, tc.want)
			}
		})
	}
	if ran == 0 {
		t.Fatalf("no cases ran")
	}
}

// cCaptureStream returns the binding's Captures iterator as name:text. It
// stops early when ctx is done; the caller reports the deadline error.
func cCaptureStream(ctx context.Context, q *sitter.Query, tree *sitter.Tree, src []byte) []string {
	cursor := sitter.NewQueryCursor()
	defer cursor.Close()
	names := q.CaptureNames()
	captures := cursor.Captures(q, tree.RootNode(), src)
	var out []string
	for {
		if ctx.Err() != nil {
			return out
		}
		m, index := captures.Next()
		if m == nil {
			return out
		}
		c := m.Captures[index]
		name := ""
		if int(c.Index) < len(names) {
			name = names[c.Index]
		}
		out = append(out, name+":"+string(src[c.Node.StartByte():c.Node.EndByte()]))
	}
}
