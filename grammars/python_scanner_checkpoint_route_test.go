//go:build !grammar_subset

package grammars

import (
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
)

func TestPythonScannerCheckpointBoundary(t *testing.T) {
	var source strings.Builder
	for indent := 0; indent < 511; indent++ {
		source.WriteString(strings.Repeat(" ", indent))
		source.WriteString("if True:\n")
	}
	source.WriteString(strings.Repeat(" ", 511))
	start := uint32(source.Len())
	source.WriteString("pass")
	valid := []byte(source.String())

	incomplete := append([]byte(nil), valid[:start]...)
	incomplete = append(incomplete, []byte("if True:\n"+strings.Repeat(" ", 512)+"pass")...)
	edit := gts.InputEdit{
		StartByte: start, OldEndByte: uint32(len(valid)), NewEndByte: uint32(len(incomplete)),
		StartPoint:  gts.Point{Row: 511, Column: 511},
		OldEndPoint: gts.Point{Row: 511, Column: 515},
		NewEndPoint: gts.Point{Row: 512, Column: 516},
	}

	parser := gts.NewParser(PythonLanguage())
	assertClean := func(tree *gts.Tree, err error, size int) {
		t.Helper()
		if err != nil || tree == nil {
			t.Fatalf("parse failed: %v", err)
		}
		root := tree.RootNode()
		if root.HasError() || root.StartByte() != 0 || root.EndByte() != uint32(size) {
			t.Fatalf("want a clean tree covering %d bytes, got [%d,%d) hasError=%t", size, root.StartByte(), root.EndByte(), root.HasError())
		}
	}

	base, err := parser.Parse(valid)
	assertClean(base, err, len(valid))
	defer base.Release()
	assertIncomplete := func(tree *gts.Tree, err error) {
		t.Helper()
		if tree != nil {
			if tree != base {
				tree.Release()
			}
			t.Fatal("incomplete checkpoint unexpectedly returned a tree")
		}
		if err == nil || !strings.Contains(err.Error(), "external scanner checkpoint incomplete") {
			t.Fatalf("want an incomplete checkpoint error, got %v", err)
		}
	}
	assertIncomplete(parser.Parse(incomplete))
	base.Edit(edit)
	assertIncomplete(parser.ParseIncremental(incomplete, base))

	short, err := parser.Parse([]byte("if True:\n pass"))
	assertClean(short, err, len("if True:\n pass"))
	short.Release()
}
