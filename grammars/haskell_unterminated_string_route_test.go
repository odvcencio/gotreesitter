//go:build !gts_no_parsercorephase0

package grammars_test

import (
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

func TestHaskellUnterminatedStringUsesInternalGapFallback(t *testing.T) {
	t.Cleanup(func() { grammars.PurgeEmbeddedLanguageCache() })
	entry := grammars.DetectLanguageByName("haskell")
	if entry == nil {
		t.Fatal("haskell grammar is not registered")
	}
	lang := entry.Language()
	source := []byte("\"\n")

	production := gotreesitter.NewParser(lang)
	production.SetAdmissionCandidateRoute(false)
	productionTree, err := production.Parse(source)
	if err != nil {
		t.Fatalf("production parse: %v", err)
	}
	defer productionTree.Release()
	root := productionTree.RootNode()
	if got := root.SExpr(lang); got != "(haskell (ERROR))" {
		t.Fatalf("production tree=%s, want (haskell (ERROR))", got)
	}
	if !root.HasError() || root.StartByte() != 0 || root.EndByte() != uint32(len(source)) {
		t.Fatalf("production root hasError=%t span=%d..%d, want error covering 0..%d",
			root.HasError(), root.StartByte(), root.EndByte(), len(source))
	}

	beforeRouted, beforeFallback := gotreesitter.AdmissionCandidateCounters()
	candidate := gotreesitter.NewParser(lang)
	candidate.SetAdmissionCandidateRoute(true)
	// The certified core serves Haskell by default, and its tree for this input
	// equals the production tree checked above. This test is about the compact
	// candidate's internal-gap fallback, so certification telemetry keeps the
	// request off the core while the compact candidate stays eligible.
	candidate.SetCompactCertificationTelemetry(true)
	candidateTree, err := candidate.Parse(source)
	if err != nil {
		t.Fatalf("candidate parse: %v", err)
	}
	defer candidateTree.Release()
	if routed, fallback := gotreesitter.AdmissionCandidateCounters(); routed != beforeRouted || fallback != beforeFallback+1 {
		t.Fatalf("route counters routed=%d fallback=%d, want routed=%d fallback=%d",
			routed, fallback, beforeRouted, beforeFallback+1)
	}
	if reason := gotreesitter.AdmissionCandidateLastFallbackReason(); !strings.Contains(reason, "accepted-leaf-tiling-gap") {
		t.Fatalf("fallback reason=%q, want accepted-leaf-tiling-gap", reason)
	}
	if got, want := candidateTree.RootNode().SExpr(lang), root.SExpr(lang); got != want {
		t.Fatalf("served tree=%s, want production tree=%s", got, want)
	}
}

func TestHaskellIncompleteLayoutCheckpointFallsBack(t *testing.T) {
	lang := grammars.HaskellLanguage()
	const prefix = "module M where\nf = "
	const open = "let { x = "
	const close = " } in x"
	const depth = 120
	const extra = 12
	const checkpointDecline = "scanner_checkpoint_incomplete"
	opening := prefix + strings.Repeat(open, depth)
	closing := strings.Repeat(close, depth)
	baseSource := []byte(opening + "1" + closing)
	replacement := strings.Repeat(open, extra) + "1" + strings.Repeat(close, extra)
	expanded := []byte(opening + replacement + closing)
	start := uint32(len(opening))
	column := start - uint32(strings.IndexByte(opening, '\n')+1)
	edit := gotreesitter.InputEdit{
		StartByte: start, OldEndByte: start + 1, NewEndByte: start + uint32(len(replacement)),
		StartPoint:  gotreesitter.Point{Row: 1, Column: column},
		OldEndPoint: gotreesitter.Point{Row: 1, Column: column + 1},
		NewEndPoint: gotreesitter.Point{Row: 1, Column: column + uint32(len(replacement))},
	}
	digest := func(tree *gotreesitter.Tree, err error, size int) string {
		t.Helper()
		if err != nil || tree == nil {
			t.Fatalf("parse failed: %v", err)
		}
		root := tree.RootNode()
		if root.HasError() || root.StartByte() != 0 || root.EndByte() != uint32(size) {
			t.Fatalf("want a clean tree covering %d bytes, got hasError=%t span=%d..%d", size, root.HasError(), root.StartByte(), root.EndByte())
		}
		inspection, err := benchfixtures.InspectGoTree(root, lang)
		if err != nil {
			t.Fatal(err)
		}
		return inspection.SHA256
	}

	legacy := gotreesitter.NewParser(lang)
	legacy.SetAdmissionCandidateRoute(false)
	wantTree, err := legacy.Parse(expanded)
	want := digest(wantTree, err, len(expanded))
	defer wantTree.Release()

	parser := gotreesitter.NewParser(lang)
	_, initialFresh, _ := bind.RouteCounters()
	base, err := parser.Parse(baseSource)
	digest(base, err, len(baseSource))
	defer base.Release()
	before, freshBefore, incrBefore := bind.RouteCounters()
	if freshBefore != initialFresh+1 {
		t.Fatal("the certified route did not serve the complete layout control")
	}

	fresh, err := parser.Parse(expanded)
	if got := digest(fresh, err, len(expanded)); got != want {
		t.Fatal("fresh fallback tree differs from legacy")
	}
	defer fresh.Release()
	after, freshAfter, incrAfter := bind.RouteCounters()
	if after[checkpointDecline] <= before[checkpointDecline] || freshAfter != freshBefore || incrAfter != incrBefore {
		t.Fatal("the certified route did not decline the incomplete fresh layout checkpoint")
	}

	base.Edit(edit)
	incremental, err := parser.ParseIncremental(expanded, base)
	if got := digest(incremental, err, len(expanded)); got != want {
		t.Fatal("incremental fallback tree differs from fresh legacy")
	}
	if incremental != base {
		defer incremental.Release()
	}
	end, freshEnd, incrEnd := bind.RouteCounters()
	if end[checkpointDecline] <= after[checkpointDecline] || freshEnd != freshAfter || incrEnd != incrAfter {
		t.Fatal("the certified route did not decline the incomplete edited layout checkpoint")
	}
}
