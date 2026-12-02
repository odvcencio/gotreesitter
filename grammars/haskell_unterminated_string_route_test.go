package grammars_test

import (
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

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
	if err == nil || !strings.Contains(err.Error(), "external scanner checkpoint incomplete") {
		t.Fatalf("fresh incomplete checkpoint err = %v, want external scanner checkpoint incomplete", err)
	}
	if fresh != nil {
		fresh.Release()
		t.Fatal("fresh incomplete checkpoint unexpectedly returned a tree")
	}
	after, freshAfter, incrAfter := bind.RouteCounters()
	if after[checkpointDecline] <= before[checkpointDecline] || freshAfter != freshBefore || incrAfter != incrBefore {
		t.Fatal("the certified route did not decline the incomplete fresh layout checkpoint")
	}

	base.Edit(edit)
	incremental, err := parser.ParseIncremental(expanded, base)
	if err == nil || !strings.Contains(err.Error(), "external scanner checkpoint incomplete") {
		t.Fatalf("incremental incomplete checkpoint err = %v, want external scanner checkpoint incomplete", err)
	}
	if incremental != nil && incremental != base {
		incremental.Release()
		t.Fatal("incremental incomplete checkpoint unexpectedly returned a tree")
	}
	end, freshEnd, incrEnd := bind.RouteCounters()
	if end[checkpointDecline] <= after[checkpointDecline] || freshEnd != freshAfter || incrEnd != incrAfter {
		t.Fatal("the certified route did not decline the incomplete edited layout checkpoint")
	}
}
