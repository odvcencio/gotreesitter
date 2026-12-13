//go:build cgo && treesitter_c_parity

package main

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	cgo_harness "github.com/odvcencio/gotreesitter/cgo_harness"
	"github.com/odvcencio/gotreesitter/cgo_harness/internal/editsession"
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
		incDigest, freshDigest, cIncDigest, cFreshDigest := "A", "B", "A", "B"
		if verdictDigestCase == "mismatch" {
			verdict = d8Verdict(true, true, "X", "B", "B", "B", true)
			incDigest, cIncDigest = "X", "B"
		}
		if verdictDigestCase == "fresh-only" {
			// FU-071: only the fresh side fails (Go fresh X vs C fresh B).
			verdict = d8Verdict(true, true, "A", "X", "A", "B", true)
			incDigest, freshDigest, cIncDigest, cFreshDigest = "A", "X", "A", "B"
		}
		step := grammarreceipt.StepResult{Step: 1, Site: "bicep:site-00", GoIncrementalEqualsFresh: goIncEqualsFresh}
		invariant := grammarreceipt.InvariantResult{}
		applyIncrementalInvariant(&step, &invariant, incrementalInvariantInput{
			verdict:            verdict,
			sourceLen:          2,
			incDigest:          incDigest,
			freshDigest:        freshDigest,
			cIncrementalDigest: cIncDigest,
			cFreshDigest:       cFreshDigest,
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

	// FU-071: a fresh-only ErrReuse failure records the failed comparison
	// and the fresh digest pair, not the incremental pair.
	step, invariant, verdictPass = apply("fresh-only")
	if verdictPass {
		t.Fatal("fresh-only ErrReuse failure must fail D8")
	}
	if len(invariant.Failures) != 1 || invariant.Failures[0].Category != "d8-err-reuse-mismatch" {
		t.Fatalf("fresh-only failures = %+v, want one d8-err-reuse-mismatch", invariant.Failures)
	}
	failure := invariant.Failures[0]
	if !strings.Contains(failure.Error, "go_fresh_equals_c_fresh") {
		t.Fatalf("fresh-only failure Error = %q, want containing go_fresh_equals_c_fresh", failure.Error)
	}
	if failure.GoValue != "X" || failure.CValue != "B" {
		t.Fatalf("fresh-only failure Go/C = %q/%q, want X/B", failure.GoValue, failure.CValue)
	}
}

// FU-073: the per-step helper used by incrementalGate decides every
// field from the raw results it is handed: ErrReuse from the language
// certificate, each root and has-error flag from its own tree, and each
// digest and availability from its own digest error. Distinct sentinel
// digests and errors make a swapped slot observable; distinct bicep
// roots with distinct error states make swapped roots or flags
// observable by identity and value.
func TestBuildD8StepInputsLandsFieldsInSlots(t *testing.T) {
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
	freshTree := parseGo("param x string")
	defer freshTree.Release()
	cIncTree := parseC("param x string")
	defer cIncTree.Close()
	cFreshTree := parseC("a")
	defer cFreshTree.Close()
	incRoot, freshRoot := incTree.RootNode(), freshTree.RootNode()
	cIncRoot, cFreshRoot := cIncTree.RootNode(), cFreshTree.RootNode()
	if incRoot == freshRoot || cIncRoot == cFreshRoot {
		t.Fatal("sentinel roots are not distinct")
	}
	if !incRoot.HasError() || freshRoot.HasError() || cIncRoot.HasError() || !cFreshRoot.HasError() {
		t.Fatalf("sentinel roots HasError = goInc=%v goFresh=%v cInc=%v cFresh=%v, want true/false/false/true",
			incRoot.HasError(), freshRoot.HasError(), cIncRoot.HasError(), cFreshRoot.HasError())
	}
	if !errReuseCertified(lang) {
		t.Fatal("precondition: bicep is not ErrReuse-certified, so the ErrReuse slot cannot be pinned to true")
	}

	errInc := errors.New("inc sentinel")
	errCFresh := errors.New("c fresh sentinel")
	d8in, inv := buildD8StepInputs(d8StepConstruction{
		lang:               lang,
		oldHasError:        false,
		incDigest:          "go-inc-sentinel",
		freshDigest:        "go-fresh-sentinel",
		cIncrementalDigest: "c-inc-sentinel",
		cFreshDigest:       "c-fresh-sentinel",
		incDigestErr:       errInc,
		cFreshErr:          errCFresh,
		sourceLen:          99,
		incrementalTree:    incTree,
		freshTree:          freshTree,
		cIncrementalTree:   cIncTree,
		cFreshTree:         cFreshTree,
	})

	if !d8in.ErrReuse || d8in.OldTreeHasError {
		t.Fatalf("ErrReuse/OldTreeHasError = %v/%v, want true/false", d8in.ErrReuse, d8in.OldTreeHasError)
	}
	if !d8in.GoIncrementalHasError || d8in.GoFreshHasError || d8in.CIncrementalHasError || !d8in.CFreshHasError {
		t.Fatalf("has-error flags = goInc=%v goFresh=%v cInc=%v cFresh=%v, want true/false/false/true",
			d8in.GoIncrementalHasError, d8in.GoFreshHasError, d8in.CIncrementalHasError, d8in.CFreshHasError)
	}
	if d8in.GoIncrementalDigest != "go-inc-sentinel" || d8in.GoFreshDigest != "go-fresh-sentinel" ||
		d8in.CIncrementalDigest != "c-inc-sentinel" || d8in.CFreshDigest != "c-fresh-sentinel" {
		t.Fatalf("digests landed in wrong slots: %+v", d8in)
	}
	if d8in.GoIncrementalAvailable || !d8in.GoFreshAvailable || !d8in.CIncrementalAvailable || d8in.CFreshAvailable {
		t.Fatalf("availability = goInc=%v goFresh=%v cInc=%v cFresh=%v, want false/true/true/false",
			d8in.GoIncrementalAvailable, d8in.GoFreshAvailable, d8in.CIncrementalAvailable, d8in.CFreshAvailable)
	}

	if inv.incDigest != "go-inc-sentinel" || inv.freshDigest != "go-fresh-sentinel" ||
		inv.cIncrementalDigest != "c-inc-sentinel" || inv.cFreshDigest != "c-fresh-sentinel" {
		t.Fatalf("invariant digests landed in wrong slots: %+v", inv)
	}
	if inv.incDigestErr != errInc || inv.freshDigestErr != nil {
		t.Fatalf("invariant digest errors = %v/%v, want inc sentinel/nil", inv.incDigestErr, inv.freshDigestErr)
	}
	if inv.sourceLen != 99 {
		t.Fatalf("sourceLen = %d, want 99", inv.sourceLen)
	}
	// RootNode returns a fresh wrapper on each call, so roots are
	// compared by span (the sentinel span pairs are distinct);
	// trees are compared by identity.
	if inv.incrementalTree != incTree || inv.freshTree != freshTree {
		t.Fatal("trees landed in wrong slots")
	}
	if inv.incrementalRoot.StartByte() != incRoot.StartByte() || inv.incrementalRoot.EndByte() != incRoot.EndByte() ||
		inv.freshRoot.StartByte() != freshRoot.StartByte() || inv.freshRoot.EndByte() != freshRoot.EndByte() ||
		inv.cIncrementalRoot.StartByte() != cIncRoot.StartByte() || inv.cIncrementalRoot.EndByte() != cIncRoot.EndByte() ||
		inv.cFreshRoot.StartByte() != cFreshRoot.StartByte() || inv.cFreshRoot.EndByte() != cFreshRoot.EndByte() {
		t.Fatal("roots landed in wrong slots (cIncrementalRoot vs cFreshRoot swapped?)")
	}
	if want := editsession.DecideD8(d8in); !reflect.DeepEqual(inv.verdict, want) {
		t.Fatalf("verdict in invariant input = %+v, want DecideD8(d8in) = %+v", inv.verdict, want)
	}
}

// TestIncrementalGateInjectedCIncrementalTreeDrivesD8Verdict runs
// incrementalGate end to end on a tiny bicep session with the C
// incremental parse injected to return a long clean tree (A) while
// C fresh parses the step source "xa" (B, an error tree): the
// ErrReuse verdict must fail the incremental comparisons against A,
// and the invariant failure must name them. Swapping
// cIncrementalTree for cFreshTree at the buildD8StepInputs call
// site, or swapping the C digest slots there, changes the
// failed-comparison list asserted below.
func TestIncrementalGateInjectedCIncrementalTreeDrivesD8Verdict(t *testing.T) {
	t.Chdir("../..")
	entry := grammars.DetectLanguageByName("bicep")
	if entry == nil || entry.Language() == nil {
		t.Fatal("bicep grammar unavailable")
	}
	lang := entry.Language()
	if !errReuseCertified(lang) {
		t.Fatal("precondition: bicep is not ErrReuse-certified")
	}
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
	aSource := strings.Repeat("param x string\n", 20)
	cTreeA := parseC(aSource)
	defer cTreeA.Close()
	digestA, err := cgo_harness.COracleDeepDigest(cTreeA)
	if err != nil {
		t.Fatal(err)
	}
	if cTreeA.RootNode().HasError() {
		t.Fatal("precondition: C tree A must be clean")
	}
	cTreeB := parseC("xa")
	defer cTreeB.Close()
	digestB, err := cgo_harness.COracleDeepDigest(cTreeB)
	if err != nil {
		t.Fatal(err)
	}
	if !cTreeB.RootNode().HasError() {
		t.Fatal("precondition: C tree B (xa) must have an error")
	}
	if digestA == digestB {
		t.Fatal("precondition: C digests A and B must differ")
	}
	goFreshB, err := gotreesitter.NewParser(lang).Parse([]byte("xa"))
	if err != nil || goFreshB == nil {
		t.Fatalf("Go fresh parse of xa: %v", err)
	}
	goDigestB, err := goDigest(goFreshB, lang)
	goFreshB.Release()
	if err != nil {
		t.Fatal(err)
	}
	if goDigestB != digestB {
		t.Fatalf("precondition: Go fresh xa digest %q != C fresh %q", goDigestB, digestB)
	}
	origCIncrementalParse := cIncrementalParse
	defer func() { cIncrementalParse = origCIncrementalParse }()
	calls := 0
	cIncrementalParse = func(cParser *sitter.Parser, source []byte, oldTree *sitter.Tree) *sitter.Tree {
		calls++
		return cParser.Parse([]byte(aSource), nil)
	}
	files := []selectedFile{{identity: cgo_harness.ForestCorpusManifestFile{Path: "bicep/main.bicep"}, source: []byte("a")}}
	result, invariant := incrementalGate(*entry, lang, files, newGoParser(lang), cParser)
	if calls == 0 {
		t.Fatal("injected C incremental parse was not consulted by incrementalGate")
	}
	if len(result.Steps) == 0 {
		t.Fatalf("incrementalGate produced no steps: %+v", result)
	}
	step := result.Steps[0]
	if step.Step != 1 || step.D8Comparison != "err_reuse" || step.D8Pass {
		t.Fatalf("step1 = %+v, want an err_reuse D8 failure", step)
	}
	if !step.GoIncrementalEqualsFresh || step.GoIncrementalSHA256 != digestB {
		t.Fatalf("step1 Go incremental = %q equalsFresh=%v, want the fresh B digest %q (precondition for this witness)", step.GoIncrementalSHA256, step.GoIncrementalEqualsFresh, digestB)
	}
	if step.CIncrementalSHA256 != digestA || step.CFreshSHA256 != digestB || step.CIncrementalEqualsFresh {
		t.Fatalf("step1 C digests inc=%q fresh=%q incEqualsFresh=%v, want injected A %q and fresh B %q unequal", step.CIncrementalSHA256, step.CFreshSHA256, step.CIncrementalEqualsFresh, digestA, digestB)
	}
	if step.LockedCIncrementalParity || !step.LockedCParity || !step.FreshLockedCParity {
		t.Fatalf("step1 locked parities inc=%v fresh=%v freshC=%v, want false/true/true", step.LockedCIncrementalParity, step.LockedCParity, step.FreshLockedCParity)
	}
	if step.CIncrementalFailure == nil || step.CIncrementalFailure.GoValue != digestA || step.CIncrementalFailure.CValue != digestB {
		t.Fatalf("step1 CIncrementalFailure = %+v, want Go/C = injected A/fresh B", step.CIncrementalFailure)
	}
	failureIdx := -1
	for i := range invariant.Failures {
		if invariant.Failures[i].Category == "d8-err-reuse-mismatch" && invariant.Failures[i].Path == step.Site {
			failureIdx = i
			break
		}
	}
	if failureIdx < 0 {
		t.Fatalf("invariant failures = %+v, want a d8-err-reuse-mismatch for %q", invariant.Failures, step.Site)
	}
	failure := invariant.Failures[failureIdx]
	if failure.Error != "go_incremental_equals_c_incremental,go_incremental_error_agrees_c_incremental" {
		t.Fatalf("step1 invariant failure Error = %q, want the injected-A incremental comparisons", failure.Error)
	}
	if failure.GoValue != digestB || failure.CValue != digestA {
		t.Fatalf("step1 invariant failure Go/C = %q/%q, want Go fresh B %q / C incremental A %q", failure.GoValue, failure.CValue, digestB, digestA)
	}
}
