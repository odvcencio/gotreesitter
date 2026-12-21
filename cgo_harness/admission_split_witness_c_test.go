//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/cgo_harness/internal/corecords"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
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
//  3. The two C visible digests differ (proving pinned C's incremental and
//     fresh parses diverge on this error tree).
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
	replayAdmissionSplit(t, fx)
}

// Build the locked grammars before replay runs under a fuzz worker's deadline.
func prepareFuzzGrammars(t *testing.T) {
	t.Helper()
	for _, name := range strings.Fields(os.Getenv("GTS_ADMISSION_PREWARM")) {
		identity, err := COracleIdentity(name)
		if err != nil {
			t.Fatalf("preparing pinned C grammar %q: %v", name, err)
		}
		// The loader can parse after a failed cache write. The next
		// worker would have to rebuild within its five-second timeout.
		cached := parityCachedSOPath(parityCRefState.buildCacheDir, parityCRefState.lock[name])
		if sum, err := fileSHA256(cached); err != nil || sum != identity.GrammarArtifactSHA256 {
			t.Fatalf("pinned C grammar %q cache: got %q, want %q (err=%v)", name, sum, identity.GrammarArtifactSHA256, err)
		}
		t.Logf("prepared pinned C grammar %s", name)
	}
}

// TestAdmissionLiveSplitMatchesPinnedC also serves as the admission fuzz
// worker's oracle. With no worker, exercise a mutation of #2079 outside the
// fixture list. Stdin carries the exact bytes, including NUL and invalid UTF-8.
func TestAdmissionLiveSplitMatchesPinnedC(t *testing.T) {
	language := os.Getenv("GTS_ADMISSION_SPLIT_LANGUAGE")
	src := []byte("02%%,{A0}\n1")
	if language == "" {
		language = "javascript"
		prepareFuzzGrammars(t)
	} else {
		var err error
		src, err = io.ReadAll(os.Stdin)
		if err != nil {
			t.Fatal(err)
		}
	}
	edited, _ := admissionSplitDeterministicEdit(src)
	replayAdmissionSplit(t, admissionSplitFixtureEntry{
		ID: "live", Language: language, Source: string(src), EditedSource: string(edited),
	})
}

func replayAdmissionSplit(t *testing.T, fx admissionSplitFixtureEntry) {
	t.Helper()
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
	oldErr := cBase.RootNode().HasError()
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
	if !oldErr && !cIncr.RootNode().HasError() && !cFresh.RootNode().HasError() {
		t.Fatal("pinned C step has no error tree")
	}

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

	var freshDiffs, incrDiffs []string
	compareNodesWithHasError(goFresh.RootNode(), goLang, cFresh.RootNode(), "root", true, &freshDiffs)
	if len(freshDiffs) != 0 {
		t.Fatalf("Go fresh != C fresh (%d diffs): first=%s", len(freshDiffs), freshDiffs[0])
	}
	compareNodesWithHasError(goIncr.RootNode(), goLang, cIncr.RootNode(), "root", true, &incrDiffs)
	if len(incrDiffs) != 0 {
		t.Fatalf("Go incremental != C incremental (%d diffs): first=%s", len(incrDiffs), incrDiffs[0])
	}

	cFreshH, cFreshL, cFreshRC := corecords.Hash(cFresh, "")
	cIncrH, cIncrL, cIncrRC := corecords.Hash(cIncr, "")
	if cFreshRC != 0 || cIncrRC != 0 || cFreshL == 0 || cIncrL == 0 {
		t.Fatalf("corecords status/rows: fresh=%d/%d incr=%d/%d", cFreshRC, cFreshL, cIncrRC, cIncrL)
	}
	gFreshH, gFreshL := bind.CompactRecords(goFresh, nil)
	gIncrH, gIncrL := bind.CompactRecords(goIncr, nil)
	if gFreshH != cFreshH || gFreshL != cFreshL {
		t.Fatalf("fresh record hash mismatch: Go=(%016x,%d) C=(%016x,%d)", gFreshH, gFreshL, cFreshH, cFreshL)
	}
	if gIncrH != cIncrH || gIncrL != cIncrL {
		t.Fatalf("incremental record hash mismatch: Go=(%016x,%d) C=(%016x,%d)", gIncrH, gIncrL, cIncrH, cIncrL)
	}

	// Bind the proof to the live worker's actual results, not just a second
	// Go parse in this process. Deep digests include points, flags and fields.
	digest := func(g *gotreesitter.Tree, c *sitter.Tree) string {
		want, err := COracleDeepDigest(c)
		if err != nil {
			t.Fatal(err)
		}
		got, err := benchfixtures.InspectGoTree(g.RootNode(), goLang)
		if err != nil || got.SHA256 != want {
			t.Fatalf("visible tree digest: Go=%s C=%s err=%v", got.SHA256, want, err)
		}
		return want
	}
	fresh := digest(goFresh, cFresh)
	incr := digest(goIncr, cIncr)
	if fresh == incr {
		t.Fatalf("pinned C visible trees agree on %q", fx.ID)
	}
	// The diagnostic walk omits points and extra flags and may skip fields.
	// Only the full digests above decide whether the two C trees differ.
	var splitDiffs []string
	compareNodesWithHasError(goIncr.RootNode(), goLang, cFresh.RootNode(), "root", true, &splitDiffs)
	if len(splitDiffs) != 0 {
		t.Logf("%s: incremental vs fresh: %s", fx.ID, splitDiffs[0])
	}
	fmt.Printf("admission-split %s %x %d %s %016x %d %s %016x %d\n",
		fx.Language, sha256.Sum256(src), ge.StartByte, fresh, cFreshH, cFreshL, incr, cIncrH, cIncrL)
}

// TestAdmissionSplitJS2079MatchesPinnedC pins the JavaScript D8 error-tree
// split from #2079 against the locked C runtime through the default route.
func TestAdmissionSplitJS2079MatchesPinnedC(t *testing.T) {
	replayAdmissionSplitFixture(t, "js-issue2079-error-split")
}

func TestAdmissionSplitJS2079SequenceMatchesPinnedC(t *testing.T) {
	replayAdmissionSplitFixture(t, "js-issue2079-d12ba56bc6bd394e")
}

func TestAdmissionSplitJS2079OperatorMatchesPinnedC(t *testing.T) {
	replayAdmissionSplitFixture(t, "js-issue2079-ed2ddbccad41466f")
}

func TestAdmissionSplitPythonTupleMatchesPinnedC(t *testing.T) {
	replayAdmissionSplitFixture(t, "python-tuple-d53a7b624213ccd4")
}

func TestAdmissionSplitSwiftCallMatchesPinnedC(t *testing.T) {
	replayAdmissionSplitFixture(t, "swift-call-2d2632a6f1e90b03")
}
