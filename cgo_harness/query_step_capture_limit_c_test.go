//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// Pinned C (cgo_harness/internal/coracle/src/query.c:27) defines
// MAX_STEP_CAPTURE_COUNT 3. query_step__add_capture (:987-994) writes the
// first free slot and silently does nothing when all three are taken; its
// only caller (:2960) adds each suffix capture to the pattern's first step
// and, following forward alternative_index links, to each alternative step.
// Step duplication for quantifier loop-backs inside alternations (:3175-3178)
// is a struct copy, so it copies exactly those three ids. The cursor's
// capture routine (:3908-3914) emits at most those three ids. So a 4th+
// capture on one step (or on each alternative step) is dropped by C.
//
// Pinned C (:28) defines MAX_NEGATED_FIELD_COUNT 8. The parse loop
// (:2704, :2732-2735) still validates every !field name, but stores only
// the first eight field ids in negated_field_ids; the 9th and later ids
// are dropped. ts_query__add_negated_fields (:2180-2230) records only that
// truncated list, and the cursor (:4306-4319) checks only the stored ids,
// so a node that has the 9th/10th negated field still matches.
//
// A text predicate on a capture that was dropped therefore has no nodes:
// go-tree-sitter's EqString check (internal/coracle/query.go:935-949)
// falls through its loop and returns true, so e.g. (#eq? @c5 "x") passes
// for every identifier when @c5 never made it onto the step (C drops @c4
// and @c5). ts_query_disable_capture (:3391-3405) likewise removes @c5
// from steps where it is absent, i.e. it is a no-op in that case.
//
// Go must drop the same captures and negated fields. Each case is compiled
// with pinned C and with gotreesitter's public query API and the capture
// lists (pattern index, capture name, node span, order) are compared
// exactly via qslCompare / qslcCompare.
func TestQueryStepCaptureLimitLockedC(t *testing.T) {
	cases := []struct {
		name  string
		query string
	}{
		{"three-captures", "(identifier) @a @b @c\n"},
		{"four-captures", "(identifier) @a @b @c @d\n"},
		{"five-captures", "(identifier) @a @b @c @d @e\n"},
		{"quantified-four-captures", "((identifier) @a @b @c @d)+\n"},
		{"alternation-four-captures", "[(identifier) (int_literal)] @a @b @c @d\n"},
	}
	var failed []string
	for _, tc := range cases {
		if !qslCompare(t, tc.name, tc.query) {
			failed = append(failed, tc.name)
		}
	}

	// Five captures on one step plus a predicate on the dropped 5th:
	// C keeps @c1..@c3 only, so (#eq? @c5 "x") has no @c5 nodes and
	// passes vacuously; identifiers x and y all match.
	// The same query with DisableCapture("c5") on both sides must agree:
	// removing an already-dropped capture changes nothing.
	// A wildcard root with four captures keeps @p1..@p3 only.
	extra := []struct {
		name    string
		query   string
		disable string
		src     []byte
	}{
		{"five-captures-predicate-c5", "((identifier) @c1 @c2 @c3 @c4 @c5 (#eq? @c5 \"x\"))\n", "", nil},
		{"five-captures-predicate-c5-disable-c5", "((identifier) @c1 @c2 @c3 @c4 @c5 (#eq? @c5 \"x\"))\n", "c5", nil},
		{"wildcard-root-four-captures", "(_ (identifier) @id) @p1 @p2 @p3 @p4\n", "", nil},
	}
	for _, tc := range extra {
		if !qslcCompare(t, tc.name, tc.query, tc.src, tc.disable) {
			failed = append(failed, tc.name)
		}
	}

	// More than eight negated fields on one step: eight real Go field
	// names that do not occur on binary_expression, then !left (9th)
	// and !right (10th). C drops the 9th/10th, so the binary_expression
	// in x + y still matches even though it has left/right children.
	goLang := grammars.GoLanguage()
	var fillers []string
	seen := map[string]bool{"left": true, "right": true, "operator": true}
	for _, name := range goLang.FieldNames {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		fillers = append(fillers, "!"+name)
		if len(fillers) == 8 {
			break
		}
	}
	if len(fillers) != 8 {
		t.Fatalf("Go grammar FieldNames: got %d filler fields, want 8", len(fillers))
	}
	negatedQuery := "(binary_expression " + strings.Join(fillers, " ") + " !left !right) @b\n"
	negatedSrc := []byte("package p\nfunc f() { _ = x + y }\n")
	if !qslcCompare(t, "negated-fields-beyond-8", negatedQuery, negatedSrc, "") {
		failed = append(failed, "negated-fields-beyond-8")
	}

	if len(failed) > 0 {
		t.Fatalf("Go captures disagree with C for steps with >3 captures in cases %v; see logs above", failed)
	}
}

// qslcCompare is qslCompare with an optional source (nil = qslSetup's
// source) and an optional capture to disable on both the C and Go queries
// before matching.
func qslcCompare(t *testing.T, name, query string, src []byte, disable string) bool {
	t.Helper()
	var goLang *gotreesitter.Language
	var cLang *sitter.Language
	var srcBytes []byte
	var cTree *sitter.Tree
	var goTree *gotreesitter.Tree
	if src == nil {
		var defSrc []byte
		goLang, cLang, defSrc, cTree, goTree = qslSetup(t)
		srcBytes = defSrc
	} else {
		goLang = grammars.GoLanguage()
		var err error
		cLang, err = COracleLanguage("go")
		if err != nil {
			t.Fatal(err)
		}
		srcBytes = src
		cParser := sitter.NewParser()
		if err := cParser.SetLanguage(cLang); err != nil {
			t.Fatal(err)
		}
		cTree = cParser.Parse(srcBytes, nil)
		if cTree == nil {
			t.Fatal("C returned no tree")
		}
		goTree, err = gotreesitter.NewParser(goLang).Parse(srcBytes)
		if err != nil {
			t.Fatal(err)
		}
	}
	defer cTree.Close()
	defer goTree.Release()

	cQuery, cErr := sitter.NewQuery(cLang, query)
	goQuery, goErr := gotreesitter.NewQuery(query, goLang)
	t.Logf("%s: C compile err=%s Go compile err=%s", name, qslTrunc(cErr), qslTrunc(goErr))
	if (cErr == nil) != (goErr == nil) {
		t.Logf("%s: compile disagreement C err=%s Go err=%s", name, qslTrunc(cErr), qslTrunc(goErr))
		return false
	}
	if cErr != nil {
		return true
	}
	defer cQuery.Close()
	if disable != "" {
		cQuery.DisableCapture(disable)
		goQuery.DisableCapture(disable)
	}
	if goQuery.PatternCount() != int(cQuery.PatternCount()) {
		t.Logf("%s: pattern count Go=%d C=%d", name, goQuery.PatternCount(), cQuery.PatternCount())
		return false
	}
	want := qslCapturesC(t, cQuery, cTree, srcBytes)
	got := qslCapturesGo(t, goQuery, goTree)
	t.Logf("%s: captures C=%d Go=%d firstC=%v firstGo=%v lastC=%v lastGo=%v", name, len(want), len(got), qslHead(want), qslHead(got), qslTail(want), qslTail(got))
	t.Logf("%s: pattern counts C %s Go %s", name, qslPatternCounts(want), qslPatternCounts(got))
	if len(want) != len(got) {
		return false
	}
	for i := range want {
		if want[i] != got[i] {
			t.Logf("%s: first capture mismatch at %d: C=%q Go=%q", name, i, want[i], got[i])
			return false
		}
	}
	return true
}
