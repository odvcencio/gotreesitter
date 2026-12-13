package grep

import (
	"testing"

	"github.com/odvcencio/gotreesitter"
)

// RF-2056a-2: MatchSexp results are not code-pattern results, so
// deduplication must not collapse distinct matches that happen to
// share an (empty) span and no captures.
func TestMatchSexpDistinctMatchesNotDeduped(t *testing.T) {
	lang := testLang(t, "javascript")
	results, err := MatchSexp(lang, "(identifier)", []byte("a; b; c"))
	if err != nil {
		t.Fatalf("MatchSexp error: %v", err)
	}
	defer ReleaseResults(results)
	if len(results) != 3 {
		t.Fatalf("MatchSexp((identifier), \"a; b; c\") = %d results, want 3", len(results))
	}
}

// RF-2056a-2: two query patterns matching the same node each keep
// their own result, as in C (one match per pattern).
func TestMatchSexpTwoPatternsSameNodeKept(t *testing.T) {
	lang := testLang(t, "javascript")
	results, err := MatchSexp(lang, "(identifier) @x\n(identifier) @x", []byte("a"))
	if err != nil {
		t.Fatalf("MatchSexp error: %v", err)
	}
	defer ReleaseResults(results)
	if len(results) != 2 {
		t.Fatalf("two patterns matching same node = %d results, want 2 (one per pattern)", len(results))
	}
}

// RF-2056a-2: for code-pattern results, a duplicate whose second copy
// carries a validated target must keep the target, so Replace (which
// consumes targetBounds, rewrite.go) applies the edit instead of
// dropping it behind an earlier target-less copy. The query below is
// a code-pattern execution (targetRootCapture set): pattern 0 yields
// the same span and @NAME capture with no target, pattern 1 also
// captures the root, giving it a target over the same span.
func TestDedupKeepsTargetCopy(t *testing.T) {
	lang := testLang(t, "javascript")
	source := []byte("a")
	query, err := gotreesitter.NewQuery("(identifier) @NAME\n(identifier) @NAME @__GREP_MATCH_ROOT__", lang)
	if err != nil {
		t.Fatalf("NewQuery error: %v", err)
	}
	cp := &CompiledPattern{
		Query:             query,
		Lang:              lang,
		SExpr:             "(identifier) @NAME",
		targetRootCapture: "__GREP_MATCH_ROOT__",
	}
	tree, err := parseSnippet(lang, source)
	if err != nil {
		t.Fatalf("parseSnippet error: %v", err)
	}
	results, err := executeMatchBound(cp, source, gotreesitter.Bind(tree))
	if err != nil {
		t.Fatalf("executeMatchBound error: %v", err)
	}
	defer ReleaseResults(results)
	if len(results) != 1 {
		t.Fatalf("duplicate code-pattern results = %d, want 1", len(results))
	}
	start, end, ok := results[0].targetBounds()
	if !ok {
		t.Fatal("kept duplicate has no target, want the copy with a target")
	}
	if start != 0 || end != 1 {
		t.Fatalf("target bounds = [%d,%d], want [0,1]", start, end)
	}
	// The edit Replace would compute from these bounds applies.
	out := ApplyEdits(source, []Edit{{StartByte: start, EndByte: end, Replacement: []byte("z")}})
	if string(out) != "z" {
		t.Fatalf("edit from kept target = %q, want %q", out, "z")
	}
}
