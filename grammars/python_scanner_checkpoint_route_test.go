//go:build !grammar_subset

package grammars

import (
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
)

// The Python scanner saves 511 indentation levels. With one more, C goes on without the
// deepest level and returns a tree with an error, and so does the core. The parser is as
// good as new afterwards.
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
	check := func(tree *gts.Tree, err error, size int, wantError bool) {
		t.Helper()
		if err != nil || tree == nil {
			t.Fatalf("parse failed: %v", err)
		}
		root := tree.RootNode()
		if root.HasError() != wantError || root.StartByte() != 0 || root.EndByte() != uint32(size) {
			t.Fatalf("got [%d,%d) hasError=%t, want [0,%d) hasError=%t", root.StartByte(), root.EndByte(), root.HasError(), size, wantError)
		}
	}

	base, err := parser.Parse(valid)
	check(base, err, len(valid), false)
	defer base.Release()
	fresh, err := parser.Parse(incomplete)
	check(fresh, err, len(incomplete), true)
	fresh.Release()
	base.Edit(edit)
	incremental, err := parser.ParseIncremental(incomplete, base)
	check(incremental, err, len(incomplete), true)
	incremental.Release()

	short, err := parser.Parse([]byte("if True:\n pass"))
	check(short, err, len("if True:\n pass"), false)
	short.Release()
}
