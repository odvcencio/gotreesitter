//go:build cgo && treesitter_c_parity && gts_ccore_test_certify

package cgoharness

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	g "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/cgo_harness/internal/corecords"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind/bindtest"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified"
	"github.com/odvcencio/gotreesitter/internal/d8replay"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// Check the same fixture as the pure-Go gates, using independent C trees.
func pinnedD8Check(t *testing.T, step int, fresh, incremental *sitter.Tree) d8replay.Check {
	t.Helper()
	snapshot := func(tree *sitter.Tree) d8replay.Tree {
		t.Helper()
		result, err := pinnedD8Tree(tree)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	return d8replay.Check{Step: step, Fresh: snapshot(fresh), Incremental: snapshot(incremental)}
}

func d8PointAt(src []byte, off int) g.Point {
	row, col := 0, 0
	for i := 0; i < off && i < len(src); i++ {
		if src[i] == '\n' {
			row++
			col = 0
		} else {
			col++
		}
	}
	return g.Point{Row: uint32(row), Column: uint32(col)}
}

func d8BuildSingleByteEdit(src []byte, i int, class string) ([]byte, g.InputEdit) {
	switch class {
	case "delete":
		edited := make([]byte, 0, len(src)-1)
		edited = append(edited, src[:i]...)
		edited = append(edited, src[i+1:]...)
		p := d8PointAt(src, i)
		return edited, g.InputEdit{
			StartByte: uint32(i), OldEndByte: uint32(i + 1), NewEndByte: uint32(i),
			StartPoint: p, OldEndPoint: d8PointAt(src, i+1), NewEndPoint: p,
		}
	case "insert":
		edited := make([]byte, 0, len(src)+1)
		edited = append(edited, src[:i]...)
		edited = append(edited, src[i])
		edited = append(edited, src[i:]...)
		p := d8PointAt(src, i)
		return edited, g.InputEdit{
			StartByte: uint32(i), OldEndByte: uint32(i), NewEndByte: uint32(i + 1),
			StartPoint: p, OldEndPoint: p, NewEndPoint: d8PointAt(edited, i+1),
		}
	case "replace":
		rep := byte('z')
		if src[i] == 'z' {
			rep = 'y'
		}
		edited := append([]byte{}, src...)
		edited[i] = rep
		return edited, g.InputEdit{
			StartByte: uint32(i), OldEndByte: uint32(i + 1), NewEndByte: uint32(i + 1),
			StartPoint: d8PointAt(src, i), OldEndPoint: d8PointAt(src, i+1), NewEndPoint: d8PointAt(edited, i+1),
		}
	default:
		panic("unknown edit class: " + class)
	}
}

func d8DiffInputEdit(before, after []byte) g.InputEdit {
	start := 0
	for start < len(before) && start < len(after) && before[start] == after[start] {
		start++
	}
	suffix := 0
	for suffix < len(before)-start && suffix < len(after)-start && before[len(before)-suffix-1] == after[len(after)-suffix-1] {
		suffix++
	}
	endOld, endNew := len(before)-suffix, len(after)-suffix
	return g.InputEdit{
		StartByte: uint32(start), OldEndByte: uint32(endOld), NewEndByte: uint32(endNew),
		StartPoint: d8PointAt(before, start), OldEndPoint: d8PointAt(before, endOld), NewEndPoint: d8PointAt(after, endNew),
	}
}

func d8CertifyErrReuse(t *testing.T) func() {
	t.Helper()
	modes := certified.Fresh | certified.Recover | certified.Scan | certified.Incr | certified.ErrReuse
	restore, err := bindtest.CertifyForTests(modes, []string{
		"ImmediateTokens",
		"ZeroWidthTokens",
		"LayoutFallbackLexState",
		"AfterWhitespaceLexState",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return restore
}

// TestCcoreD8BashCleanOldPos2113MatchesPinnedC pins the D8 error-tree split on
// testdata/incremental_gate/bash_clean_old.sh at byte 2113 ('e' in "while").
// Under ErrReuse, editing "while" makes pinned C reuse the baseline keyword
// token "do" as an ERROR node on incremental reparse while a fresh parse lexes
// "do" as a clean command word. This test proves Go matches pinned C on both
// incremental and fresh parses (0 structural diffs and identical raw subtree
// record hashes) for delete, insert, and replace edits when it goes through the
// whole text as C does. The parser as shipped makes a local reparse, and its tree
// must be the fresh one, because neither text has an error.
func TestCcoreD8BashCleanOldPos2113MatchesPinnedC(t *testing.T) {
	defer d8CertifyErrReuse(t)()

	gl, cl := ccoreLanguages(t, "bash")
	fixturePath := filepath.Join("..", "testdata", "incremental_gate", "bash_clean_old.sh")
	src, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read fixture %s: %v", fixturePath, err)
	}
	const pos = 2113
	if pos >= len(src) || src[pos] != 'e' {
		t.Fatalf("fixture %s changed at byte %d: len=%d byte=%q", fixturePath, pos, len(src), src[pos])
	}

	cp := sitter.NewParser()
	defer cp.Close()
	if err := cp.SetLanguage(cl); err != nil {
		t.Fatal(err)
	}

	gp := g.NewParser(gl)
	gBase, err := gp.Parse(src)
	if err != nil || gBase == nil {
		t.Fatalf("Go baseline parse: %v", err)
	}
	defer gBase.Release()
	if gBase.RootNode().HasError() {
		t.Fatalf("expected clean baseline for %s", fixturePath)
	}

	compared := 0
	for _, run := range []struct {
		cls       string
		wholeText bool
	}{{"delete", true}, {"insert", true}, {"replace", true}, {"delete", false}, {"insert", false}, {"replace", false}} {
		name := run.cls
		if !run.wholeText {
			name += "_as_shipped"
		}
		t.Run(name, func(t *testing.T) {
			defer bind.ShortcutOff(bind.ShortcutOff(run.wholeText))
			edited, ge := d8BuildSingleByteEdit(src, pos, run.cls)
			se := gradSitterEdit(ge)

			cFresh := cp.Parse(edited, nil)
			if cFresh == nil {
				t.Fatal("pinned C fresh parse returned nil")
			}
			defer cFresh.Close()

			cOld := cp.Parse(src, nil)
			if cOld == nil {
				t.Fatal("pinned C baseline parse returned nil")
			}
			defer cOld.Close()
			cOld.Edit(se)
			cIncr := cp.Parse(edited, cOld)
			if cIncr == nil {
				t.Fatal("pinned C incremental parse returned nil")
			}
			defer cIncr.Close()

			gFresh, err := gp.Parse(edited)
			if err != nil || gFresh == nil {
				t.Fatalf("Go fresh parse: %v", err)
			}
			defer gFresh.Release()

			gOld := gBase.Copy()
			gOld.Edit(ge)
			gIncrP := g.NewParser(gl)
			gIncr, err := gIncrP.ParseIncremental(edited, gOld)
			gOld.Release()
			if err != nil || gIncr == nil {
				t.Fatalf("Go incremental parse: %v", err)
			}
			defer gIncr.Release()

			if !gIncr.ParseRuntime().IncrementalOldTreeReuseRoute {
				t.Fatalf("expected ccore incremental reuse route on %s", name)
			}

			cFreshH, cFreshL, cFreshRC := corecords.Hash(cFresh, "")
			cIncrH, cIncrL, cIncrRC := corecords.Hash(cIncr, "")
			if cFreshRC != 0 || cIncrRC != 0 {
				t.Fatalf("corecords status: fresh=%d incr=%d", cFreshRC, cIncrRC)
			}
			if cFresh.RootNode().HasError() || !cIncr.RootNode().HasError() || cFreshH == cIncrH {
				t.Fatalf("pinned C split witness changed: cFreshErr=%t cIncrErr=%t sameHash=%t",
					cFresh.RootNode().HasError(), cIncr.RootNode().HasError(), cFreshH == cIncrH)
			}

			witness := d8replay.Request{
				Language: "bash", Initial: src,
				Steps:  []benchfixtures.EditStep{{Source: edited, Edit: ge}},
				Checks: []d8replay.Check{pinnedD8Check(t, 1, cFresh, cIncr)},
			}
			if err := witness.CheckFixture(); err != nil {
				t.Fatal(err)
			}
			if bind.Local(gIncr) == run.wholeText {
				t.Fatalf("local reparse = %t", bind.Local(gIncr))
			}
			wantIncr := cIncr
			if !run.wholeText {
				wantIncr = cFresh
			}
			var freshDiffs, incrDiffs []string
			compareNodes(gFresh.RootNode(), gl, cFresh.RootNode(), "root", &freshDiffs)
			compareNodes(gIncr.RootNode(), gl, wantIncr.RootNode(), "root", &incrDiffs)
			if len(freshDiffs) != 0 {
				t.Fatalf("Go fresh != C fresh (%d diffs): first=%s", len(freshDiffs), freshDiffs[0])
			}
			if len(incrDiffs) != 0 {
				t.Fatalf("Go incr is not the wanted tree (%d diffs): first=%s", len(incrDiffs), incrDiffs[0])
			}

			gFreshH, gFreshL := bind.CompactRecords(gFresh, nil)
			gIncrH, gIncrL := bind.CompactRecords(gIncr, nil)
			if gFreshH != cFreshH || gFreshL != cFreshL {
				t.Fatalf("fresh records mismatch: Go=(%016x,%d) C=(%016x,%d)", gFreshH, gFreshL, cFreshH, cFreshL)
			}
			// A local reparse does not keep C's hidden records.
			if run.wholeText && (gIncrH != cIncrH || gIncrL != cIncrL) {
				t.Fatalf("incremental records mismatch: Go=(%016x,%d) C=(%016x,%d)", gIncrH, gIncrL, cIncrH, cIncrL)
			}
			compared++
		})
	}
	if compared != 6 {
		t.Fatalf("compared %d edits, want 6", compared)
	}
}

// TestCcoreD8TypeScriptProbeLedgerMatchesPinnedC replays the 96-step edit
// sequence from TestIncrementalInvariantProbeLedger/typescript under ErrReuse
// and proves that Go matches pinned C on every step (0 structural diffs and
// identical raw subtree record hashes), including steps where pinned C's own
// incremental and fresh parses diverge on an error-bearing tree (D8).
func TestCcoreD8TypeScriptProbeLedgerMatchesPinnedC(t *testing.T) {
	defer d8CertifyErrReuse(t)()

	gl, cl := ccoreLanguages(t, "typescript")
	var out strings.Builder
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&out, "function f%d(a: number): number { return a + %d; }\n", i, i)
	}
	source := []byte(out.String())
	witness := d8replay.Request{Language: "typescript", Initial: source}

	cp := sitter.NewParser()
	defer cp.Close()
	if err := cp.SetLanguage(cl); err != nil {
		t.Fatal(err)
	}
	gp := g.NewParser(gl)

	cTree := cp.Parse(source, nil)
	if cTree == nil {
		t.Fatal("pinned C initial parse returned nil")
	}
	defer func() {
		if cTree != nil {
			cTree.Close()
		}
	}()
	gTree, err := gp.Parse(source)
	if err != nil || gTree == nil {
		t.Fatalf("Go initial parse: %v", err)
	}
	defer func() {
		if gTree != nil {
			gTree.Release()
		}
	}()

	const totalSteps = 96
	seed := uint32(1)
	cSplits := 0
	for step := 0; step < totalSteps; step++ {
		seed = seed*1664525 + 1013904223
		at := int(seed % uint32(len(source)))
		nextSource := append([]byte{}, source...)
		switch step % 3 {
		case 0:
			nextSource = append(nextSource[:at], append([]byte{'"'}, nextSource[at:]...)...)
		case 1:
			nextSource = append(nextSource[:at], nextSource[at+1:]...)
		case 2:
			nextSource[at] = '/'
		}
		ge := d8DiffInputEdit(source, nextSource)
		witness.Steps = append(witness.Steps, benchfixtures.EditStep{Source: nextSource, Edit: ge})
		se := gradSitterEdit(ge)
		oldErr := gTree.RootNode().HasError()

		cTree.Edit(se)
		cNext := cp.Parse(nextSource, cTree)
		if cNext == nil {
			t.Fatalf("step %d: pinned C incremental parse returned nil", step)
		}
		cTree.Close()
		cTree = cNext

		gTree.Edit(ge)
		gNext, err := gp.ParseIncremental(nextSource, gTree)
		if err != nil || gNext == nil {
			t.Fatalf("step %d: Go incremental parse: %v", step, err)
		}
		gTree.Release()
		gTree = gNext

		var incrDiffs []string
		compareNodes(gTree.RootNode(), gl, cTree.RootNode(), "root", &incrDiffs)
		if len(incrDiffs) != 0 {
			t.Fatalf("step %d: Go incr != C incr (%d diffs): first=%s", step, len(incrDiffs), incrDiffs[0])
		}
		cH, cL, cRC := corecords.Hash(cTree, "")
		gH, gL := bind.CompactRecords(gTree, nil)
		if cRC != 0 || gH != cH || gL != cL {
			t.Fatalf("step %d: incremental records mismatch: Go=(%016x,%d) C=(%016x,%d,rc=%d)", step, gH, gL, cH, cL, cRC)
		}

		cFresh := cp.Parse(nextSource, nil)
		if cFresh == nil {
			t.Fatalf("step %d: pinned C fresh parse returned nil", step)
		}
		if cTree.RootNode().ToSexp() != cFresh.RootNode().ToSexp() {
			cSplits++
			witness.Checks = append(witness.Checks, pinnedD8Check(t, step+1, cFresh, cTree))
			if !oldErr && !cTree.RootNode().HasError() && !cFresh.RootNode().HasError() {
				cFresh.Close()
				t.Fatalf("step %d: pinned C incremental != fresh on a completely clean step", step)
			}
			gFresh, err := gp.Parse(nextSource)
			if err != nil || gFresh == nil {
				cFresh.Close()
				t.Fatalf("step %d: Go fresh parse: %v", step, err)
			}
			var freshDiffs []string
			compareNodes(gFresh.RootNode(), gl, cFresh.RootNode(), "root", &freshDiffs)
			if len(freshDiffs) != 0 {
				gFresh.Release()
				cFresh.Close()
				t.Fatalf("step %d: Go fresh != C fresh (%d diffs): first=%s", step, len(freshDiffs), freshDiffs[0])
			}
			cFreshH, cFreshL, cFreshRC := corecords.Hash(cFresh, "")
			gFreshH, gFreshL := bind.CompactRecords(gFresh, nil)
			gFresh.Release()
			if cFreshRC != 0 || gFreshH != cFreshH || gFreshL != cFreshL {
				cFresh.Close()
				t.Fatalf("step %d: fresh records mismatch: Go=(%016x,%d) C=(%016x,%d,rc=%d)", step, gFreshH, gFreshL, cFreshH, cFreshL, cFreshRC)
			}
		}
		cFresh.Close()
		source = nextSource
	}
	if cSplits == 0 {
		t.Fatalf("expected at least one pinned C D8 error-tree split across %d steps, got 0", totalSteps)
	}
	if err := witness.CheckFixture(); err != nil {
		t.Fatal(err)
	}
	t.Logf("steps=%d cSplits=%d goVsCDiffs=0 goVsCRecDiffs=0", totalSteps, cSplits)
}
