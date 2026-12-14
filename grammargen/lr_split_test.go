package grammargen

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func TestSplitKernelLookaheadsForTransitionUsesRetainedFollowSet(t *testing.T) {
	follow := newBitset(8)
	follow.add(3)
	ctx := &lrContext{
		tokenCount: 2,
		lalrFollowByTransition: map[[2]int]bitset{
			{7, 4}: follow,
		},
	}

	got := ctx.splitKernelLookaheadsForTransition(7, 4, newBitset(8))
	if !got.contains(3) || got.count() != 1 {
		t.Fatalf("splitKernelLookaheadsForTransition() = %v, want retained follow lookahead 3", got.words)
	}

	got.add(5)
	stored := ctx.lalrFollowByTransition[[2]int{7, 4}]
	if stored.contains(5) {
		t.Fatal("splitKernelLookaheadsForTransition() should clone retained follow sets")
	}
}

func TestSplitKernelLookaheadsForTransitionKeepsInheritedLookaheads(t *testing.T) {
	inherited := newBitset(8)
	inherited.add(1)
	follow := newBitset(8)
	follow.add(3)
	ctx := &lrContext{
		tokenCount: 2,
		lalrFollowByTransition: map[[2]int]bitset{
			{7, 4}: follow,
		},
	}

	got := ctx.splitKernelLookaheadsForTransition(7, 4, inherited)
	if !got.contains(1) || got.count() != 1 {
		t.Fatalf("splitKernelLookaheadsForTransition() = %v, want inherited lookahead 1", got.words)
	}
}

// buildClassicLALRConflictGrammar is the canonical LR(1)-but-not-LALR(1)
// grammar: after "c" the merged state must reduce A on one following
// terminal and B on the other, and which is which depends on whether the
// preceding terminal was "a" or "b". The filler rule adds enough distinct
// alternatives to select the LALR (>400 productions) builder, which is the
// path that merges the two contexts.
func buildClassicLALRConflictGrammar(name string) *Grammar {
	g := NewGrammar(name)
	g.Define("start", Choice(
		Seq(Str("a"), Sym("A"), Str("d")),
		Seq(Str("b"), Sym("A"), Str("e")),
		Seq(Str("a"), Sym("B"), Str("e")),
		Seq(Str("b"), Sym("B"), Str("d")),
		Sym("filler_rule"),
	))
	g.Define("A", Seq(Str("c")))
	g.Define("B", Seq(Str("c")))
	filler := make([]*Rule, 401)
	for i := range filler {
		filler[i] = Str(fmt.Sprintf("z%d", i))
	}
	g.Define("filler_rule", Choice(filler...))
	g.SetConflicts([]string{"A", "B"})
	return g
}

func buildDisjointShiftGrammar(name string) *Grammar {
	g := NewGrammar(name)
	g.Define("start", Choice(Sym("a_rule"), Sym("b_rule")))
	g.Define("a_rule", Seq(Str("a"), Str("b"), Str("c"), Str("d")))
	g.Define("b_rule", Seq(Str("a"), Str("b"), Str("c"), Str("e")))
	return g
}

func countGLRConflictDiags(diags []ConflictDiag) int {
	n := 0
	for _, d := range diags {
		if d.Resolution == "GLR (multiple actions kept)" {
			n++
		}
	}
	return n
}

func splitTestIncomingEdges(ctx *lrContext, stateIdx int) int {
	n := 0
	for _, syms := range ctx.transitions {
		for _, edge := range syms {
			if int(edge.target) == stateIdx {
				n++
			}
		}
	}
	return n
}

func assertLanguageParsesClean(t *testing.T, lang *gotreesitter.Language, inputs []string) {
	t.Helper()
	if lang == nil {
		t.Fatal("nil Language")
	}
	for _, input := range inputs {
		tree, err := gotreesitter.NewParser(lang).Parse([]byte(input))
		if err != nil {
			t.Fatalf("Parse(%q) error: %v", input, err)
		}
		root := tree.RootNode()
		if root == nil {
			t.Fatalf("Parse(%q) = nil root", input)
		}
		sexpr := root.SExpr(lang)
		if strings.Contains(sexpr, "ERROR") || root.HasErrorOrMissing() {
			t.Errorf("Parse(%q) = %s, want clean parse", input, sexpr)
		}
	}
}

func TestLocalLR1Rebuild(t *testing.T) {
	g := buildClassicLALRConflictGrammar("split_test")

	ng, err := Normalize(g)
	if err != nil {
		t.Fatal(err)
	}
	if len(ng.Productions) <= 400 {
		t.Fatalf("normalized production count = %d, want > 400 to select LALR path", len(ng.Productions))
	}

	tables, ctx, err := buildLRTablesWithProvenance(ng)
	if err != nil {
		t.Fatal(err)
	}
	prov := ctx.provenance
	if prov == nil {
		t.Fatal("buildLRTablesWithProvenance returned nil provenance")
	}
	statesBefore := tables.StateCount

	diags, _, err := resolveConflictsWithDiag(context.Background(), tables, ng, prov)
	if err != nil {
		t.Fatal(err)
	}
	glrBefore := countGLRConflictDiags(diags)
	if glrBefore == 0 {
		t.Fatalf("GLR conflicts before split = 0, want the merged A/B conflict; conflicts=%d", len(diags))
	}

	oracle := newSplitOracle(diags, prov, tables, ng)
	candidates := oracle.candidates()
	t.Logf("states=%d, conflicts=%d, glr=%d, candidates=%d", tables.StateCount, len(diags), glrBefore, len(candidates))
	if len(candidates) == 0 {
		t.Fatal("no split candidates for genuine LR(1)-not-LALR grammar, want the merged A/B state nominated")
	}
	cand := candidates[0]
	if !prov.isMerged(cand.stateIdx) {
		t.Fatalf("candidate state %d is not a merged LALR state (origins=%v)", cand.stateIdx, prov.origins(cand.stateIdx))
	}
	if len(prov.origins(cand.stateIdx)) == 0 {
		t.Fatalf("candidate state %d origins = %v, want recorded LALR merge provenance", cand.stateIdx, prov.origins(cand.stateIdx))
	}
	preds := splitTestIncomingEdges(ctx, cand.stateIdx)
	if preds < 2 {
		t.Fatalf("candidate state %d incoming predecessors = %d, want at least 2 (via \"a\" and \"b\")", cand.stateIdx, preds)
	}
	origRowSig := splitActionSignature(tables.ActionTable[cand.stateIdx][cand.lookaheadSym])

	splitCount, err := localLR1Rebuild(tables, ng, ctx, candidates, 100)
	if err != nil {
		t.Fatalf("localLR1Rebuild failed: %v", err)
	}
	if splitCount <= 0 {
		t.Fatal("localLR1Rebuild split 0 states, want a positive split for the merged A/B state")
	}
	if tables.StateCount <= statesBefore {
		t.Fatalf("StateCount = %d, want > %d after splitting", tables.StateCount, statesBefore)
	}
	newRowSig := splitActionSignature(tables.ActionTable[cand.stateIdx][cand.lookaheadSym])
	if newRowSig == origRowSig {
		// The original row must change to one partition; if it kept the
		// merged signature, the split did not rewrite the candidate row.
		t.Fatalf("candidate state %d row for lookahead %d unchanged after split (%q)", cand.stateIdx, cand.lookaheadSym, origRowSig)
	}

	diagsAfter, _, err := resolveConflictsWithDiag(context.Background(), tables, ng, prov)
	if err != nil {
		t.Fatal(err)
	}
	glrAfter := countGLRConflictDiags(diagsAfter)
	t.Logf("GLR conflicts: before=%d, after=%d", glrBefore, glrAfter)
	if glrAfter >= glrBefore {
		t.Fatalf("GLR conflicts after split = %d, want < %d (the intended merged conflict resolved)", glrAfter, glrBefore)
	}

	// Equivalent valid sentences through both splitter settings.
	valid := []string{"acd", "ace", "bcd", "bce"}
	for _, enable := range []bool{false, true} {
		gg := buildClassicLALRConflictGrammar("split_test_lang")
		gg.EnableLRSplitting = enable
		lang, err := GenerateLanguage(gg)
		if err != nil {
			t.Fatalf("GenerateLanguage(EnableLRSplitting=%v): %v", enable, err)
		}
		assertLanguageParsesClean(t, lang, valid)
	}

	// Negative control: disjoint shifts are not a conflict at all, so the
	// oracle must nominate nothing.
	neg := buildDisjointShiftGrammar("split_negative")
	ngNeg, err := Normalize(neg)
	if err != nil {
		t.Fatal(err)
	}
	tablesNeg, ctxNeg, err := buildLRTablesWithProvenance(ngNeg)
	if err != nil {
		t.Fatal(err)
	}
	diagsNeg, _, err := resolveConflictsWithDiag(context.Background(), tablesNeg, ngNeg, ctxNeg.provenance)
	if err != nil {
		t.Fatal(err)
	}
	if negCandidates := newSplitOracle(diagsNeg, ctxNeg.provenance, tablesNeg, ngNeg).candidates(); len(negCandidates) != 0 {
		t.Fatalf("disjoint-shift negative control candidates = %d (%v), want 0", len(negCandidates), negCandidates)
	}
}

func TestGenerateWithReportSplitting(t *testing.T) {
	valid := []string{"acd", "ace", "bcd", "bce"}

	gEnabled := buildClassicLALRConflictGrammar("split_gen_test")
	gEnabled.EnableLRSplitting = true
	report, err := GenerateWithReport(gEnabled)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("states=%d, conflicts=%d, candidates=%d, splitResult=%v",
		report.StateCount, len(report.Conflicts),
		len(report.SplitCandidates), report.SplitResult)
	// After a successful split the report recomputes candidates from the
	// post-split diagnostics, so the enabled run proves discovery through
	// SplitResult.CandidatesFound; the disabled control below asserts the
	// candidate list itself.
	if report.SplitResult == nil {
		t.Fatal("enabled report SplitResult = nil, want a populated split report")
	}
	sr := report.SplitResult
	if sr.Error != nil {
		t.Fatalf("enabled SplitResult.Error = %v, want nil (no rollback/error)", sr.Error)
	}
	if sr.CandidatesFound == 0 {
		t.Errorf("SplitResult.CandidatesFound = 0, want > 0")
	}
	if sr.StatesSplit <= 0 {
		t.Errorf("SplitResult.StatesSplit = %d, want > 0", sr.StatesSplit)
	}
	if sr.NewStatesAdded <= 0 {
		t.Errorf("SplitResult.NewStatesAdded = %d, want > 0", sr.NewStatesAdded)
	}
	if sr.GLRAfter >= sr.GLRBefore {
		t.Errorf("SplitResult GLR %d->%d, want a strict comparable improvement", sr.GLRBefore, sr.GLRAfter)
	}
	assertLanguageParsesClean(t, report.Language, valid)

	// Disabled control: no committed split, same sentences still parse.
	gDisabled := buildClassicLALRConflictGrammar("split_gen_test_disabled")
	gDisabled.EnableLRSplitting = false
	reportOff, err := GenerateWithReport(gDisabled)
	if err != nil {
		t.Fatal(err)
	}
	if reportOff.SplitResult != nil && (reportOff.SplitResult.StatesSplit != 0 || reportOff.SplitResult.NewStatesAdded != 0) {
		t.Fatalf("disabled SplitResult = %v, want no committed split", reportOff.SplitResult)
	}
	if len(reportOff.SplitCandidates) == 0 {
		t.Fatal("disabled report SplitCandidates = 0, want the merged A/B candidate discovered")
	}
	assertLanguageParsesClean(t, reportOff.Language, valid)

	// Negative public-report control: disjoint shifts nominate nothing.
	gNeg := buildDisjointShiftGrammar("split_gen_test_negative")
	gNeg.EnableLRSplitting = true
	reportNeg, err := GenerateWithReport(gNeg)
	if err != nil {
		t.Fatal(err)
	}
	if len(reportNeg.SplitCandidates) != 0 {
		t.Fatalf("negative control SplitCandidates = %d, want 0", len(reportNeg.SplitCandidates))
	}
	if reportNeg.SplitResult != nil && reportNeg.SplitResult.StatesSplit != 0 {
		t.Fatalf("negative control StatesSplit = %d, want 0", reportNeg.SplitResult.StatesSplit)
	}
}

func buildManyPredecessorGrammar(name string, n int) *Grammar {
	g := NewGrammar(name)
	alts := make([]*Rule, 0, 2*n+1)
	for i := 0; i < n; i++ {
		prefix := Str(fmt.Sprintf("p%02d", i))
		alts = append(alts,
			Seq(prefix, Sym("A"), Str(fmt.Sprintf("x%02d", i))),
			Seq(Str(fmt.Sprintf("p%02d", i)), Sym("B"), Str(fmt.Sprintf("x%02d", (i+1)%n))),
		)
	}
	alts = append(alts, Sym("filler_rule"))
	g.Define("start", Choice(alts...))
	g.Define("A", Seq(Str("c")))
	g.Define("B", Seq(Str("c")))
	filler := make([]*Rule, 401)
	for i := range filler {
		filler[i] = Str(fmt.Sprintf("z%03d", i))
	}
	g.Define("filler_rule", Choice(filler...))
	g.SetConflicts([]string{"A", "B"})
	return g
}

func splitTestTableSignature(tables *LRTables) map[int]string {
	out := make(map[int]string, len(tables.ActionTable))
	for state, row := range tables.ActionTable {
		syms := make([]int, 0, len(row))
		for sym := range row {
			syms = append(syms, sym)
		}
		for i := 0; i < len(syms); i++ {
			for j := i + 1; j < len(syms); j++ {
				if syms[j] < syms[i] {
					syms[i], syms[j] = syms[j], syms[i]
				}
			}
		}
		var b strings.Builder
		for _, sym := range syms {
			fmt.Fprintf(&b, "%d=%s;", sym, splitActionSignature(row[sym]))
		}
		out[state] = b.String()
	}
	return out
}

func TestLocalLR1RebuildPreservesAllPredecessors(t *testing.T) {
	for _, n := range []int{10, 11, 12} {
		n := n
		t.Run(fmt.Sprintf("n=%d", n), func(t *testing.T) {
			g := buildManyPredecessorGrammar("many_pred_test", n)
			ng, err := Normalize(g)
			if err != nil {
				t.Fatal(err)
			}
			if len(ng.Productions) <= 400 {
				t.Fatalf("normalized production count = %d, want > 400 for LALR path", len(ng.Productions))
			}
			tables, ctx, err := buildLRTablesWithProvenance(ng)
			if err != nil {
				t.Fatal(err)
			}
			if len(ctx.lalrLookbacks) == 0 {
				t.Fatal("LALR lookbacks not retained, want retained lookback data for splitting")
			}
			prov := ctx.provenance
			statesBefore := tables.StateCount
			sigBefore := splitTestTableSignature(tables)

			diags, _, err := resolveConflictsWithDiag(context.Background(), tables, ng, prov)
			if err != nil {
				t.Fatal(err)
			}
			glrBefore := countGLRConflictDiags(diags)
			if glrBefore == 0 {
				t.Fatalf("GLR conflicts before split = 0, want merged A/B conflicts (conflicts=%d)", len(diags))
			}
			candidates := newSplitOracle(diags, prov, tables, ng).candidates()
			if len(candidates) == 0 {
				t.Fatal("split oracle nominated no candidate for merged A/B state")
			}
			// Find the candidate whose merged state has exactly n incoming edges.
			var cand *splitCandidate
			for i := range candidates {
				if got := splitTestIncomingEdges(ctx, candidates[i].stateIdx); got == n {
					cand = &candidates[i]
					break
				}
			}
			if cand == nil {
				t.Fatalf("no candidate with %d incoming predecessors among %v", n, candidates)
			}
			if !prov.isMerged(cand.stateIdx) {
				t.Fatalf("candidate state %d is not LALR-merged", cand.stateIdx)
			}

			splitCount, err := localLR1Rebuild(tables, ng, ctx, candidates, 1000)
			if err != nil {
				t.Fatalf("localLR1Rebuild: %v", err)
			}
			if n > 10 {
				if splitCount != 0 {
					t.Fatalf("oversized candidate (n=%d) splitCount = %d, want 0 (whole candidate skipped)", n, splitCount)
				}
				if tables.StateCount != statesBefore {
					t.Fatalf("oversized candidate StateCount = %d, want unchanged %d", tables.StateCount, statesBefore)
				}
				sigAfter := splitTestTableSignature(tables)
				for state, want := range sigBefore {
					if sigAfter[state] != want {
						t.Fatalf("oversized candidate changed state %d row: before %q after %q", state, want, sigAfter[state])
					}
				}
				if len(sigAfter) != len(sigBefore) {
					t.Fatalf("oversized candidate action states = %d, want unchanged %d", len(sigAfter), len(sigBefore))
				}
			} else {
				if splitCount <= 0 {
					t.Fatal("n=10 candidate splitCount = 0, want complete partitioning within budget")
				}
				if tables.StateCount <= statesBefore {
					t.Fatalf("n=10 StateCount = %d, want > %d after complete partitioning", tables.StateCount, statesBefore)
				}
			}

			// All valid combinations parse with splitting enabled and disabled;
			// an invalid suffix for each prefix must not parse cleanly.
			valid := make([]string, 0, 2*n)
			invalid := make([]string, 0, n)
			for i := 0; i < n; i++ {
				valid = append(valid,
					fmt.Sprintf("p%02dcx%02d", i, i),
					fmt.Sprintf("p%02dcx%02d", i, (i+1)%n),
				)
				invalid = append(invalid, fmt.Sprintf("p%02dcx%02d", i, (i+2)%n))
			}
			for _, enable := range []bool{false, true} {
				gg := buildManyPredecessorGrammar("many_pred_test_lang", n)
				gg.EnableLRSplitting = enable
				// Give the direct-table split above no influence: languages are
				// regenerated from scratch for each splitter setting.
				lang, err := GenerateLanguage(gg)
				if err != nil {
					t.Fatalf("GenerateLanguage(n=%d, enable=%v): %v", n, enable, err)
				}
				assertLanguageParsesClean(t, lang, valid)
				for _, input := range invalid {
					tree, err := gotreesitter.NewParser(lang).Parse([]byte(input))
					if err != nil {
						continue // a parse error is also a rejection
					}
					root := tree.RootNode()
					if root != nil && !root.HasErrorOrMissing() && !strings.Contains(root.SExpr(lang), "ERROR") {
						t.Errorf("n=%d enable=%v: invalid input %q parsed cleanly as %s", n, enable, input, root.SExpr(lang))
					}
				}
			}
		})
	}
}

func buildSplitRollbackGrammar(name string) *Grammar {
	// Many-predecessor A/B core (n=11, so the split candidate is rejected
	// whole by the predecessor cap) plus a precedence expression rule that
	// contributes deterministic shift/reduce conflicts.
	const n = 11
	g := NewGrammar(name)
	alts := make([]*Rule, 0, 2*n+3)
	for i := 0; i < n; i++ {
		alts = append(alts,
			Seq(Str(fmt.Sprintf("p%02d", i)), Sym("A"), Str(fmt.Sprintf("x%02d", i))),
			Seq(Str(fmt.Sprintf("p%02d", i)), Sym("B"), Str(fmt.Sprintf("x%02d", (i+1)%n))),
		)
	}
	alts = append(alts, Sym("filler_rule"), Sym("det_expr"))
	g.Define("start", Choice(alts...))
	g.Define("A", Seq(Str("c")))
	g.Define("B", Seq(Str("c")))
	g.Define("det_expr", Choice(
		PrecLeft(1, Seq(Sym("det_expr"), Str("+"), Sym("det_expr"))),
		PrecLeft(2, Seq(Sym("det_expr"), Str("*"), Sym("det_expr"))),
		Str("n"),
	))
	filler := make([]*Rule, 401)
	for i := range filler {
		filler[i] = Str(fmt.Sprintf("z%03d", i))
	}
	g.Define("filler_rule", Choice(filler...))
	g.SetConflicts([]string{"A", "B"})
	return g
}

func TestSplitRollbackUsesComparableConflictCounts(t *testing.T) {
	// Fixture precondition, checked directly on the tables: at least two
	// deterministic conflicts and at least one retained GLR conflict.
	ng, err := Normalize(buildSplitRollbackGrammar("split_rollback_fixture"))
	if err != nil {
		t.Fatal(err)
	}
	tables, ctx, err := buildLRTablesWithProvenance(ng)
	if err != nil {
		t.Fatal(err)
	}
	diags, _, err := resolveConflictsWithDiag(context.Background(), tables, ng, ctx.provenance)
	if err != nil {
		t.Fatal(err)
	}
	detBefore := 0
	for _, d := range diags {
		if d.Resolution != "GLR (multiple actions kept)" {
			detBefore++
		}
	}
	glrBeforeDirect := countGLRConflictDiags(diags)
	t.Logf("fixture conflicts=%d deterministic=%d glr=%d candidates=%d", len(diags), detBefore, glrBeforeDirect,
		len(newSplitOracle(diags, ctx.provenance, tables, ng).candidates()))
	if detBefore < 2 {
		t.Fatalf("fixture deterministic conflicts = %d, want >= 2", detBefore)
	}
	if glrBeforeDirect == 0 {
		t.Fatal("fixture GLR conflicts = 0, want >= 1 retained GLR conflict")
	}

	// The rebuild is rejected (oversized predecessor candidate), so the
	// split must roll back instead of reporting the drop in total diag
	// count caused by the first resolver pass consuming deterministic rows.
	g := buildSplitRollbackGrammar("split_rollback_test")
	g.EnableLRSplitting = true
	report, err := GenerateWithReport(g)
	if err != nil {
		t.Fatal(err)
	}
	if report.SplitResult == nil {
		t.Fatal("SplitResult = nil, want a rollback split report")
	}
	sr := report.SplitResult
	t.Logf("splitResult=%v", sr)
	if sr.StatesSplit != 0 {
		t.Errorf("StatesSplit = %d, want 0 committed splits on rollback", sr.StatesSplit)
	}
	if sr.NewStatesAdded != 0 {
		t.Errorf("NewStatesAdded = %d, want 0 on rollback", sr.NewStatesAdded)
	}
	if sr.Error == nil || !strings.Contains(sr.Error.Error(), "rollback") {
		t.Errorf("SplitResult.Error = %v, want a rollback error", sr.Error)
	}
	if sr.ConflictsBefore != sr.ConflictsAfter {
		t.Errorf("comparable ConflictsBefore=%d ConflictsAfter=%d, want equal on unchanged rebuild", sr.ConflictsBefore, sr.ConflictsAfter)
	}
	if sr.GLRBefore != sr.GLRAfter {
		t.Errorf("comparable GLRBefore=%d GLRAfter=%d, want equal on unchanged rebuild", sr.GLRBefore, sr.GLRAfter)
	}
	if sr.GLRBefore == 0 {
		t.Errorf("GLRBefore = 0, want the retained GLR population")
	}
	// Deterministic diagnostics are preserved on rollback.
	detReport := 0
	for _, d := range report.Conflicts {
		if d.Resolution != "GLR (multiple actions kept)" {
			detReport++
		}
	}
	if detReport < 2 {
		t.Errorf("report deterministic conflicts = %d, want >= 2 preserved", detReport)
	}

	// Genuine-improvement control: the classic A/B grammar really splits.
	gGood := buildClassicLALRConflictGrammar("split_rollback_good")
	gGood.EnableLRSplitting = true
	reportGood, err := GenerateWithReport(gGood)
	if err != nil {
		t.Fatal(err)
	}
	if reportGood.SplitResult == nil {
		t.Fatal("genuine control SplitResult = nil")
	}
	if reportGood.SplitResult.StatesSplit <= 0 || reportGood.SplitResult.GLRAfter >= reportGood.SplitResult.GLRBefore {
		t.Fatalf("genuine control SplitResult = %v, want a committed split with GLR improvement", reportGood.SplitResult)
	}
	if reportGood.SplitResult.Error != nil {
		t.Fatalf("genuine control SplitResult.Error = %v, want nil", reportGood.SplitResult.Error)
	}
}

func TestSplitImprovementKeepsSplitComparableCounts(t *testing.T) {
	cases := []struct {
		name       string
		splitCount int
		before     int
		after      int
		extSuccess bool
		wantKeep   bool
	}{
		{"unchanged rebuild", 0, 1, 1, false, false},
		{"external candidate never rebuilt", 0, 1, 1, true, false},
		{"rebuilt but no GLR improvement", 2, 2, 2, false, false},
		{"genuine GLR improvement", 1, 2, 0, false, true},
		{"qualifying external-token split", 1, 2, 2, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := splitImprovementKeepsSplit(tc.splitCount, tc.before, tc.after, tc.extSuccess); got != tc.wantKeep {
				t.Fatalf("splitImprovementKeepsSplit(%d, %d, %d, %v) = %v, want %v",
					tc.splitCount, tc.before, tc.after, tc.extSuccess, got, tc.wantKeep)
			}
		})
	}
}

// splitHandLookaheads builds a one-word lookahead bitset for the
// hand-built split fixtures below (all their terminals are below 8).
func splitHandLookaheads(syms ...int) bitset {
	b := newBitset(8)
	for _, sym := range syms {
		b.add(sym)
	}
	return b
}

// splitHandContext builds the smallest lrContext that
// localLR1RebuildDetailed and closureToSet need for a hand-built fixture:
// every kernel item in these fixtures is completed (or ends before a
// terminal), so closure never expands a nonterminal and never reads
// FIRST sets, but the indexes are still filled in faithfully.
func splitHandContext(ng *NormalizedGrammar, itemSets []lrItemSet, transitions []lrTransitionRow) *lrContext {
	tokenCount := ng.TokenCount()
	prodsByLHS := make(map[int][]int)
	for i := range ng.Productions {
		prodsByLHS[ng.Productions[i].LHS] = append(prodsByLHS[ng.Productions[i].LHS], i)
	}
	dot0Index := make([]int, len(ng.Productions))
	for i := range dot0Index {
		dot0Index[i] = -1
	}
	words := (tokenCount + 63) / 64
	if words == 0 {
		words = 1
	}
	return &lrContext{
		ng:                 ng,
		tokenCount:         tokenCount,
		itemSets:           itemSets,
		transitions:        transitions,
		prodsByLHS:         prodsByLHS,
		betaCache:          make(map[uint32]*betaResult),
		dot0Index:          dot0Index,
		lookaheadWordCount: words,
	}
}

func splitHandGotoSnapshot(tables *LRTables) map[int]map[int]int {
	out := make(map[int]map[int]int, len(tables.GotoTable))
	for state, row := range tables.GotoTable {
		cp := make(map[int]int, len(row))
		for sym, target := range row {
			cp[sym] = target
		}
		out[state] = cp
	}
	return out
}

func assertSplitHandGotoEqual(t *testing.T, before map[int]map[int]int, tables *LRTables) {
	t.Helper()
	if len(tables.GotoTable) != len(before) {
		t.Fatalf("GotoTable states = %d, want unchanged %d", len(tables.GotoTable), len(before))
	}
	for state, wantRow := range before {
		gotRow := tables.GotoTable[state]
		if len(gotRow) != len(wantRow) {
			t.Fatalf("GotoTable[%d] = %v, want unchanged %v", state, gotRow, wantRow)
		}
		for sym, want := range wantRow {
			if gotRow[sym] != want {
				t.Fatalf("GotoTable[%d][%d] = %d, want unchanged %d", state, sym, gotRow[sym], want)
			}
		}
	}
}

// TestLocalLR1RebuildSkipsCandidateWhosePredecessorWasRewired covers the
// live-predecessor check (predTransitionPointsToCandidate in
// lr_split.go). Candidate 1 splits state 4 and, because the shared
// predecessor state 2 is its second predecessor, rewires state 2's "a"
// shift from state 4 to the new state 6. The stale ctx.transitions row
// for state 2 still lists the same "a" edge into candidate 2 (state 5),
// so candidate 2's predecessor list still names state 2 -- but its live
// transition no longer points at state 5. Without the live check,
// candidate 2 would commit anyway: it would overwrite state 5 with the
// first partition and leave state 2 on candidate 1's new state.
func TestLocalLR1RebuildSkipsCandidateWhosePredecessorWasRewired(t *testing.T) {
	const (
		tokA = 1
		tokB = 2
		tokD = 3
		tokE = 4
	)
	ng := &NormalizedGrammar{
		GrammarName: "split_live_pred_fixture",
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "a", Kind: SymbolTerminal},
			{Name: "b", Kind: SymbolTerminal},
			{Name: "d", Kind: SymbolTerminal},
			{Name: "e", Kind: SymbolTerminal},
			{Name: "A", Kind: SymbolNonterminal},
			{Name: "B", Kind: SymbolNonterminal},
			{Name: "C", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 5, RHS: []int{tokB}}, // 0: kernel of state 1 via "b", lookahead "d"
			{LHS: 6, RHS: []int{tokA}}, // 1: kernel of shared state 2 via "a", lookahead "e"
			{LHS: 7, RHS: []int{tokB}}, // 2: kernel of state 3 via "b", lookahead "d"
		},
		AugmentProdID: -1,
	}
	itemSets := []lrItemSet{
		{},
		{cores: []coreEntry{{prodIdx: 0, dot: 0, lookaheads: splitHandLookaheads(tokD)}}},
		{cores: []coreEntry{{prodIdx: 1, dot: 0, lookaheads: splitHandLookaheads(tokE)}}},
		{cores: []coreEntry{{prodIdx: 2, dot: 0, lookaheads: splitHandLookaheads(tokD)}}},
		{},
		{},
	}
	transitions := []lrTransitionRow{
		nil,
		{{sym: tokB, target: 4}},
		// Stale duplicate edge: state 2's "a" transition is listed into
		// both candidate states. ctx.transitions is never updated during
		// a rebuild pass, so only the live tables say where it points now.
		{{sym: tokA, target: 4}, {sym: tokA, target: 5}},
		{{sym: tokB, target: 5}},
		nil,
		nil,
	}
	ctx := splitHandContext(ng, itemSets, transitions)
	tables := &LRTables{
		ActionTable: map[int]map[int][]lrAction{
			0: {},
			1: {tokB: {{kind: lrShift, state: 4}}},
			2: {tokA: {{kind: lrShift, state: 4}}},
			3: {tokB: {{kind: lrShift, state: 5}}},
			4: {tokD: {{kind: lrReduce, prodIdx: 0, lhsSym: 5}, {kind: lrReduce, prodIdx: 1, lhsSym: 6}}},
			5: {tokE: {{kind: lrReduce, prodIdx: 1, lhsSym: 6}, {kind: lrReduce, prodIdx: 2, lhsSym: 7}}},
		},
		GotoTable:  map[int]map[int]int{0: {}, 1: {}, 2: {}, 3: {}, 4: {}, 5: {}},
		StateCount: 6,
	}

	// Fixture preconditions: the stale edge makes state 2 a listed
	// predecessor of candidate 2, while its live shift points at
	// candidate 1.
	if got := splitTestIncomingEdges(ctx, 5); got != 2 {
		t.Fatalf("candidate 2 incoming edges in ctx.transitions = %d, want 2 (states 2 and 3)", got)
	}
	if got := tables.ActionTable[2][tokA][0].state; got != 4 {
		t.Fatalf("shared predecessor shift before rebuild = %d, want 4", got)
	}
	s2Before := splitRowSignature(tables.ActionTable[5])

	candidates := []splitCandidate{
		{stateIdx: 4, lookaheadSym: tokD},
		{stateIdx: 5, lookaheadSym: tokE},
	}
	splitCount, succeeded, err := localLR1RebuildDetailed(tables, ng, ctx, candidates, 100)
	if err != nil {
		t.Fatalf("localLR1RebuildDetailed: %v", err)
	}
	if splitCount != 1 {
		t.Fatalf("splitCount = %d, want 1: candidate 2 must be skipped once candidate 1 rewires its predecessor", splitCount)
	}
	if len(succeeded) != 1 || succeeded[0].stateIdx != 4 {
		t.Fatalf("succeeded = %v, want only candidate for state 4", succeeded)
	}
	if tables.StateCount != 7 {
		t.Fatalf("StateCount = %d, want 7 (only candidate 1 added a state)", tables.StateCount)
	}
	if got := tables.ActionTable[2][tokA][0].state; got != 6 {
		t.Fatalf("shared predecessor shift after rebuild = %d, want 6 (candidate 1's new partition state)", got)
	}
	if got := splitRowSignature(tables.ActionTable[5]); got != s2Before {
		t.Fatalf("candidate 2 row changed after it should have been skipped: before %q after %q", s2Before, got)
	}
	if _, ok := tables.ActionTable[7]; ok {
		t.Fatal("state 7 exists, want no state created for skipped candidate 2")
	}
	if acts := tables.ActionTable[4][tokD]; len(acts) != 1 || acts[0].kind != lrReduce || acts[0].prodIdx != 0 {
		t.Fatalf("candidate 1 row after split = %v, want single reduce of production 0 on %d", acts, tokD)
	}
}

// TestLocalLR1RebuildRollbackRestoresTables covers the in-rebuild
// rollback in localLR1RebuildDetailed. Both partitions of candidate
// state 3 carry the same GLR cell holding two shifts on "s"; keeping
// the split would duplicate that cell across states 3 and the new
// state 4 (2 GLR cells) versus 1 before, so the rebuild must roll
// back: the candidate row, the predecessor transition rewired to the
// new state, the new state's entries, and StateCount all return to
// their pre-attempt values.
func TestLocalLR1RebuildRollbackRestoresTables(t *testing.T) {
	const (
		tokA = 1
		tokS = 2
		tokD = 3
	)
	ng := &NormalizedGrammar{
		GrammarName: "split_rollback_fixture",
		Symbols: []SymbolInfo{
			{Name: "end", Kind: SymbolTerminal},
			{Name: "a", Kind: SymbolTerminal},
			{Name: "s", Kind: SymbolTerminal},
			{Name: "d", Kind: SymbolTerminal},
			{Name: "A", Kind: SymbolNonterminal},
			{Name: "B", Kind: SymbolNonterminal},
			{Name: "X", Kind: SymbolNonterminal},
			{Name: "Y", Kind: SymbolNonterminal},
		},
		Productions: []Production{
			{LHS: 4, RHS: []int{tokA}},       // 0: reduce kernel of predecessor 1
			{LHS: 5, RHS: []int{tokA}},       // 1: reduce kernel of predecessor 2
			{LHS: 6, RHS: []int{tokA, tokS}}, // 2: shift kernel, first of the two-shift cell
			{LHS: 7, RHS: []int{tokA, tokS}}, // 3: shift kernel, second of the two-shift cell
		},
		AugmentProdID: -1,
	}
	itemSets := []lrItemSet{
		{},
		{cores: []coreEntry{
			{prodIdx: 0, dot: 0, lookaheads: splitHandLookaheads(tokD)},
			{prodIdx: 2, dot: 0, lookaheads: splitHandLookaheads(tokD)},
			{prodIdx: 3, dot: 0, lookaheads: splitHandLookaheads(tokD)},
		}},
		{cores: []coreEntry{
			{prodIdx: 1, dot: 0, lookaheads: splitHandLookaheads(tokD)},
			{prodIdx: 2, dot: 0, lookaheads: splitHandLookaheads(tokD)},
			{prodIdx: 3, dot: 0, lookaheads: splitHandLookaheads(tokD)},
		}},
		{},
	}
	transitions := []lrTransitionRow{
		nil,
		{{sym: tokA, target: 3}},
		{{sym: tokA, target: 3}},
		{{sym: tokS, target: 0}}, // transitionTarget(3, "s") for the shift kernels
	}
	ctx := splitHandContext(ng, itemSets, transitions)
	tables := &LRTables{
		ActionTable: map[int]map[int][]lrAction{
			0: {},
			1: {tokA: {{kind: lrShift, state: 3}}},
			2: {tokA: {{kind: lrShift, state: 3}}},
			3: {
				tokD: {{kind: lrReduce, prodIdx: 0, lhsSym: 4}},
				tokS: {{kind: lrShift, state: 0, lhsSym: 6}, {kind: lrShift, state: 0, lhsSym: 7}},
			},
		},
		GotoTable:  map[int]map[int]int{0: {}, 1: {}, 2: {}, 3: {}},
		StateCount: 4,
	}

	if got := len(tables.ActionTable[3][tokS]); got != 2 {
		t.Fatalf("candidate %d cell holds %d actions, want the two-shift GLR cell", tokS, got)
	}
	beforeActions := splitTestTableSignature(tables)
	beforeGoto := splitHandGotoSnapshot(tables)

	candidates := []splitCandidate{{stateIdx: 3, lookaheadSym: tokD}}
	splitCount, succeeded, err := localLR1RebuildDetailed(tables, ng, ctx, candidates, 100)
	if err != nil {
		t.Fatalf("localLR1RebuildDetailed: %v", err)
	}
	if splitCount != 0 || len(succeeded) != 0 {
		t.Fatalf("splitCount=%d succeeded=%v, want a rolled-back attempt (0, none): the tentative split duplicates the two-shift GLR cell", splitCount, succeeded)
	}
	if tables.StateCount != 4 {
		t.Fatalf("StateCount = %d, want restored 4", tables.StateCount)
	}
	if _, ok := tables.ActionTable[4]; ok {
		t.Fatal("ActionTable[4] exists after rollback, want the tentative state deleted")
	}
	if _, ok := tables.GotoTable[4]; ok {
		t.Fatal("GotoTable[4] exists after rollback, want the tentative state deleted")
	}
	afterActions := splitTestTableSignature(tables)
	if len(afterActions) != len(beforeActions) {
		t.Fatalf("action states after rollback = %d, want unchanged %d", len(afterActions), len(beforeActions))
	}
	for state, want := range beforeActions {
		if afterActions[state] != want {
			t.Fatalf("state %d row after rollback = %q, want unchanged %q", state, afterActions[state], want)
		}
	}
	assertSplitHandGotoEqual(t, beforeGoto, tables)
	if got := tables.ActionTable[2][tokA][0].state; got != 3 {
		t.Fatalf("predecessor shift after rollback = %d, want restored 3 (not the deleted tentative state)", got)
	}
}
