package grammargen

import (
	"strings"
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter"
)

// scoreParitySample is the per-sample scoring rule for the real-corpus
// parity tests (A8-1): SExpr parity counts only a real S-expression
// match, and deep parity counts only a divergence-free deep compare.
// A clean deep compare must not credit SExpr parity when the
// S-expressions themselves differ.
func scoreParitySample(sexprMatch bool, divs []parityDivergence) (countSExpr bool, countDeep bool) {
	return sexprMatch, len(divs) == 0
}

// treeHasErrorOrMissing reports whether a tree contains an ERROR or a
// MISSING node (A8-2).
//
// The S-expression string alone cannot be trusted for this: the
// runtime SExpr writers (internal/engine/tree.go:1779
// sexprWriteCore, internal/engine/tree.go:1816
// sexprWriteSynthetic) emit only named or ERROR nodes and never emit
// a "MISSING" marker, so a missing anonymous token such as ")" is
// silently dropped from the S-expression and a missing named node
// appears only under its ordinary type name. The root's
// HasErrorOrMissing/HasError/IsMissing checks (tree.go in the root
// package, delegating to internal/engine) are authoritative; the
// explicit walk below keeps the "any node is missing" condition
// independent of either traversal. The ERROR/MISSING substring check
// is retained as a belt-and-braces fallback for S-expressions produced
// by other writers.
func treeHasErrorOrMissing(root *gotreesitter.Node, sexp string) bool {
	if strings.Contains(sexp, "ERROR") || strings.Contains(sexp, "MISSING") {
		return true
	}
	if root == nil {
		return false
	}
	if root.HasErrorOrMissing() || root.HasError() || root.IsError() || root.IsMissing() {
		return true
	}
	stack := []*gotreesitter.Node{root}
	for len(stack) > 0 {
		last := len(stack) - 1
		n := stack[last]
		stack = stack[:last]
		if n == nil {
			continue
		}
		if n.IsMissing() || n.IsError() {
			return true
		}
		for i := n.ChildCount() - 1; i >= 0; i-- {
			if child := n.Child(i); child != nil {
				stack = append(stack, child)
			}
		}
	}
	return false
}

func TestScoreParitySampleCountsOnlyRealSExprMatch(t *testing.T) {
	tests := []struct {
		name       string
		sexprMatch bool
		divs       []parityDivergence
		wantSExpr  bool
		wantDeep   bool
	}{
		{
			name:       "sexpr mismatch with clean deep compare does not count sexpr",
			sexprMatch: false,
			divs:       nil,
			wantSExpr:  false,
			wantDeep:   true,
		},
		{
			name:       "sexpr match with clean deep compare counts both",
			sexprMatch: true,
			divs:       nil,
			wantSExpr:  true,
			wantDeep:   true,
		},
		{
			name:       "divergences never count deep",
			sexprMatch: true,
			divs:       []parityDivergence{{Path: "root", Category: "type", GenValue: "a", RefValue: "b"}},
			wantSExpr:  true,
			wantDeep:   false,
		},
		{
			name:       "sexpr mismatch with divergences counts neither",
			sexprMatch: false,
			divs:       []parityDivergence{{Path: "root", Category: "missing", GenValue: "true", RefValue: "false"}},
			wantSExpr:  false,
			wantDeep:   false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotSExpr, gotDeep := scoreParitySample(tc.sexprMatch, tc.divs)
			if gotSExpr != tc.wantSExpr || gotDeep != tc.wantDeep {
				t.Errorf("scoreParitySample(%v, %d divs) = (%v, %v), want (%v, %v)",
					tc.sexprMatch, len(tc.divs), gotSExpr, gotDeep, tc.wantSExpr, tc.wantDeep)
			}
		})
	}
}

// buildParenLanguageForParityScoring builds a tiny grammar whose root
// is "(" identifier ")". Parsing "(a" should make error recovery
// insert a MISSING ")" token instead of producing a plain ERROR tree.
func buildParenLanguageForParityScoring(t *testing.T) *gotreesitter.Language {
	t.Helper()
	g := NewGrammar("parity_scoring_paren")
	g.Define("program", Seq(Str("("), Sym("identifier"), Str(")")))
	g.Define("identifier", Pat(`[a-z]+`))
	g.SetExtras(Pat(`\s`))
	lang, err := generateWithTimeout(g, 10*time.Second)
	if err != nil {
		t.Fatalf("generateWithTimeout(paren grammar): %v", err)
	}
	if lang == nil {
		t.Fatalf("generateWithTimeout(paren grammar) returned nil language")
	}
	return lang
}

func parseForParityScoring(t *testing.T, lang *gotreesitter.Language, src string) *gotreesitter.Tree {
	t.Helper()
	type parseResult struct {
		tree *gotreesitter.Tree
		err  error
	}
	done := make(chan parseResult, 1)
	go func() {
		tree, err := gotreesitter.NewParser(lang).Parse([]byte(src))
		done <- parseResult{tree: tree, err: err}
	}()
	select {
	case res := <-done:
		if res.tree == nil {
			t.Fatalf("parse %q returned nil tree (err=%v)", src, res.err)
		}
		return res.tree
	case <-time.After(10 * time.Second):
		t.Fatalf("parse %q timed out after 10s", src)
		return nil
	}
}

func treeHasMissingNodeForParityScoring(root *gotreesitter.Node) bool {
	if root == nil {
		return false
	}
	stack := []*gotreesitter.Node{root}
	for len(stack) > 0 {
		last := len(stack) - 1
		n := stack[last]
		stack = stack[:last]
		if n == nil {
			continue
		}
		if n.IsMissing() {
			return true
		}
		for i := n.ChildCount() - 1; i >= 0; i-- {
			if child := n.Child(i); child != nil {
				stack = append(stack, child)
			}
		}
	}
	return false
}

func TestTreeHasErrorOrMissingAndDeepCompareDetectMissing(t *testing.T) {
	lang := buildParenLanguageForParityScoring(t)

	missingTree := parseForParityScoring(t, lang, "(a")
	defer missingTree.Release()
	cleanTree := parseForParityScoring(t, lang, "(a)")
	defer cleanTree.Release()

	missingRoot := missingTree.RootNode()
	cleanRoot := cleanTree.RootNode()
	if missingRoot == nil || cleanRoot == nil {
		t.Fatalf("nil root: missing=%v clean=%v", missingRoot, cleanRoot)
	}
	missingSexp := missingRoot.SExpr(lang)
	cleanSexp := cleanRoot.SExpr(lang)
	t.Logf("missing-tool: sexp=%q hasError=%v hasErrorOrMissing=%v hasMissingNode=%v",
		missingSexp, missingRoot.HasError(), missingRoot.HasErrorOrMissing(),
		treeHasMissingNodeForParityScoring(missingRoot))
	t.Logf("clean-tool: sexp=%q hasError=%v hasErrorOrMissing=%v hasMissingNode=%v",
		cleanSexp, cleanRoot.HasError(), cleanRoot.HasErrorOrMissing(),
		treeHasMissingNodeForParityScoring(cleanRoot))

	if !treeHasMissingNodeForParityScoring(missingRoot) {
		t.Fatalf("precondition: parsing %q did not produce a MISSING node: sexp=%q hasError=%v hasErrorOrMissing=%v",
			"(a", missingSexp, missingRoot.HasError(), missingRoot.HasErrorOrMissing())
	}
	if !treeHasErrorOrMissing(missingRoot, missingSexp) {
		t.Errorf("treeHasErrorOrMissing(%q) = false, want true for tree with MISSING node (sexp=%q)",
			"(a", missingSexp)
	}
	if treeHasErrorOrMissing(cleanRoot, cleanSexp) {
		t.Errorf("treeHasErrorOrMissing(%q) = true, want false for clean tree (sexp=%q)",
			"(a)", cleanSexp)
	}

	divs := compareTreesDeep(missingRoot, lang, cleanRoot, lang, "root", 10)
	foundMissing := false
	for _, d := range divs {
		if d.Category == "missing" {
			foundMissing = true
			break
		}
	}
	if !foundMissing {
		t.Errorf("compareTreesDeep(%q vs %q): want a %q divergence, got %v (missing sexp=%q clean sexp=%q)",
			"(a", "(a)", "missing", divs, missingSexp, cleanSexp)
	}
}
