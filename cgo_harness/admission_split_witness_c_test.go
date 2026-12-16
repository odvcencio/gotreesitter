//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/cgo_harness/internal/corecords"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

type admissionSplitFixtureManifest struct {
	Witnesses []admissionSplitFixtureEntry `json:"witnesses"`
}

type admissionSplitFixtureEntry struct {
	ID           string `json:"id"`
	Language     string `json:"language"`
	Source       string `json:"source"`
	EditedSource string `json:"edited_source"`
	ReplayTest   string `json:"replay_test"`
}

func admissionSplitDeterministicEdit(src []byte) ([]byte, gotreesitter.InputEdit) {
	sum := 0
	for _, b := range src {
		sum += int(b)
	}
	pos := sum % (len(src) + 1)
	pointAt := func(b []byte, n int) gotreesitter.Point {
		var p gotreesitter.Point
		for _, c := range b[:n] {
			if c == '\n' {
				p.Row++
				p.Column = 0
			} else {
				p.Column++
			}
		}
		return p
	}
	start := pointAt(src, pos)
	edited := make([]byte, 0, len(src)+1)
	edited = append(edited, src[:pos]...)
	edited = append(edited, '0')
	edited = append(edited, src[pos:]...)
	return edited, gotreesitter.InputEdit{
		StartByte:   uint32(pos),
		OldEndByte:  uint32(pos),
		NewEndByte:  uint32(pos + 1),
		StartPoint:  start,
		OldEndPoint: start,
		NewEndPoint: pointAt(edited, pos+1),
	}
}

// replayAdmissionSplitFixture replays a pinned D8 split witness from
// testdata/admission_split_witnesses.json through the default public route
// (with committed certificates only) against pinned C. It requires:
//  1. Go fresh == C fresh (compareNodes + CompactRecords/corecords hash)
//  2. Go incremental == C incremental (compareNodes + CompactRecords/corecords hash)
//  3. Go incremental != C fresh (compareNodes reports a visible split, proving
//     pinned C's incremental and fresh parses diverge on this error tree).
func replayAdmissionSplitFixture(t *testing.T, id string) {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join("testdata", "admission_split_witnesses.json"))
	if err != nil {
		t.Fatalf("read fixture manifest: %v", err)
	}
	var manifest admissionSplitFixtureManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("decode fixture manifest: %v", err)
	}
	var fx admissionSplitFixtureEntry
	found := false
	for _, entry := range manifest.Witnesses {
		if entry.ID == id {
			fx = entry
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("fixture %q not found in testdata/admission_split_witnesses.json", id)
	}

	edited, ge := admissionSplitDeterministicEdit([]byte(fx.Source))
	if string(edited) != fx.EditedSource {
		t.Fatalf("deterministic edit gave %q, want %q", string(edited), fx.EditedSource)
	}
	se := &sitter.InputEdit{
		StartByte:  uint(ge.StartByte),
		OldEndByte: uint(ge.OldEndByte),
		NewEndByte: uint(ge.NewEndByte),
		StartPosition: sitter.Point{
			Row:    uint(ge.StartPoint.Row),
			Column: uint(ge.StartPoint.Column),
		},
		OldEndPosition: sitter.Point{
			Row:    uint(ge.OldEndPoint.Row),
			Column: uint(ge.OldEndPoint.Column),
		},
		NewEndPosition: sitter.Point{
			Row:    uint(ge.NewEndPoint.Row),
			Column: uint(ge.NewEndPoint.Column),
		},
	}

	cLang, err := ParityCLanguage(fx.Language)
	if err != nil {
		t.Fatalf("ParityCLanguage(%q): %v", fx.Language, err)
	}
	cp := sitter.NewParser()
	defer cp.Close()
	if err := cp.SetLanguage(cLang); err != nil {
		t.Fatalf("SetLanguage(%q): %v", fx.Language, err)
	}

	src := []byte(fx.Source)
	cBase := cp.Parse(src, nil)
	if cBase == nil || cBase.RootNode() == nil {
		t.Fatal("pinned C baseline parse returned nil")
	}
	defer cBase.Close()
	cBase.Edit(se)
	cIncr := cp.Parse(edited, cBase)
	if cIncr == nil || cIncr.RootNode() == nil {
		t.Fatal("pinned C incremental parse returned nil")
	}
	defer cIncr.Close()
	cFresh := cp.Parse(edited, nil)
	if cFresh == nil || cFresh.RootNode() == nil {
		t.Fatal("pinned C fresh parse returned nil")
	}
	defer cFresh.Close()

	entry := grammars.DetectLanguageByName(fx.Language)
	if entry == nil {
		t.Fatalf("unknown Go grammar %q", fx.Language)
	}
	goLang := entry.Language()
	if goLang == nil {
		t.Fatalf("nil Go language %q", fx.Language)
	}

	_, freshBefore, incrBefore := bind.RouteCounters()

	gp := gotreesitter.NewParser(goLang)
	goBase, err := gp.Parse(src)
	if err != nil || goBase == nil || goBase.RootNode() == nil {
		t.Fatalf("Go baseline parse: %v", err)
	}
	defer goBase.Release()
	goBase.Edit(ge)
	goIncr, err := gp.ParseIncremental(edited, goBase)
	if err != nil || goIncr == nil || goIncr.RootNode() == nil {
		t.Fatalf("Go incremental parse: %v", err)
	}
	defer goIncr.Release()

	goFresh, err := gotreesitter.NewParser(goLang).Parse(edited)
	if err != nil || goFresh == nil || goFresh.RootNode() == nil {
		t.Fatalf("Go fresh parse: %v", err)
	}
	defer goFresh.Release()

	declines, freshAfter, incrAfter := bind.RouteCounters()
	if freshAfter <= freshBefore || (!goIncr.ParseRuntime().IncrementalOldTreeReuseRoute && incrAfter <= incrBefore) {
		t.Fatalf("expected core route for %q witness: fresh=%d->%d incr=%d->%d incrReuse=%v declines=%v", fx.Language, freshBefore, freshAfter, incrBefore, incrAfter, goIncr.ParseRuntime().IncrementalOldTreeReuseRoute, declines)
	}

	var freshDiffs, incrDiffs, splitDiffs []string
	compareNodes(goFresh.RootNode(), goLang, cFresh.RootNode(), "root", &freshDiffs)
	if len(freshDiffs) != 0 {
		t.Fatalf("Go fresh != C fresh (%d diffs): first=%s", len(freshDiffs), freshDiffs[0])
	}
	compareNodes(goIncr.RootNode(), goLang, cIncr.RootNode(), "root", &incrDiffs)
	if len(incrDiffs) != 0 {
		t.Fatalf("Go incremental != C incremental (%d diffs): first=%s", len(incrDiffs), incrDiffs[0])
	}

	cFreshH, cFreshL, cFreshRC := corecords.Hash(cFresh, "")
	cIncrH, cIncrL, cIncrRC := corecords.Hash(cIncr, "")
	if cFreshRC != 0 || cIncrRC != 0 {
		t.Fatalf("corecords status: fresh=%d incr=%d", cFreshRC, cIncrRC)
	}
	gFreshH, gFreshL := bind.CompactRecords(goFresh, nil)
	gIncrH, gIncrL := bind.CompactRecords(goIncr, nil)
	if gFreshH != cFreshH || gFreshL != cFreshL {
		t.Fatalf("fresh record hash mismatch: Go=(%016x,%d) C=(%016x,%d)", gFreshH, gFreshL, cFreshH, cFreshL)
	}
	if gIncrH != cIncrH || gIncrL != cIncrL {
		t.Fatalf("incremental record hash mismatch: Go=(%016x,%d) C=(%016x,%d)", gIncrH, gIncrL, cIncrH, cIncrL)
	}

	compareNodes(goIncr.RootNode(), goLang, cFresh.RootNode(), "root", &splitDiffs)
	if len(splitDiffs) == 0 {
		t.Fatalf("expected pinned-C fresh vs incremental split on fixture %q, got zero differences", id)
	}
}

// TestAdmissionSplitJS2079MatchesPinnedC pins the JavaScript D8 error-tree
// split from #2079 against the locked C runtime through the default route.
func TestAdmissionSplitJS2079MatchesPinnedC(t *testing.T) {
	replayAdmissionSplitFixture(t, "js-issue2079-error-split")
}
