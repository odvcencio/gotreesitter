package overlay

import (
	"bytes"
	"math/rand"
	"os"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

func readHunkFixture(tb testing.TB, file string) []byte {
	tb.Helper()
	data, err := os.ReadFile("../testdata/incremental_gate/" + file)
	if err != nil {
		tb.Fatalf("read fixture %s: %v", file, err)
	}
	return data
}

func replaceHunkSpan(source []byte, start, end int, text string) []byte {
	out := make([]byte, 0, len(source)-(end-start)+len(text))
	out = append(out, source[:start]...)
	out = append(out, text...)
	out = append(out, source[end:]...)
	return out
}

// findNodeStart walks tree looking for a node of the given type whose
// start byte is start.
func findNodeStart(tree *gotreesitter.Tree, lang *gotreesitter.Language, typeName string, start uint32) *gotreesitter.Node {
	root := tree.RootNode()
	if root == nil {
		return nil
	}
	stack := []*gotreesitter.Node{root}
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if node == nil {
			continue
		}
		if node.Type(lang) == typeName && node.StartByte() == start {
			return node
		}
		for i := node.ChildCount() - 1; i >= 0; i-- {
			stack = append(stack, node.Child(i))
		}
	}
	return nil
}

func TestMultiHunkReusesBetweenHunks(t *testing.T) {
	lang := grammars.GoLanguage()
	source := readHunkFixture(t, "go_print.go")

	// Change one line near the top and one line near the bottom:
	// rename the first function and a method at the end of the file.
	topIdx := bytes.Index(source, []byte("func FormatString("))
	bottomIdx := bytes.Index(source, []byte(") doPrintln("))
	if topIdx < 0 || bottomIdx < 0 {
		t.Fatalf("fixture does not contain the expected declarations")
	}
	topStart := topIdx + len("func ")
	bottomStart := bottomIdx + len(") ")
	edited := replaceHunkSpan(source, bottomStart, bottomStart+len("doPrintln"), "doPrintlnLongerOverlayName")
	edited = replaceHunkSpan(edited, topStart, topStart+len("FormatString"), "FormatStringLongerOverlayName")

	// The Fprintf declaration lies between the two changes. In the
	// edited file its start is shifted by the top rename only.
	midStart := bytes.Index(edited, []byte("func Fprintf("))
	if midStart < 0 {
		t.Fatalf("edited fixture does not contain Fprintf")
	}

	parser := gotreesitter.NewParser(lang)
	baseTree, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("base parse: %v", err)
	}
	defer baseTree.Release()

	hunks := spanEdits(source, edited)
	if len(hunks) != 2 {
		t.Fatalf("spanEdits: got %d hunks %+v, want 2", len(hunks), hunks)
	}

	// Single span edit (the old behaviour).
	singleCopy := baseTree.Copy()
	if singleCopy == nil {
		t.Fatalf("base Copy for single edit returned nil")
	}
	singleCopy.Edit(spanEdit(source, edited))
	singleTree, singleProfile, err := parser.ParseIncrementalProfiled(edited, singleCopy)
	if err != nil {
		t.Fatalf("single-edit incremental parse: %v", err)
	}
	if singleTree == nil {
		t.Fatalf("single-edit incremental parse returned a nil tree")
	}
	singleTree.Release()
	singleCopy.Release()

	// The same change as separate hunks, applied last to first.
	multiCopy := baseTree.Copy()
	if multiCopy == nil {
		t.Fatalf("base Copy for hunks returned nil")
	}
	edits, _ := hunkInputEdits(source, edited, hunks)
	for i := len(edits) - 1; i >= 0; i-- {
		multiCopy.Edit(edits[i])
	}
	midNode := findNodeStart(multiCopy, lang, "function_declaration", uint32(midStart))
	if midNode == nil {
		t.Fatalf("edited copy has no function_declaration starting at %d", midStart)
	}
	if midNode.HasChanges() {
		t.Fatalf("function_declaration between the hunks has changes in the edited copy")
	}
	multiTree, multiProfile, err := parser.ParseIncrementalProfiled(edited, multiCopy)
	if err != nil {
		multiCopy.Release()
		t.Fatalf("multi-hunk incremental parse: %v", err)
	}
	if multiTree == nil {
		multiCopy.Release()
		t.Fatalf("multi-hunk incremental parse returned a nil tree")
	}
	multiTree.Release()
	multiCopy.Release()

	if multiProfile.ReusedBytes <= singleProfile.ReusedBytes {
		t.Fatalf("multi-hunk parse did not reuse more between the hunks: hunks ReusedBytes=%d (%+v), single span ReusedBytes=%d (%+v)",
			multiProfile.ReusedBytes, multiProfile, singleProfile.ReusedBytes, singleProfile)
	}
}

// TestChangedRangesLazyAndCached: Tree on a derived view does not
// compute the per-hunk leaf contributions; the first ChangedRanges
// call computes and caches them, later calls return the same ranges,
// and a second identical view that asks for ChangedRanges before
// Tree reports the same ranges.
func TestChangedRangesLazyAndCached(t *testing.T) {
	lang := grammars.GoLanguage()
	source := readHunkFixture(t, "go_print.go")
	name := "go_print.go"
	idx := bytes.Index(source, []byte("func FormatString"))
	if idx < 0 {
		t.Fatalf("fixture does not contain FormatString")
	}
	idx += len("func ")
	edited := replaceHunkSpan(source, idx, idx+len("FormatString"), "FormatStringLongerOverlayName")

	base := New()
	defer base.Close()
	if err := base.Put(name, Document{Language: lang, Source: source}); err != nil {
		t.Fatalf("base Put: %v", err)
	}

	child, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	defer child.Close()
	if err := child.Put(name, Document{Language: lang, Source: edited}); err != nil {
		t.Fatalf("child Put: %v", err)
	}
	if _, err := child.Tree(name); err != nil {
		t.Fatalf("child Tree: %v", err)
	}
	_, ent := child.lookupEntry(name)
	if ent == nil {
		t.Fatalf("child entry missing after Tree")
	}
	ent.mu.Lock()
	lazy := !ent.rangesComputed && len(ent.hunks) > 0 && ent.baseEnt != nil
	ent.mu.Unlock()
	if !lazy {
		t.Fatalf("Tree computed changed ranges eagerly or dropped the hunk/base state needed to compute them lazily")
	}

	first, err := child.ChangedRanges(name)
	if err != nil {
		t.Fatalf("child ChangedRanges: %v", err)
	}
	if len(first) == 0 {
		t.Fatalf("renamed identifier: ChangedRanges is empty")
	}
	second, err := child.ChangedRanges(name)
	if err != nil {
		t.Fatalf("child ChangedRanges again: %v", err)
	}
	if !rangesEqualForTest(first, second) {
		t.Fatalf("cached ChangedRanges differ: first %v, second %v", first, second)
	}

	other, err := base.Fork()
	if err != nil {
		t.Fatalf("Fork other: %v", err)
	}
	defer other.Close()
	if err := other.Put(name, Document{Language: lang, Source: edited}); err != nil {
		t.Fatalf("other Put: %v", err)
	}
	beforeTree, err := other.ChangedRanges(name)
	if err != nil {
		t.Fatalf("other ChangedRanges before Tree: %v", err)
	}
	if !rangesEqualForTest(first, beforeTree) {
		t.Fatalf("ChangedRanges before Tree differs: tree-first %v, ranges-first %v", first, beforeTree)
	}
}

func rangesEqualForTest(a, b []gotreesitter.Range) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// fullWalkLeaves is the plain reference walk for
// TestLeafCollectionMatchesFullWalk: it visits every node and keeps
// the leaves touching the closed interval [a,b].
func fullWalkLeaves(tree *gotreesitter.Tree, a, b int) []leafInfo {
	root := tree.RootNode()
	if root == nil {
		return nil
	}
	lo, hi := uint32(a), uint32(b)
	var out []leafInfo
	stack := []*gotreesitter.Node{root}
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if node == nil {
			continue
		}
		if node.ChildCount() == 0 {
			if leafTouchesClosed(node.StartByte(), node.EndByte(), lo, hi) {
				out = append(out, leafInfo{
					symbol:     node.Symbol(),
					startByte:  node.StartByte(),
					endByte:    node.EndByte(),
					startPoint: node.StartPoint(),
					endPoint:   node.EndPoint(),
				})
			}
			continue
		}
		for i := node.ChildCount() - 1; i >= 0; i-- {
			stack = append(stack, node.Child(i))
		}
	}
	return out
}

// TestLeafCollectionMatchesFullWalk: for 200 deterministic random
// closed intervals per fixture, the pruning collection returns
// exactly the leaves a plain full walk selects.
func TestLeafCollectionMatchesFullWalk(t *testing.T) {
	fixtures := []struct {
		file string
		lang *gotreesitter.Language
	}{
		{"go_print.go", grammars.GoLanguage()},
		{"python_setup.py", grammars.PythonLanguage()},
	}
	rng := rand.New(rand.NewSource(42))
	for _, fx := range fixtures {
		source := readHunkFixture(t, fx.file)
		parser := gotreesitter.NewParser(fx.lang)
		tree, err := parser.Parse(source)
		if err != nil {
			t.Fatalf("%s: fresh parse: %v", fx.file, err)
		}
		for iter := 0; iter < 200; iter++ {
			a := rng.Intn(len(source) + 1)
			b := rng.Intn(len(source) + 1)
			if a > b {
				a, b = b, a
			}
			got, overflow := collectLeaves(tree, a, b)
			want := fullWalkLeaves(tree, a, b)
			if overflow {
				if len(want) <= maxLeavesPerHunk {
					t.Fatalf("%s [%d,%d]: collection overflowed at %d leaves", fx.file, a, b, len(want))
				}
				continue
			}
			if len(want) > maxLeavesPerHunk {
				t.Fatalf("%s [%d,%d]: %d leaves touched, want overflow", fx.file, a, b, len(want))
			}
			if len(got) != len(want) {
				t.Fatalf("%s [%d,%d]: got %d leaves, want %d", fx.file, a, b, len(got), len(want))
			}
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("%s [%d,%d]: leaf %d got %+v, want %+v", fx.file, a, b, i, got[i], want[i])
				}
			}
		}
		tree.Release()
	}
}
