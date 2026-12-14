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

// RF-2056a-2: for code-pattern results, a duplicate copy carrying a
// validated target must be kept over a target-less copy of the same
// span and captures, whichever pattern order the query lists them in,
// so Replace (which consumes targetBounds via replaceCompiled,
// rewrite.go) applies the edit instead of dropping it. The queries
// below are code-pattern executions (targetRootCapture set): one
// pattern yields the same span and @NAME capture with no target, the
// other also captures the root, giving it a target over the same span.
func TestDedupKeepsTargetCopy(t *testing.T) {
	lang := testLang(t, "javascript")
	source := []byte("a")
	tests := []struct {
		name  string
		query string
	}{
		{"targetless_first", "(identifier) @NAME\n(identifier) @NAME @__GREP_MATCH_ROOT__"},
		{"targeted_first", "(identifier) @NAME @__GREP_MATCH_ROOT__\n(identifier) @NAME"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			query, err := gotreesitter.NewQuery(tc.query, lang)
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
			ReleaseResults(results)

			// The edit Replace computes from these bounds (through
			// replaceCompiled, its shared candidate loop) applies.
			rr, err := replaceCompiled(cp, "z", source)
			if err != nil {
				t.Fatalf("replaceCompiled error: %v", err)
			}
			if len(rr.Edits) != 1 {
				t.Fatalf("replaceCompiled edits = %d, want 1 (%v)", len(rr.Edits), rr.Edits)
			}
			edit := rr.Edits[0]
			if edit.StartByte != 0 || edit.EndByte != 1 || string(edit.Replacement) != "z" {
				t.Fatalf("edit = [%d,%d] %q, want [0,1] %q", edit.StartByte, edit.EndByte, edit.Replacement, "z")
			}
			out := ApplyEdits(source, rr.Edits)
			if string(out) != "z" {
				t.Fatalf("edit from kept target = %q, want %q", out, "z")
			}
		})
	}
}

// RF-2056a-2: deduplicateCodePatternResults keeps the targeted copy
// and drops the target-less one in either input order, deterministically
// and without relying on query-engine match ordering.
func TestDeduplicateCodePatternResultsKeepsTargetEitherOrder(t *testing.T) {
	makeTargetless := func() Result {
		return Result{
			StartByte: 0,
			EndByte:   1,
			Captures: map[string]Capture{
				"NAME": {Name: "NAME", Text: []byte("a"), StartByte: 0, EndByte: 1},
			},
		}
	}
	makeTargeted := func() Result {
		r := makeTargetless()
		r.hasTarget = true
		r.targetStartByte = 0
		r.targetEndByte = 1
		return r
	}
	tests := []struct {
		name    string
		results []Result
	}{
		{"targetless_first", []Result{makeTargetless(), makeTargeted()}},
		{"targeted_first", []Result{makeTargeted(), makeTargetless()}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			kept := deduplicateCodePatternResults(tc.results)
			if len(kept) != 1 {
				t.Fatalf("deduplicated results = %d, want 1", len(kept))
			}
			start, end, ok := kept[0].targetBounds()
			if !ok || start != 0 || end != 1 {
				t.Fatalf("kept target = [%d,%d] ok=%v, want [0,1] ok=true", start, end, ok)
			}
		})
	}
}
