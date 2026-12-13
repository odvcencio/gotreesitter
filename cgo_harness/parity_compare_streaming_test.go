//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// TestCompareNodesNilFails pins the pre-snapshot behaviour of compareNodes:
// passing nil nodes failed (snapshotGo panicked on a nil Go node). The
// streaming walk must keep failing on nil input -- with an appended error
// rather than a panic -- instead of silently passing on (nil, nil).
func TestCompareNodesNilFails(t *testing.T) {
	var errs []string
	compareNodes(nil, nil, nil, "root", &errs)
	if len(errs) == 0 {
		t.Fatalf("compareNodes(nil, nil) appended no error; nil input must fail")
	}
}

func parseParityPairForCompare(t *testing.T, langName string, goSrc, cSrc []byte) (*gotreesitter.Tree, *gotreesitter.Language, *sitter.Tree) {
	t.Helper()
	goTree, goLang, err := parseWithGo(parityCase{name: langName, source: string(goSrc)}, goSrc, nil)
	if err != nil {
		t.Fatalf("parseWithGo %s: %v", langName, err)
	}
	t.Cleanup(func() { releaseGoTree(goTree) })

	cLang, err := ParityCLanguage(langName)
	if err != nil {
		t.Fatalf("ParityCLanguage %s: %v", langName, err)
	}
	cParser := sitter.NewParser()
	t.Cleanup(func() { cParser.Close() })
	if err := cParser.SetLanguage(cLang); err != nil {
		t.Fatalf("C parser SetLanguage %s: %v", langName, err)
	}
	cTree := cParser.Parse(cSrc, nil)
	if cTree == nil || cTree.RootNode() == nil {
		t.Fatalf("C parse %s returned nil tree", langName)
	}
	t.Cleanup(func() { cTree.Close() })
	return goTree, goLang, cTree
}

func countGoNodesForCompare(n *gotreesitter.Node) int {
	if n == nil {
		return 0
	}
	count := 1
	for i := 0; i < n.ChildCount(); i++ {
		count += countGoNodesForCompare(n.Child(i))
	}
	return count
}

// TestCompareNodesStreamingStopsAtFirstChildMismatch pins the streaming
// compareNodes walk: on a ChildCount mismatch at the root's first child it
// returns from that child without walking the rest of the tree. The visit
// hook counts node pairs the streaming walk actually reaches; the snapshot
// walk visited every node in both trees while building the snapshots,
// before comparing anything.
func TestCompareNodesStreamingStopsAtFirstChildMismatch(t *testing.T) {
	// JSON document -> array is the root's first (only) child. The Go
	// array has many element children; the C array is empty, so the
	// ChildCount mismatch is detected at that first child.
	goTree, goLang, cTree := parseParityPairForCompare(t, "json", []byte("[1, 2, 3, 4, 5, 6, 7, 8]"), []byte("[]"))
	total := countGoNodesForCompare(goTree.RootNode())
	if total < 8 {
		t.Fatalf("test fixture too small: Go tree has %d nodes, want at least 8", total)
	}

	visits := 0
	parityCompareVisitHook = func() { visits++ }
	defer func() { parityCompareVisitHook = nil }()

	var errs []string
	compareNodes(goTree.RootNode(), goLang, cTree.RootNode(), "root", &errs)
	if len(errs) == 0 {
		t.Fatalf("compareNodes reported no divergence for mismatched JSON arrays")
	}
	foundChildCount := false
	for _, e := range errs {
		if strings.Contains(e, "ChildCount") {
			foundChildCount = true
		}
	}
	if !foundChildCount {
		t.Fatalf("compareNodes errs = %v, want a ChildCount mismatch", errs)
	}
	if visits > 2 || visits >= total {
		t.Fatalf("compareNodes visited %d node pairs (Go tree has %d nodes); want at most the root and its first child before stopping at the ChildCount mismatch", visits, total)
	}
}

// TestCompareNodesStreamingMatchesSnapshotMessages pins that the streaming
// walk produces exactly the snapshot walk's messages for the same pair.
func TestCompareNodesStreamingMatchesSnapshotMessages(t *testing.T) {
	goTree, goLang, cTree := parseParityPairForCompare(t, "json", []byte("[1, 2, 3]"), []byte("[]"))

	var streamingErrs []string
	compareNodesWithHasError(goTree.RootNode(), goLang, cTree.RootNode(), "root", false, &streamingErrs)

	var snapshotErrs []string
	compareSnapshotTrees(paritySnapshotTreeGo(goTree.RootNode(), goLang), paritySnapshotTreeC(cTree.RootNode()), "root", false, "go", "c", &snapshotErrs)

	if len(streamingErrs) != len(snapshotErrs) {
		t.Fatalf("streaming errs = %v, snapshot errs = %v, want identical", streamingErrs, snapshotErrs)
	}
	for i := range streamingErrs {
		if streamingErrs[i] != snapshotErrs[i] {
			t.Fatalf("streaming errs = %v, snapshot errs = %v, want identical", streamingErrs, snapshotErrs)
		}
	}
}

// TestCompareGoNodesStreamingMatchesSnapshotMessages pins the same
// message equivalence for the Go-vs-Go streaming walk.
func TestCompareGoNodesStreamingMatchesSnapshotMessages(t *testing.T) {
	leftTree, lang, err := parseWithGo(parityCase{name: "json", source: "[1, 2, 3]"}, []byte("[1, 2, 3]"), nil)
	if err != nil {
		t.Fatalf("parseWithGo left: %v", err)
	}
	defer releaseGoTree(leftTree)
	rightTree, _, err := parseWithGo(parityCase{name: "json", source: "[]"}, []byte("[]"), nil)
	if err != nil {
		t.Fatalf("parseWithGo right: %v", err)
	}
	defer releaseGoTree(rightTree)

	var streamingErrs []string
	compareGoNodesWithHasError(leftTree.RootNode(), lang, rightTree.RootNode(), "root", true, &streamingErrs)

	var snapshotErrs []string
	compareSnapshotTrees(paritySnapshotTreeGo(leftTree.RootNode(), lang), paritySnapshotTreeGo(rightTree.RootNode(), lang), "root", true, "left", "right", &snapshotErrs)

	if len(streamingErrs) != len(snapshotErrs) {
		t.Fatalf("streaming errs = %v, snapshot errs = %v, want identical", streamingErrs, snapshotErrs)
	}
	for i := range streamingErrs {
		if streamingErrs[i] != snapshotErrs[i] {
			t.Fatalf("streaming errs = %v, snapshot errs = %v, want identical", streamingErrs, snapshotErrs)
		}
	}
}

// TestParityD8DigestsMatchSnapshotDigests pins that the streaming D8 digest
// walks hash exactly what the snapshot digest hashes.
func TestParityD8DigestsMatchSnapshotDigests(t *testing.T) {
	goTree, goLang, cTree := parseParityPairForCompare(t, "json", []byte("[1, 2, 3]"), []byte("[1, 2, 3]"))

	if got, want := parityD8GoDigest(goTree, goLang), parityD8SnapshotDigest(paritySnapshotTreeGo(goTree.RootNode(), goLang)); got != want {
		t.Fatalf("parityD8GoDigest = %s, snapshot digest = %s, want identical", got, want)
	}
	if got, want := parityD8CDigest(cTree), parityD8SnapshotDigest(paritySnapshotTreeC(cTree.RootNode())); got != want {
		t.Fatalf("parityD8CDigest = %s, snapshot digest = %s, want identical", got, want)
	}
}
