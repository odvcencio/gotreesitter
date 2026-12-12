//go:build cgo && treesitter_c_parity

package main

import (
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	cgo_harness "github.com/odvcencio/gotreesitter/cgo_harness"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/grammarreceipt"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// Locked C excludes leading padding from the root span, so on "\na" its root
// starts at byte 1. These six grammars failed the whole-input invariant only
// because it required StartByte() == 0 while Go already matched C's span.
func TestRootCoversLikeCLeadingPadding(t *testing.T) {
	t.Chdir("../..") // The locked C loader resolves paths from the harness root.
	for _, name := range []string{"bicep", "elsa", "verilog", "vhdl", "dhall", "pug"} {
		t.Run(name, func(t *testing.T) {
			entry := grammars.DetectLanguageByName(name)
			if entry == nil || entry.Language() == nil {
				t.Fatalf("grammar %s unavailable", name)
			}
			lang := entry.Language()
			cLang, err := cgo_harness.COracleLanguage(name)
			if err != nil {
				t.Fatal(err)
			}
			cParser := sitter.NewParser()
			defer cParser.Close()
			if err := cParser.SetLanguage(cLang); err != nil {
				t.Fatal(err)
			}
			parse := func(src string) (*gotreesitter.Tree, *sitter.Tree) {
				goTree, err := gotreesitter.NewParser(lang).Parse([]byte(src))
				if err != nil {
					t.Fatal(err)
				}
				cTree := cParser.Parse([]byte(src), nil)
				if cTree == nil || cTree.RootNode() == nil {
					t.Fatal("locked C parse returned no tree")
				}
				return goTree, cTree
			}

			source := "\na"
			goTree, cTree := parse(source)
			defer goTree.Release()
			defer cTree.Close()
			root, cRoot := goTree.RootNode(), cTree.RootNode()
			if cRoot.StartByte() == 0 {
				t.Fatalf("C root starts at byte 0, so this case does not exercise the leading-padding rule")
			}
			if uint(root.StartByte()) != cRoot.StartByte() || uint(root.EndByte()) != cRoot.EndByte() {
				t.Fatalf("Go root %d..%d, C root %d..%d", root.StartByte(), root.EndByte(), cRoot.StartByte(), cRoot.EndByte())
			}
			if !rootCoversLikeC(root, len(source), cRoot) {
				t.Fatalf("root %d..%d equals C's span but was rejected", root.StartByte(), root.EndByte())
			}

			// Without a C root, or when C's root starts at byte 0, the strict
			// rule applies: a root that starts after byte 0 does not cover.
			{
				if rootCoversLikeC(root, len(source), nil) {
					t.Fatal("nonzero-start root accepted without a C root")
				}
				zeroGo, zeroStart := parse("a")
				defer zeroGo.Release()
				defer zeroStart.Close()
				if zeroStart.RootNode().StartByte() == 0 && rootCoversLikeC(root, len(source), zeroStart.RootNode()) {
					t.Fatal("nonzero-start root accepted against a C root that starts at byte 0")
				}
			}
		})
	}
}

// TestD8RootCoverage checks that an ErrReuse error step compares each Go
// root with its own C counterpart: the incremental root with incremental C
// and the fresh root with fresh C, even when those C roots span different
// bytes.
func TestD8RootCoverage(t *testing.T) {
	t.Chdir("../..") // The locked C loader resolves paths from the harness root.
	entry := grammars.DetectLanguageByName("bicep")
	if entry == nil || entry.Language() == nil {
		t.Fatal("bicep grammar unavailable")
	}
	lang := entry.Language()
	cLang, err := cgo_harness.COracleLanguage("bicep")
	if err != nil {
		t.Fatal(err)
	}
	cParser := sitter.NewParser()
	defer cParser.Close()
	if err := cParser.SetLanguage(cLang); err != nil {
		t.Fatal(err)
	}
	parseC := func(src string) *sitter.Tree {
		tree := cParser.Parse([]byte(src), nil)
		if tree == nil || tree.RootNode() == nil {
			t.Fatalf("locked C parse of %q returned no tree", src)
		}
		return tree
	}
	goTreeFor := func(src string) *gotreesitter.Tree {
		tree, err := gotreesitter.NewParser(lang).Parse([]byte(src))
		if err != nil {
			t.Fatal(err)
		}
		return tree
	}

	// Fresh C for "\na" starts at byte 1; incremental C for "a" starts at 0.
	cFresh := parseC("\na")
	defer cFresh.Close()
	cInc := parseC("a")
	defer cInc.Close()
	if cFresh.RootNode().StartByte() == cInc.RootNode().StartByte() {
		t.Fatal("C roots have the same start, so this case does not exercise different spans")
	}

	incCounterpart := d8CounterpartRoot(true, cInc.RootNode(), cFresh.RootNode())
	if incCounterpart == nil || incCounterpart.StartByte() != cInc.RootNode().StartByte() || incCounterpart.EndByte() != cInc.RootNode().EndByte() {
		t.Fatal("ErrReuse step did not select the incremental C root")
	}
	cleanCounterpart := d8CounterpartRoot(false, cInc.RootNode(), cFresh.RootNode())
	if cleanCounterpart == nil || cleanCounterpart.StartByte() != cFresh.RootNode().StartByte() || cleanCounterpart.EndByte() != cFresh.RootNode().EndByte() {
		t.Fatal("clean step did not select the fresh C root")
	}

	goInc := goTreeFor("\na")
	defer goInc.Release()
	if !rootCoversLikeC(goInc.RootNode(), len("\na"), cFresh.RootNode()) {
		t.Fatal("Go root matching fresh C span was rejected against fresh C")
	}
	if rootCoversLikeC(goInc.RootNode(), len("\na"), cInc.RootNode()) {
		t.Fatal("Go root matching fresh C span was accepted against incremental C with a different span")
	}
}

// TestApplyIncrementalInvariantUsesCIncrementalRootOnErrReuse exercises the
// per-step invariant accounting extracted from incrementalGate. On an
// ErrReuse step the incremental Go root is compared with incremental C:
// the Go root spanning 1..2 passes against a C incremental root with the
// same span and fails against a C fresh root starting at byte 0, so
// selecting the fresh root instead flips the result. A permitted split
// (Go A/B, C A/B) passes; Go incremental X against C incremental B fails
// the invariant and is counted as a D8 ErrReuse failure.
func TestApplyIncrementalInvariantUsesCIncrementalRootOnErrReuse(t *testing.T) {
	t.Chdir("../..")
	entry := grammars.DetectLanguageByName("bicep")
	if entry == nil || entry.Language() == nil {
		t.Fatal("bicep grammar unavailable")
	}
	lang := entry.Language()
	cLang, err := cgo_harness.COracleLanguage("bicep")
	if err != nil {
		t.Fatal(err)
	}
	cParser := sitter.NewParser()
	defer cParser.Close()
	if err := cParser.SetLanguage(cLang); err != nil {
		t.Fatal(err)
	}
	parseGo := func(src string) *gotreesitter.Tree {
		tree, err := gotreesitter.NewParser(lang).Parse([]byte(src))
		if err != nil {
			t.Fatal(err)
		}
		return tree
	}
	parseC := func(src string) *sitter.Tree {
		tree := cParser.Parse([]byte(src), nil)
		if tree == nil || tree.RootNode() == nil {
			t.Fatalf("locked C parse of %q returned no tree", src)
		}
		return tree
	}
	incTree := parseGo("\na")
	defer incTree.Release()
	freshTree := parseGo("aa")
	defer freshTree.Release()
	cIncTree := parseC("\na")
	defer cIncTree.Close()
	cFreshTree := parseC("a")
	defer cFreshTree.Close()
	incRoot, freshRoot := incTree.RootNode(), freshTree.RootNode()
	cIncRoot, cFreshRoot := cIncTree.RootNode(), cFreshTree.RootNode()
	if incRoot.StartByte() == 0 || uint(incRoot.StartByte()) != cIncRoot.StartByte() || uint(incRoot.EndByte()) != cIncRoot.EndByte() {
		t.Fatalf("Go incremental root %d..%d does not match C incremental root %d..%d", incRoot.StartByte(), incRoot.EndByte(), cIncRoot.StartByte(), cIncRoot.EndByte())
	}
	if cFreshRoot.StartByte() != 0 {
		t.Fatalf("C fresh root starts at %d, want 0 so the fresh root cannot excuse the incremental root", cFreshRoot.StartByte())
	}
	if freshRoot.StartByte() != 0 || freshRoot.EndByte() < 2 {
		t.Fatalf("Go fresh root %d..%d does not strictly cover a 2-byte input", freshRoot.StartByte(), freshRoot.EndByte())
	}

	apply := func(verdictDigestCase string) (grammarreceipt.StepResult, grammarreceipt.InvariantResult, bool) {
		var verdict = d8Verdict(true, true, "A", "B", "A", "B", true)
		goIncEqualsFresh := false
		incDigest, freshDigest, cIncDigest := "A", "B", "A"
		if verdictDigestCase == "mismatch" {
			verdict = d8Verdict(true, true, "X", "B", "B", "B", true)
			incDigest, cIncDigest = "X", "B"
		}
		step := grammarreceipt.StepResult{Step: 1, Site: "bicep:site-00", GoIncrementalEqualsFresh: goIncEqualsFresh}
		invariant := grammarreceipt.InvariantResult{}
		applyIncrementalInvariant(&step, &invariant, incrementalInvariantInput{
			verdict:            verdict,
			sourceLen:          2,
			incDigest:          incDigest,
			freshDigest:        freshDigest,
			cIncrementalDigest: cIncDigest,
			incrementalRoot:    incRoot,
			incrementalTree:    incTree,
			freshRoot:          freshRoot,
			freshTree:          freshTree,
			cIncrementalRoot:   cIncRoot,
			cFreshRoot:         cFreshRoot,
		})
		finishIncrementalStep(&step, verdict)
		return step, invariant, verdict.Pass
	}

	step, invariant, verdictPass := apply("permitted")
	if !verdictPass || step.D8Comparison != "err_reuse" || !step.InvariantPass || !step.Pass {
		t.Fatalf("permitted ErrReuse split must pass: verdictPass=%v step=%+v", verdictPass, step)
	}
	if invariant.StepsPassed != 1 || invariant.D8ErrReuseFailures != 0 || invariant.RootCoverageFailures != 0 || len(invariant.Failures) != 0 {
		t.Fatalf("permitted ErrReuse split invariant = %+v, want one passed step and no failures", invariant)
	}

	step, invariant, verdictPass = apply("mismatch")
	if verdictPass {
		t.Fatal("Go incremental X against C incremental B must fail D8")
	}
	if step.InvariantPass || step.Pass {
		t.Fatalf("ErrReuse D8 failure must fail the invariant: step=%+v", step)
	}
	if invariant.StepsPassed != 0 || invariant.D8ErrReuseFailures != 1 || invariant.RootCoverageFailures != 0 {
		t.Fatalf("ErrReuse mismatch invariant = %+v, want one D8 ErrReuse failure", invariant)
	}
	if len(invariant.Failures) != 1 || invariant.Failures[0].Category != "d8-err-reuse-mismatch" {
		t.Fatalf("ErrReuse mismatch failures = %+v, want one d8-err-reuse-mismatch", invariant.Failures)
	}
}
