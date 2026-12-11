package query_test

import (
	"slices"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

func collectAllRoutes(t *testing.T, q *gotreesitter.Query, tree *gotreesitter.Tree, start *gotreesitter.Node, lang *gotreesitter.Language, src []byte) (bulk, into, stream []string) {
	t.Helper()
	format := func(ms []gotreesitter.QueryMatch) []string {
		out := make([]string, 0, len(ms))
		for _, m := range ms {
			parts := make([]string, len(m.Captures))
			for i, c := range m.Captures {
				s, e := c.ByteRange()
				parts[i] = c.Name + "=" + c.Text(src) + "@" + formatRange(s, e)
			}
			out = append(out, "p"+itoa(m.PatternIndex)+"["+strings.Join(parts, " ")+"]")
		}
		return out
	}

	if start == tree.RootNode() && lang == tree.Language() && string(src) == string(tree.Source()) {
		bulk = format(q.Execute(tree))
		prefix := []gotreesitter.QueryMatch{{PatternIndex: 999}}
		gotInto := q.ExecuteInto(tree, prefix)
		if len(gotInto) < 1 || gotInto[0].PatternIndex != 999 {
			t.Fatalf("ExecuteInto overwrote caller prefix: %+v", gotInto)
		}
		into = format(gotInto[1:])
	} else {
		bulk = format(q.ExecuteNode(start, lang, src))
		into = bulk
	}

	cur := q.Exec(start, lang, src)
	var streamed []gotreesitter.QueryMatch
	for {
		m, ok := cur.NextMatch()
		if !ok {
			break
		}
		streamed = append(streamed, m)
	}
	stream = format(streamed)

	if !slices.Equal(bulk, into) {
		t.Fatalf("Execute and ExecuteInto disagree:\n  Execute:     %v\n  ExecuteInto: %v", bulk, into)
	}
	if !slices.Equal(bulk, stream) {
		t.Fatalf("Execute and Exec/NextMatch disagree:\n  Execute:   %v\n  NextMatch: %v", bulk, stream)
	}
	return bulk, into, stream
}

func formatRange(s, e uint32) string {
	return itoa(int(s)) + "-" + itoa(int(e))
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// TestUnifiedQueryArmLocalPredicatesAndDirectives verifies arm-local predicates
// (overlapping arms with identical captures and opposite predicates, suffixes
// rebinding the same capture, optional child predicates, ancestor predicates,
// and non-promoted arm-local directives) on real ccore-backed JS trees across
// Execute, ExecuteInto, Exec/NextMatch, and Highlighter.
func TestUnifiedQueryArmLocalPredicatesAndDirectives(t *testing.T) {
	lang := grammars.JavascriptLanguage()
	src := []byte("foo(1); bar(2); baz(3);\n")
	tree, err := gotreesitter.NewParser(lang).Parse(src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()

	t.Run("overlapping_arms_opposite_predicates_with_suffix", func(t *testing.T) {
		q, err := gotreesitter.NewQuery(`
(call_expression
  function: [
    ((identifier) @fn (#eq? @fn "foo"))
    ((identifier) @fn (#eq? @fn "bar"))
  ]
  arguments: (arguments (number) @arg))
`, lang)
		if err != nil {
			t.Fatalf("NewQuery: %v", err)
		}
		got, _, _ := collectAllRoutes(t, q, tree, tree.RootNode(), lang, src)
		want := []string{
			"p0[fn=foo@0-3 arg=1@4-5]",
			"p0[fn=bar@8-11 arg=2@12-13]",
		}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("arm_capture_scope_excludes_later_sibling_rebind", func(t *testing.T) {
		src2 := []byte("f(foo, baz); f(bar, baz);\n")
		t2, err := gotreesitter.NewParser(lang).Parse(src2)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		defer t2.Release()

		q, err := gotreesitter.NewQuery(`
(arguments
  [
    ((identifier) @x (#eq? @x "foo"))
    ((identifier) @x (#eq? @x "bar"))
  ]
  (identifier) @x)
`, lang)
		if err != nil {
			t.Fatalf("NewQuery: %v", err)
		}
		got, _, _ := collectAllRoutes(t, q, t2, t2.RootNode(), lang, src2)
		want := []string{
			"p0[x=foo@2-5 x=baz@7-10]",
			"p0[x=bar@15-18 x=baz@20-23]",
		}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("arm_local_ancestor_predicate_on_subnode", func(t *testing.T) {
		src3 := []byte("function f() { return foo(); }\n")
		t3, err := gotreesitter.NewParser(lang).Parse(src3)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		defer t3.Release()

		// Find the call_expression subnode whose ancestor function_declaration lies ABOVE it.
		var callNode *gotreesitter.Node
		gotreesitter.Walk(t3.RootNode(), func(n *gotreesitter.Node, _ int) gotreesitter.WalkAction {
			if n.Type(lang) == "call_expression" {
				callNode = n
				return gotreesitter.WalkStop
			}
			return gotreesitter.WalkContinue
		})
		if callNode == nil {
			t.Fatal("missing call_expression")
		}

		q, err := gotreesitter.NewQuery(`
[
  ((identifier) @hit (#has-ancestor? @hit class_declaration))
  ((identifier) @hit (#has-ancestor? @hit function_declaration))
]
`, lang)
		if err != nil {
			t.Fatalf("NewQuery: %v", err)
		}
		got, _, _ := collectAllRoutes(t, q, t3, callNode, lang, src3)
		want := []string{"p0[hit=foo@22-25]"}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("arm_local_directive_not_promoted_to_pattern", func(t *testing.T) {
		q, err := gotreesitter.NewQuery(`
[
  ((identifier) @id (#eq? @id "foo") (#strip! @id "^f"))
  ((identifier) @id (#eq? @id "bar"))
]
`, lang)
		if err != nil {
			t.Fatalf("NewQuery: %v", err)
		}
		got, _, _ := collectAllRoutes(t, q, tree, tree.RootNode(), lang, src)
		// Arm-local directives pass through the predicate check without modifying capture text.
		want := []string{
			"p0[id=foo@0-3]",
			"p0[id=bar@8-11]",
		}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("highlighter_supports_arm_local_predicates", func(t *testing.T) {
		hl, err := gotreesitter.NewHighlighter(lang, `
[
  ((identifier) @function (#eq? @function "foo"))
  ((identifier) @variable (#eq? @variable "bar"))
]
`)
		if err != nil {
			t.Fatalf("NewHighlighter: %v", err)
		}
		ranges := hl.Highlight(src)
		if len(ranges) != 2 {
			t.Fatalf("Highlight ranges: got %+v, want 2", ranges)
		}
		if ranges[0].Capture != "function" || ranges[0].StartByte != 0 || ranges[0].EndByte != 3 {
			t.Fatalf("range[0] = %+v, want function 0-3", ranges[0])
		}
		if ranges[1].Capture != "variable" || ranges[1].StartByte != 8 || ranges[1].EndByte != 11 {
			t.Fatalf("range[1] = %+v, want variable 8-11", ranges[1])
		}
	})
}

// TestUnifiedQueryPublicDialectAndShortSource verifies public dialect features
// that internal/query.Compile rejects (standalone trailing predicates, bare
// child identifiers, skipped dots in alternations, unknown anonymous literals,
// empty queries), public #any-eq? CLI fallthrough on no satisfying node, and short
// caller-supplied source matching Node.Text semantics.
func TestUnifiedQueryPublicDialectAndShortSource(t *testing.T) {
	lang := grammars.JavascriptLanguage()
	src := []byte("const alpha = 1;\nconst beta = 2;\n")
	tree, err := gotreesitter.NewParser(lang).Parse(src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()

	t.Run("standalone_trailing_predicate", func(t *testing.T) {
		q, err := gotreesitter.NewQuery("(identifier) @id\n(#eq? @id \"beta\")\n", lang)
		if err != nil {
			t.Fatalf("NewQuery: %v", err)
		}
		got, _, _ := collectAllRoutes(t, q, tree, tree.RootNode(), lang, src)
		want := []string{"p0[id=beta@23-27]"}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("bare_child_identifier_and_skipped_alt_dots_and_unknown_literal", func(t *testing.T) {
		q, err := gotreesitter.NewQuery(`
(variable_declarator name: identifier @n)
[. "const" . "nonexistent_keyword_xyz" .] @kw
"nonexistent_keyword_xyz" @never
`, lang)
		if err != nil {
			t.Fatalf("NewQuery: %v", err)
		}
		got, _, _ := collectAllRoutes(t, q, tree, tree.RootNode(), lang, src)
		want := []string{
			"p1[kw=const@0-5]",
			"p0[n=alpha@6-11]",
			"p1[kw=const@17-22]",
			"p0[n=beta@23-27]",
		}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("empty_query", func(t *testing.T) {
		q, err := gotreesitter.NewQuery("  ; comment only\n", lang)
		if err != nil {
			t.Fatalf("NewQuery: %v", err)
		}
		got, _, _ := collectAllRoutes(t, q, tree, tree.RootNode(), lang, src)
		if len(got) != 0 {
			t.Fatalf("got %v, want empty", got)
		}
	})

	// CLI v0.27.1 (lib/binding_rust/lib.rs, satisfies_text_predicates):
	// #any-eq? falls through to true when no node satisfies it, so the
	// pattern matches even though no @doc equals "// missing".
	t.Run("any_eq_accepts_when_no_item_matches_cli_fallthrough", func(t *testing.T) {
		src2 := []byte("// a\n// b\nlet x = 1;\n")
		t2, err := gotreesitter.NewParser(lang).Parse(src2)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		defer t2.Release()

		q, err := gotreesitter.NewQuery(`((program (comment)+ @doc) (#any-eq? @doc "// missing"))`, lang)
		if err != nil {
			t.Fatalf("NewQuery: %v", err)
		}
		got, _, _ := collectAllRoutes(t, q, t2, t2.RootNode(), lang, src2)
		if len(got) != 1 {
			t.Fatalf("got %v, want 1 match when no @doc equals \"// missing\" (CLI v0.27.1 #any-eq? fallthrough)", got)
		}
	})

	t.Run("short_caller_source_rejects_clamped_span", func(t *testing.T) {
		// "alpha" sits at bytes [6, 11); pass a truncated 9-byte source "const alp".
		// Node.Text rejects overlong spans and returns "", so #eq? @id "alp" MUST NOT match,
		// while #eq? @id "" matches both the ccore and materialized paths.
		shortSrc := []byte("const alp")
		qClamp, err := gotreesitter.NewQuery(`((identifier) @id (#eq? @id "alp"))`, lang)
		if err != nil {
			t.Fatalf("NewQuery: %v", err)
		}
		gotClamp, _, _ := collectAllRoutes(t, qClamp, tree, tree.RootNode(), lang, shortSrc)
		if len(gotClamp) != 0 {
			t.Fatalf("short source falsely clamped node span: got %v, want 0 matches", gotClamp)
		}
	})
}

// TestUnifiedQuerySubnodeSupertypeProvenance verifies that executing a query on
// a subnode preserves hidden supertype provenance from ancestors above the Exec
// start node on real ccore-parsed trees.
func TestUnifiedQuerySubnodeSupertypeProvenance(t *testing.T) {
	lang := grammars.JavascriptLanguage()
	src := []byte("const x = foo + 1;\n")
	tree, err := gotreesitter.NewParser(lang).Parse(src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()

	var idNode *gotreesitter.Node
	gotreesitter.Walk(tree.RootNode(), func(n *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		if n.Type(lang) == "identifier" && n.Text(src) == "foo" {
			idNode = n
			return gotreesitter.WalkStop
		}
		return gotreesitter.WalkContinue
	})
	if idNode == nil {
		t.Fatal("missing identifier foo")
	}

	for _, pat := range []string{`(primary_expression/identifier) @expr`, `(expression) @expr`} {
		q, err := gotreesitter.NewQuery(pat, lang)
		if err != nil {
			t.Fatalf("NewQuery(%q): %v", pat, err)
		}
		got, _, _ := collectAllRoutes(t, q, tree, idNode, lang, src)
		want := []string{"p0[expr=foo@10-13]"}
		if !slices.Equal(got, want) {
			t.Fatalf("subnode supertype match (%s) = %v, want %v", pat, got, want)
		}
	}
}

// TestUnifiedQueryLimitsMixedCaptureAndDisablePattern checks output match limits
// with rejected predicates interleaved, exact n vs n+1 probe, mixed NextCapture
// and NextMatch, DisablePattern before and after lazy compilation, and safe
// empty results after tree.Release().
func TestUnifiedQueryLimitsMixedCaptureAndDisablePattern(t *testing.T) {
	lang := grammars.JavascriptLanguage()
	src := []byte("bad1; ok1; bad2; ok2; ok3;\n")
	tree, err := gotreesitter.NewParser(lang).Parse(src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	q, err := gotreesitter.NewQuery(`((identifier) @x (#match? @x "^ok"))`, lang)
	if err != nil {
		t.Fatalf("NewQuery: %v", err)
	}

	// Limit = 2 with 3 passing matches (interleaved with rejected matches): exceeded = true.
	c2 := q.Exec(tree.RootNode(), lang, src)
	c2.SetMatchLimit(2)
	var got2 []string
	for {
		m, ok := c2.NextMatch()
		if !ok {
			break
		}
		got2 = append(got2, m.Captures[0].Text(src))
	}
	if !slices.Equal(got2, []string{"ok1", "ok2"}) {
		t.Fatalf("limit=2 got %v, want [ok1 ok2]", got2)
	}
	if !c2.DidExceedMatchLimit() {
		t.Fatal("limit=2: DidExceedMatchLimit = false, want true")
	}

	// Limit = 3 with exact 3 passing matches: exceeded = false.
	c3 := q.Exec(tree.RootNode(), lang, src)
	c3.SetMatchLimit(3)
	var got3 []string
	for {
		m, ok := c3.NextMatch()
		if !ok {
			break
		}
		got3 = append(got3, m.Captures[0].Text(src))
	}
	if !slices.Equal(got3, []string{"ok1", "ok2", "ok3"}) {
		t.Fatalf("limit=3 got %v, want [ok1 ok2 ok3]", got3)
	}
	if c3.DidExceedMatchLimit() {
		t.Fatal("limit=3: DidExceedMatchLimit = true, want false")
	}

	// Mixed NextCapture / NextMatch discards remaining captures of the current match.
	qPair, err := gotreesitter.NewQuery(`(identifier) @a @b`, lang)
	if err != nil {
		t.Fatalf("NewQuery: %v", err)
	}
	cm := qPair.Exec(tree.RootNode(), lang, src)
	firstCap, ok := cm.NextCapture()
	if !ok || firstCap.Name != "a" || firstCap.Text(src) != "bad1" {
		t.Fatalf("first NextCapture = (%+v, %v), want a=bad1", firstCap, ok)
	}
	secondMatch, ok := cm.NextMatch()
	if !ok || len(secondMatch.Captures) != 2 || secondMatch.Captures[0].Text(src) != "ok1" {
		t.Fatalf("NextMatch after partial NextCapture = (%+v, %v), want ok1", secondMatch, ok)
	}

	// DisablePattern before and after lazy compilation.
	qMulti, err := gotreesitter.NewQuery("(identifier) @id\n(expression_statement) @stmt\n", lang)
	if err != nil {
		t.Fatalf("NewQuery: %v", err)
	}
	qMulti.DisablePattern(0) // before first execution
	ms := qMulti.Execute(tree)
	for _, m := range ms {
		if m.PatternIndex == 0 {
			t.Fatalf("pattern 0 matched despite DisablePattern before compile: %+v", m)
		}
	}
	if len(ms) == 0 {
		t.Fatal("expected pattern 1 matches")
	}
	qMulti.DisablePattern(1) // after lazy compilation
	if after := qMulti.Execute(tree); len(after) != 0 {
		t.Fatalf("expected 0 matches after disabling all patterns, got %d", len(after))
	}

	// Releasing tree causes subsequent Execute / Exec calls to return cleanly.
	tree.Release()
	if got := q.Execute(tree); len(got) != 0 {
		t.Fatalf("Execute on released tree returned %d matches, want 0", len(got))
	}
	cr := q.Exec(tree.RootNode(), lang, src)
	if _, ok := cr.NextMatch(); ok {
		t.Fatal("NextMatch on released tree returned match, want false")
	}
}

func TestUnifiedQueryDisableMultiWildcardPatternBeforeAndAfterCompile(t *testing.T) {
	lang := grammars.JavascriptLanguage()
	src := []byte("const a = 1;")
	tree, err := gotreesitter.NewParser(lang).Parse(src)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	defer tree.Release()

	// Before lazy compile.
	qBefore, err := gotreesitter.NewQuery(`[(_) _] @x`, lang)
	if err != nil {
		t.Fatalf("NewQuery: %v", err)
	}
	qBefore.DisablePattern(0)
	if ms := qBefore.Execute(tree); len(ms) != 0 {
		t.Fatalf("DisablePattern(0) before compile on [(_) _]: got %d matches, want 0", len(ms))
	}

	// After lazy compile.
	qAfter, err := gotreesitter.NewQuery(`[(_) _] @x`, lang)
	if err != nil {
		t.Fatalf("NewQuery: %v", err)
	}
	if ms := qAfter.Execute(tree); len(ms) == 0 {
		t.Fatal("expected non-empty matches before DisablePattern")
	}
	qAfter.DisablePattern(0)
	if ms := qAfter.Execute(tree); len(ms) != 0 {
		t.Fatalf("DisablePattern(0) after compile on [(_) _]: got %d matches, want 0", len(ms))
	}
}

func TestUnifiedQueryNestedAlternativesArmCaptureOrderAndMaxStartDepthZero(t *testing.T) {
	lang := grammars.JavascriptLanguage()

	// 1. Nested alternatives [[(identifier) (number)] (string)] @x on parsed ccore tree.
	srcAlt := []byte(`const x = 1; const y = "hi"; true;`)
	treeAlt, err := gotreesitter.NewParser(lang).Parse(srcAlt)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	defer treeAlt.Release()

	qAlt, err := gotreesitter.NewQuery(`[[(identifier) (number)] (string)] @x`, lang)
	if err != nil {
		t.Fatalf("NewQuery nested alt: %v", err)
	}
	var gotAlt []string
	for _, m := range qAlt.Execute(treeAlt) {
		gotAlt = append(gotAlt, m.Captures[0].Text(srcAlt))
	}
	wantAlt := []string{"x", "1", "y", `"hi"`}
	if !slices.Equal(gotAlt, wantAlt) {
		t.Fatalf("parsed nested alt = %v, want %v", gotAlt, wantAlt)
	}

	// 2. Arm-local capture order: outer precedes inner in NextMatch and NextCapture.
	srcOrder := []byte("x; y;")
	treeOrder, err := gotreesitter.NewParser(lang).Parse(srcOrder)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	defer treeOrder.Release()

	qOrder, err := gotreesitter.NewQuery(`[((identifier) @inner (#eq? @inner "x"))] @outer`, lang)
	if err != nil {
		t.Fatalf("NewQuery arm order: %v", err)
	}
	curOrder := qOrder.Exec(treeOrder.RootNode(), lang, srcOrder)
	var gotCaps []string
	for {
		cap, ok := curOrder.NextCapture()
		if !ok {
			break
		}
		gotCaps = append(gotCaps, cap.Name+":"+cap.Text(srcOrder))
	}
	wantCaps := []string{"outer:x", "inner:x"}
	if !slices.Equal(gotCaps, wantCaps) {
		t.Fatalf("NextCapture order = %v, want %v", gotCaps, wantCaps)
	}

	// 3. Wildcard-root skip (_ (identifier) @id) must still match depth-0 root under SetMaxStartDepth(0).
	srcDepth := []byte("foo(bar)")
	treeDepth, err := gotreesitter.NewParser(lang).Parse(srcDepth)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	defer treeDepth.Release()
	var callNode *gotreesitter.Node
	gotreesitter.Walk(treeDepth.RootNode(), func(n *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		if n.Type(lang) == "call_expression" && callNode == nil {
			callNode = n
			return gotreesitter.WalkStop
		}
		return gotreesitter.WalkContinue
	})
	if callNode == nil {
		t.Fatal("call_expression not found")
	}
	qDepth, err := gotreesitter.NewQuery(`(_ (identifier) @id)`, lang)
	if err != nil {
		t.Fatalf("NewQuery wildcard depth: %v", err)
	}
	curDepth := qDepth.Exec(callNode, lang, srcDepth)
	curDepth.SetMaxStartDepth(0)
	var gotDepth []string
	for {
		m, ok := curDepth.NextMatch()
		if !ok {
			break
		}
		gotDepth = append(gotDepth, m.Captures[0].Text(srcDepth))
	}
	// call_expression's direct identifier child is "foo" (root at depth 0);
	// "bar" lives inside arguments (root at depth 1) and must not match.
	if !slices.Equal(gotDepth, []string{"foo"}) {
		t.Fatalf("SetMaxStartDepth(0) on (_ (identifier) @id) = %v, want [foo]", gotDepth)
	}

	// 4. Mismatched real languages: Go query (identifier) on parsed JSON tree must match 0.
	goLang := grammars.GoLanguage()
	jsonLang := grammars.JsonLanguage()
	jsonSrc := []byte(`{"a": [1, true, false, null]}`)
	jsonTree, err := gotreesitter.NewParser(jsonLang).Parse(jsonSrc)
	if err != nil {
		t.Fatalf("parse json failed: %v", err)
	}
	defer jsonTree.Release()
	qGo, err := gotreesitter.NewQuery(`(identifier) @id`, goLang)
	if err != nil {
		t.Fatalf("NewQuery go: %v", err)
	}
	if ms := qGo.Execute(jsonTree); len(ms) != 0 {
		t.Fatalf("Go (identifier) on JSON tree matched %d nodes (%+v), want 0", len(ms), ms)
	}
}
