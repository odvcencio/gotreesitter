package gotreesitter

import (
	"bytes"
	"fmt"
	"reflect"
	"testing"
	"time"
	"unsafe"

	"github.com/odvcencio/gotreesitter/internal/diag"
	"github.com/odvcencio/gotreesitter/internal/incr"
)

func TestLanguageBlobRoundTripDoesNotTransferAuthority(t *testing.T) {
	language := buildArithmeticLanguage()
	language.SmallSourceReuseAuthority = incr.NewReuseAuthorityGrant(language)
	blob, err := EncodeLanguageBlob(language)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadLanguage(blob)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.SmallSourceReuseAuthority != nil && loaded.SmallSourceReuseAuthority.Matches(loaded) {
		t.Fatal("decoded language acquired the original authority")
	}
	if !language.SmallSourceReuseAuthority.Matches(language) {
		t.Fatal("encoding revoked the original authority")
	}
}

func TestParseIncrementalNilTreeMatchesFresh(t *testing.T) {
	lang := buildArithmeticLanguage()
	source := []byte("1+2+3")
	for _, profiled := range []bool{false, true} {
		parser := NewParser(lang)
		parser.SetAdmissionCandidateRoute(false)
		var tree *Tree
		var err error
		if profiled {
			var profile IncrementalParseProfile
			tree, profile, err = parser.ParseIncrementalProfiled(source, nil)
			if profile.OldTreeReuseRoute || profile.ReusedSubtrees != 0 {
				t.Fatalf("nil old tree reported reuse: %+v", profile)
			}
		} else {
			tree, err = parser.ParseIncremental(source, nil)
		}
		if err != nil || tree == nil {
			t.Fatalf("profiled=%t tree=%v error=%v", profiled, tree, err)
		}
		fresh := mustParse(t, NewParser(lang), source)
		if !incrementalTreesStructurallyEqual(tree, fresh, lang) {
			t.Fatalf("profiled=%t incremental differs from fresh", profiled)
		}
		fresh.Release()
		tree.Release()
	}
}

func TestLegacyReuseTokenInvariantClearsLookaheadChanges(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	parser.SetAdmissionCandidateRoute(false)
	tree := mustParse(t, parser, []byte("1+2+3"))
	defer func() { tree.Release() }()
	for _, source := range [][]byte{[]byte("1+4+3"), []byte("1+2+3")} {
		tree.Edit(InputEdit{StartByte: 2, OldEndByte: 3, NewEndByte: 3,
			StartPoint: Point{Column: 2}, OldEndPoint: Point{Column: 3}, NewEndPoint: Point{Column: 3}})
		next, profile, err := parser.ParseIncrementalProfiled(source, tree)
		if err != nil {
			t.Fatal(err)
		}
		if profile.NewNodesAllocated != 0 || profile.ReusedBytes != uint64(len(source)) {
			t.Fatalf("token-invariant edit lost its shortcut: %+v", profile)
		}
		assertTreeHasNoDirtyNodes(t, next.RootNode())
		fresh := mustParse(t, NewParser(lang), source)
		if !incrementalTreesStructurallyEqual(next, fresh, lang) {
			t.Fatal("token-invariant edit differs from fresh")
		}
		fresh.Release()
		tree.Release()
		tree = next
	}
}

func TestTreeEditShiftsNodes(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)

	// Parse "1+2"
	tree := mustParse(t, parser, []byte("1+2"))
	root := tree.RootNode()
	if root == nil {
		t.Fatal("nil root")
	}

	// Simulate inserting "0" before "1": "01+2"
	// Edit: at byte 0, old end 0, new end 1 (inserted 1 byte)
	tree.Edit(InputEdit{
		StartByte:   0,
		OldEndByte:  0,
		NewEndByte:  1,
		StartPoint:  Point{0, 0},
		OldEndPoint: Point{0, 0},
		NewEndPoint: Point{0, 1},
	})

	// After edit, the root's end should shift by 1.
	if root.EndByte() != 4 {
		t.Errorf("root EndByte after edit = %d, want 4", root.EndByte())
	}

	// The edit should be recorded.
	if len(tree.Edits()) != 1 {
		t.Fatalf("expected 1 edit recorded, got %d", len(tree.Edits()))
	}
}

func TestParseIncremental(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)

	// Parse "1+2"
	tree := mustParse(t, parser, []byte("1+2"))

	// Edit: change to "1+3"
	tree.Edit(InputEdit{
		StartByte:   2,
		OldEndByte:  3,
		NewEndByte:  3,
		StartPoint:  Point{0, 2},
		OldEndPoint: Point{0, 3},
		NewEndPoint: Point{0, 3},
	})

	// Incremental re-parse with new source.
	newTree := mustParseIncremental(t, parser, []byte("1+3"), tree)
	root := newTree.RootNode()
	if root == nil {
		t.Fatal("incremental parse returned nil root")
	}

	// Should have the same structure: expression(expression(NUMBER), +, NUMBER)
	if root.ChildCount() != 3 {
		t.Fatalf("root child count = %d, want 3", root.ChildCount())
	}

	num := root.Child(2)
	if num.Text(newTree.Source()) != "3" {
		t.Errorf("changed NUMBER text = %q, want %q", num.Text(newTree.Source()), "3")
	}
}

func TestHighlightIncremental(t *testing.T) {
	lang := buildArithmeticLanguage()

	// Simple highlight query: capture NUMBER nodes.
	h, err := NewHighlighter(lang, `(NUMBER) @number`)
	if err != nil {
		t.Fatal(err)
	}

	// Initial highlight.
	source1 := []byte("1+2")
	ranges1 := h.Highlight(source1)
	if len(ranges1) < 2 {
		t.Fatalf("expected at least 2 highlight ranges, got %d", len(ranges1))
	}

	// Parse for incremental use.
	parser := NewParser(lang)
	tree := mustParse(t, parser, source1)

	// Edit: "1+2" -> "1+3"
	tree.Edit(InputEdit{
		StartByte:   2,
		OldEndByte:  3,
		NewEndByte:  3,
		StartPoint:  Point{0, 2},
		OldEndPoint: Point{0, 3},
		NewEndPoint: Point{0, 3},
	})

	source2 := []byte("1+3")
	ranges2, newTree := h.HighlightIncremental(source2, tree)
	if newTree == nil {
		t.Fatal("HighlightIncremental returned nil tree")
	}

	// Should still have at least 2 number ranges.
	if len(ranges2) < 2 {
		t.Fatalf("expected at least 2 incremental highlight ranges, got %d", len(ranges2))
	}

	// Verify the captures are "number".
	for _, r := range ranges2 {
		if r.Capture != "number" {
			t.Errorf("unexpected capture %q, want %q", r.Capture, "number")
		}
	}
}

func TestParseIncrementalReusesUnchangedLeaf(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	// Exercise ordinary production reuse and its borrowed arena ownership.
	parser.SetAdmissionCandidateRoute(false)

	oldSource := []byte("1+2+3")
	tree := mustParse(t, parser, oldSource)
	root := tree.RootNode()
	if root == nil {
		t.Fatal("initial parse returned nil root")
	}
	oldRight := root.Child(2)
	if oldRight == nil {
		t.Fatal("missing right child in initial tree")
	}

	// Edit the middle number: "1+2+3" -> "1+4+3"
	tree.Edit(InputEdit{
		StartByte:   2,
		OldEndByte:  3,
		NewEndByte:  3,
		StartPoint:  Point{0, 2},
		OldEndPoint: Point{0, 3},
		NewEndPoint: Point{0, 3},
	})

	newSource := []byte("1+4+3")
	newTree := mustParseIncremental(t, parser, newSource, tree)
	newRoot := newTree.RootNode()
	if newRoot == nil {
		t.Fatal("incremental parse returned nil root")
	}
	newRight := newRoot.Child(2)
	if newRight == nil {
		t.Fatal("missing right child in incremental tree")
	}

	if newRight != oldRight {
		t.Fatal("expected unchanged right leaf node to be reused")
	}
	if got := newRight.Text(newTree.Source()); got != "3" {
		t.Fatalf("reused leaf text = %q, want %q", got, "3")
	}
	assertTreeHasNoDirtyNodes(t, newRoot)
}

func TestTreeEditTracksEditedLeafHint(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)

	tree := mustParse(t, parser, []byte("1+2+3"))
	root := tree.RootNode()
	if root == nil {
		t.Fatal("initial parse returned nil root")
	}
	mid := root.DescendantForByteRange(2, 3)
	if mid == nil {
		t.Fatal("missing edited leaf in initial tree")
	}

	tree.Edit(InputEdit{
		StartByte:   2,
		OldEndByte:  3,
		NewEndByte:  3,
		StartPoint:  Point{0, 2},
		OldEndPoint: Point{0, 3},
		NewEndPoint: Point{0, 3},
	})

	if tree.lastEditedLeaf == nil {
		t.Fatal("expected lastEditedLeaf to be tracked")
	}
	if tree.lastEditedLeaf != mid {
		t.Fatal("expected lastEditedLeaf to point at edited leaf")
	}
}

func TestParseIncrementalReusesRootWhenUnchanged(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)

	source := []byte("1+2")
	tree := mustParse(t, parser, source)
	if tree.RootNode() == nil {
		t.Fatal("initial parse returned nil root")
	}

	// No edits: incremental parse should be able to reuse the whole root subtree.
	newTree := mustParseIncremental(t, parser, source, tree)
	if newTree.RootNode() == nil {
		t.Fatal("incremental parse returned nil root")
	}

	if newTree.RootNode() != tree.RootNode() {
		t.Fatal("expected root node to be reused when there are no edits")
	}
}

func TestParseIncrementalReusesRootAfterUndo(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	// Pin to production: a compact-materialized base tree is hard-barred from
	// incremental reuse (decision 0008), so the reuse assertion needs a
	// production base tree. Reuse-bar lift is the follow-on campaign.
	parser.SetAdmissionCandidateRoute(false)

	source := []byte("1+2+3")
	tree := mustParse(t, parser, source)
	oldRoot := tree.RootNode()
	if oldRoot == nil {
		t.Fatal("initial parse returned nil root")
	}

	// Edit and undo before reparsing: "1+2+3" -> "1+4+3" -> "1+2+3".
	edit := InputEdit{
		StartByte:   2,
		OldEndByte:  3,
		NewEndByte:  3,
		StartPoint:  Point{0, 2},
		OldEndPoint: Point{0, 3},
		NewEndPoint: Point{0, 3},
	}
	tree.Edit(edit)
	tree.Edit(edit)

	newTree := mustParseIncremental(t, parser, source, tree)
	if newTree.RootNode() == nil {
		t.Fatal("incremental parse returned nil root")
	}
	if newTree.RootNode() != oldRoot {
		t.Fatal("expected root node to be reused after undo")
	}
	if newTree.RootNode().dirty() {
		t.Fatal("expected reused root to have dirty flag cleared after undo reuse")
	}
}

func TestTreeEditNodesAfterEdit(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)

	tree := mustParse(t, parser, []byte("1+2+3"))
	root := tree.RootNode()
	if root == nil {
		t.Fatal("nil root")
	}

	origEnd := root.EndByte()

	// Delete the "+3" at end: "1+2+3" -> "1+2"
	// Edit: start=3, oldEnd=5, newEnd=3
	tree.Edit(InputEdit{
		StartByte:   3,
		OldEndByte:  5,
		NewEndByte:  3,
		StartPoint:  Point{0, 3},
		OldEndPoint: Point{0, 5},
		NewEndPoint: Point{0, 3},
	})

	// Root should shrink.
	if root.EndByte() != 3 {
		t.Errorf("root EndByte after deletion = %d, want 3 (was %d)", root.EndByte(), origEnd)
	}
}

func TestParseIncrementalReleaseKeepsBorrowedNodesAlive(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	// Exercise distinct primary and borrowed arenas in the legacy reparse.
	parser.SetAdmissionCandidateRoute(false)

	oldSrc := []byte("1+2+3")
	oldTree := mustParse(t, parser, oldSrc)
	oldRoot := oldTree.RootNode()
	if oldRoot == nil {
		t.Fatal("initial parse returned nil root")
	}
	oldRight := oldRoot.Child(2)
	if oldRight == nil {
		t.Fatal("missing right leaf in initial tree")
	}
	oldArena := oldRight.ownerArena
	if oldArena == nil {
		t.Fatal("expected reused leaf to have an owning arena")
	}

	// Change width so whole-tree token-invariant reuse cannot bypass this test.
	oldTree.Edit(InputEdit{
		StartByte:   2,
		OldEndByte:  3,
		NewEndByte:  4,
		StartPoint:  Point{0, 2},
		OldEndPoint: Point{0, 3},
		NewEndPoint: Point{0, 4},
	})

	newSrc := []byte("1+44+3")
	newTree := mustParseIncremental(t, parser, newSrc, oldTree)
	newRight := newTree.RootNode().Child(2)
	if newRight == nil {
		t.Fatal("missing right leaf in incremental tree")
	}
	if newRight != oldRight {
		t.Fatal("expected right leaf to be reused")
	}
	if oldArena.refs.Load() < 2 {
		t.Fatalf("expected borrowed arena to be retained by new tree, refs=%d", oldArena.refs.Load())
	}
	if newTree.arena == nil || newTree.arena == oldArena || newTree.RootNode() == oldRoot {
		t.Fatal("expected the reparse to allocate a new primary arena and root")
	}
	if len(newTree.borrowedArena) != 1 || newTree.borrowedArena[0] != oldArena {
		t.Fatalf("expected the reused leaf arena as the sole borrowed owner, got %v", newTree.borrowedArena)
	}
	fresh := mustParse(t, parser, newSrc)
	defer fresh.Release()
	assertReleaseRootTreeEqual(t, newTree.RootNode(), fresh.RootNode(), lang)

	oldTree.Release()
	oldTree.Release() // idempotent
	if oldArena.refs.Load() < 1 {
		t.Fatalf("borrowed arena refcount dropped too far after old tree release: %d", oldArena.refs.Load())
	}

	// Force arena churn to validate that borrowed nodes are retained correctly.
	for i := 0; i < 2000; i++ {
		tmp := mustParse(t, parser, []byte("7+8"))
		if tmp.RootNode() == nil {
			t.Fatalf("tmp parse %d returned nil root", i)
		}
		tmp.Release()
	}

	if got := newRight.Text(newTree.Source()); got != "3" {
		t.Fatalf("reused right leaf text after old release = %q, want %q", got, "3")
	}

	newTree.Release()
	newTree.Release() // idempotent
	if oldArena.refs.Load() != 0 {
		t.Fatalf("borrowed arena should be fully released after new tree release, refs=%d", oldArena.refs.Load())
	}
}

func TestParseReuseStateRetainsTransitiveBorrowedArenaLifecycle(t *testing.T) {
	inherited := acquireNodeArena(arenaClassFull)
	child := newLeafNodeInArena(inherited, 1, true, 0, 1, Point{}, Point{Column: 1})
	oldest := newTreeWithArenas(child, []byte("x"), nil, inherited, nil)

	direct := acquireNodeArena(arenaClassIncremental)
	parent := newParentNodeInArena(direct, 2, true, []*Node{child}, nil, 0)
	inherited.Retain()
	old := newTreeWithArenas(parent, []byte("x"), nil, direct, []*nodeArena{inherited})

	primary := acquireNodeArena(arenaClassIncremental)
	state := parseReuseState{}
	state.markReused(parent, primary)
	newest := newTreeWithArenas(parent, []byte("x"), nil, primary, state.retainBorrowed(primary))
	if len(newest.borrowedArena) != 2 {
		t.Fatalf("newest tree borrowed arenas=%d, want two reachable owners", len(newest.borrowedArena))
	}

	oldest.Release()
	old.Release()
	if got := child.EndByte(); got != 1 {
		t.Fatalf("transitively borrowed child end byte=%d after prior releases, want 1", got)
	}
	if got := child.Type(&Language{SymbolNames: []string{"EOF", "child"}}); got != "child" {
		t.Fatalf("transitively borrowed child type=%q after prior releases, want child", got)
	}
	if direct.refs.Load() != 1 || inherited.refs.Load() != 1 {
		t.Fatalf("newest tree refs direct=%d inherited=%d, want 1/1", direct.refs.Load(), inherited.refs.Load())
	}

	newest.Release()
	if direct.refs.Load() != 0 || inherited.refs.Load() != 0 || primary.refs.Load() != 0 {
		t.Fatalf("released refs direct=%d inherited=%d primary=%d, want 0/0/0", direct.refs.Load(), inherited.refs.Load(), primary.refs.Load())
	}
}

func assertTreeHasNoDirtyNodes(t *testing.T, root *Node) {
	t.Helper()
	if root == nil {
		return
	}
	stack := []*Node{root}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if n.dirty() {
			t.Fatalf("found dirty node sym=%d at [%d,%d)", n.symbol, n.startByte, n.endByte)
		}
		for i := len(n.children) - 1; i >= 0; i-- {
			if child := n.children[i]; child != nil {
				stack = append(stack, child)
			}
		}
	}
}

func TestTryReuseSubtreeReusesFirstEligibleNonLeafCandidate(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	oldSource := []byte("1+2+3+4")
	newSource := []byte("9+2+3+4")
	oldTree := mustParse(t, parser, oldSource)

	var reuseScratch reuseScratch
	reuse := (&reuseCursor{}).reset(oldTree, newSource, &reuseScratch)
	if reuse == nil {
		t.Fatal("reuse cursor reset returned nil")
	}

	var entryScratch glrEntryScratch
	var gssScratch gssScratch
	stack := newGLRStackWithScratch(lang.InitialState, &entryScratch)

	// Force the non-leaf fallback path by using a non-matching lookahead symbol.
	lookahead := Token{
		Symbol:     2,
		StartByte:  0,
		EndByte:    1,
		StartPoint: Point{Row: 0, Column: 0},
		EndPoint:   Point{Row: 0, Column: 1},
	}
	candidates := reuse.candidates(lookahead.StartByte)
	var expected *Node
	var expectedState StateID
	var expectedSpan uint32
	for _, n := range candidates {
		if n == nil || n.ChildCount() == 0 || n.Parent() == nil {
			continue
		}
		span := n.EndByte() - n.StartByte()
		if span == 0 || span > 2048 {
			continue
		}
		if _, ok := parser.reuseTargetState(stack.top().state, n, lookahead); !ok {
			continue
		}
		expected = n
		expectedState, _ = parser.reuseTargetState(stack.top().state, n, lookahead)
		expectedSpan = span
		break
	}
	if expected == nil {
		t.Fatal("expected at least one eligible non-leaf reuse candidate")
	}

	ts := &stubTokenSource{
		tokens: []Token{
			{Symbol: 2, StartByte: expected.EndByte(), EndByte: expected.EndByte() + 1},
			{Symbol: 0, StartByte: uint32(len(newSource)), EndByte: uint32(len(newSource))},
		},
	}
	nextTok, reusedBytes, ok := parser.tryReuseSubtree(&stack, lookahead, ts, reuse, &entryScratch, &gssScratch)
	if !ok {
		t.Fatal("expected non-leaf fallback reuse to succeed")
	}
	if stackEntryNode(stack.top()) != expected {
		got := stackEntryNode(stack.top())
		if got == nil {
			t.Fatalf("reused wrong non-leaf candidate: got nil want span=%d", expectedSpan)
		}
		t.Fatalf("reused wrong non-leaf candidate: got span=%d want span=%d", got.EndByte()-got.StartByte(), expectedSpan)
	}
	if stack.top().state != expectedState {
		t.Fatalf("stack top state = %d, want %d", stack.top().state, expectedState)
	}
	if reusedBytes != expectedSpan {
		t.Fatalf("reusedBytes = %d, want %d", reusedBytes, expectedSpan)
	}
	if nextTok.StartByte < expected.EndByte() {
		t.Fatalf("next token did not advance past reused subtree: next=%d reusedEnd=%d", nextTok.StartByte, expected.EndByte())
	}
}

func TestReuseNodePreservesFreshDynamicPrecedenceSelection(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)

	// Fresh reductions credit their dynamic precedence directly to the stack.
	// Give the fresh lineage the later branch order so an exact score tie must
	// select the incremental lineage below; without reuseNode restoring the
	// subtree's cumulative credit, the fresh lineage wins on score instead.
	var freshEntries glrEntryScratch
	var freshGSS gssScratch
	reducedSubtree := func() *Node {
		leaf := NewLeafNode(1, true, 0, 1, Point{}, Point{Column: 1})
		parent := NewParentNode(3, true, []*Node{leaf}, nil, 0)
		parent.dynamicPrecedence = 7
		return parent
	}
	freshNode := reducedSubtree()
	fresh := newGLRStackWithScratch(lang.InitialState, &freshEntries)
	fresh.branchOrder = 2
	parser.pushStackNode(&fresh, 1, freshNode, &freshEntries, &freshGSS)
	var reduced bool
	markReduceApplied(&fresh, ParseAction{DynamicPrecedence: 7}, &reduced)
	if !reduced {
		t.Fatal("fresh reduction was not recorded")
	}

	var incrementalEntries glrEntryScratch
	var incrementalGSS gssScratch
	reusedNode := reducedSubtree()
	incremental := newGLRStackWithScratch(lang.InitialState, &incrementalEntries)
	incremental.branchOrder = 1
	_, reusedBytes, ok := reuseNode(
		parser,
		&incremental,
		reusedNode,
		1,
		lang.InitialState,
		Token{},
		nil,
		&reuseCursor{sourceLen: 1},
		&incrementalEntries,
		&incrementalGSS,
		externalScannerCheckpointRef{},
	)
	if !ok || reusedBytes != 1 {
		t.Fatalf("reuseNode = (bytes=%d, ok=%v), want (1, true)", reusedBytes, ok)
	}
	stacks := []glrStack{fresh, incremental}
	parser.promotePrimaryStack(stacks)
	if got := stackEntryNode(stacks[0].top()); got != reusedNode {
		t.Fatalf("fresh/incremental score skew changed the selected lineage: incremental=%d fresh=%d", incremental.score, fresh.score)
	}
}

// nonLeafReuseSpanFixture builds the shared oldTree/newSource/parser fixture
// used by TestTryReuseSubtreeSkipsLargeNonLeafCandidate and
// TestTryReuseSubtreeSkipsFragileNonLeafCandidate: a two-level tree
// (root -> large -> leaf) spanning sourceLen bytes, with a single edit at
// byte 0 so the reuse cursor has something to walk past.
func nonLeafReuseSpanFixture(t *testing.T, sourceLen int, markFragile bool) (*Parser, *reuseCursor, []byte) {
	t.Helper()
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	oldSource := make([]byte, sourceLen)
	newSource := make([]byte, len(oldSource))
	copy(newSource, oldSource)
	newSource[0] = 1

	leaf := NewLeafNode(1, true, 0, 1, Point{Row: 0, Column: 0}, Point{Row: 0, Column: 1})
	leaf.parseState = 1
	large := NewParentNode(3, true, []*Node{leaf}, nil, 0)
	large.parseState = 2
	large.endByte = uint32(len(oldSource))
	large.endPoint = Point{Row: 0, Column: uint32(len(oldSource))}
	if markFragile {
		large.setFragileLeft(true)
		large.setFragileRight(true)
	}
	root := NewParentNode(3, true, []*Node{large}, nil, 0)
	root.parseState = 2
	root.endByte = uint32(len(oldSource))
	root.endPoint = Point{Row: 0, Column: uint32(len(oldSource))}
	oldTree := NewTree(root, oldSource, lang)

	var reuseScratch reuseScratch
	reuse := (&reuseCursor{}).reset(oldTree, newSource, &reuseScratch)
	if reuse == nil {
		t.Fatal("reuse cursor reset returned nil")
	}
	return parser, reuse, newSource
}

// TestTryReuseSubtreeSkipsLargeNonLeafCandidate proves the non-leaf reuse
// lane (reuseNonLeafTargetStateOnStack, incremental.go) still rejects
// candidates whose span exceeds maxNonLeafReuseSpan. maxNonLeafReuseSpan was
// raised from 2048 to 1<<20 once fragility marking (markReduceFragility,
// parser_reduce.go) became the real soundness gate for interior reuse -- see
// TestTryReuseSubtreeSkipsFragileNonLeafCandidate for that gate -- so this
// candidate must be sized just over the new bound to still exercise the span
// cutoff specifically, independent of fragility.
func TestTryReuseSubtreeSkipsLargeNonLeafCandidate(t *testing.T) {
	const overCap = (1 << 20) + 4096
	parser, reuse, newSource := nonLeafReuseSpanFixture(t, overCap, false)

	var entryScratch glrEntryScratch
	var gssScratch gssScratch
	stack := newGLRStackWithScratch(parser.language.InitialState, &entryScratch)

	lookahead := Token{
		Symbol:     2,
		StartByte:  0,
		EndByte:    1,
		StartPoint: Point{Row: 0, Column: 0},
		EndPoint:   Point{Row: 0, Column: 1},
	}
	ts := &stubTokenSource{tokens: []Token{{Symbol: 0, StartByte: uint32(len(newSource)), EndByte: uint32(len(newSource))}}}
	nextTok, reusedBytes, ok := parser.tryReuseSubtree(&stack, lookahead, ts, reuse, &entryScratch, &gssScratch)
	if ok {
		t.Fatalf("expected large non-leaf candidate to be rejected by span cutoff, reusedBytes=%d nextTok=%+v", reusedBytes, nextTok)
	}
	if stackEntryNode(stack.top()) != nil {
		t.Fatal("stack should remain unchanged when reuse fails")
	}
	if reuse.rejectLargeNonLeaf == 0 {
		t.Fatal("expected rejectLargeNonLeaf to record the span-cutoff rejection")
	}
}

// TestTryReuseSubtreeSkipsFragileNonLeafCandidate proves the non-leaf reuse
// lane rejects a candidate marked fragile (Node.isFragile(), tree.go) even
// though it is well within maxNonLeafReuseSpan -- the actual soundness gate
// issue #380 required before the span cap could be safely raised. See
// markReduceFragility (parser_reduce.go) for how a real parse sets these
// bits, and the maxNonLeafReuseSpan comment (incremental.go) for why span
// alone is no longer the gate.
func TestTryReuseSubtreeSkipsFragileNonLeafCandidate(t *testing.T) {
	const smallSpan = 64
	parser, reuse, newSource := nonLeafReuseSpanFixture(t, smallSpan, true)

	var entryScratch glrEntryScratch
	var gssScratch gssScratch
	stack := newGLRStackWithScratch(parser.language.InitialState, &entryScratch)

	lookahead := Token{
		Symbol:     2,
		StartByte:  0,
		EndByte:    1,
		StartPoint: Point{Row: 0, Column: 0},
		EndPoint:   Point{Row: 0, Column: 1},
	}
	ts := &stubTokenSource{tokens: []Token{{Symbol: 0, StartByte: uint32(len(newSource)), EndByte: uint32(len(newSource))}}}
	nextTok, reusedBytes, ok := parser.tryReuseSubtree(&stack, lookahead, ts, reuse, &entryScratch, &gssScratch)
	if ok {
		t.Fatalf("expected fragile non-leaf candidate to be rejected, reusedBytes=%d nextTok=%+v", reusedBytes, nextTok)
	}
	if stackEntryNode(stack.top()) != nil {
		t.Fatal("stack should remain unchanged when reuse fails")
	}
	if reuse.rejectFragileNonLeaf == 0 {
		t.Fatal("expected rejectFragileNonLeaf to record the fragility rejection")
	}

	// Control: the same fixture with the fragile bits unset must actually be
	// reused, so the rejection above is proven to come from fragility and not
	// some other property of the fixture.
	parser2, reuse2, newSource2 := nonLeafReuseSpanFixture(t, smallSpan, false)
	stack2 := newGLRStackWithScratch(parser2.language.InitialState, &entryScratch)
	ts2 := &stubTokenSource{tokens: []Token{{Symbol: 0, StartByte: uint32(len(newSource2)), EndByte: uint32(len(newSource2))}}}
	if _, _, ok := parser2.tryReuseSubtree(&stack2, lookahead, ts2, reuse2, &entryScratch, &gssScratch); !ok {
		t.Fatal("expected non-fragile control candidate to be reused")
	}
}

func TestReuseTargetStateAmbiguousShiftMustMatchNodeState(t *testing.T) {
	lang := buildArithmeticLanguage()
	ambiguousActionIdx := uint16(len(lang.ParseActions))
	lang.ParseActions = append(lang.ParseActions, ParseActionEntry{
		Actions: []ParseAction{
			{Type: ParseActionShift, State: 7},
			{Type: ParseActionShift, State: 9},
		},
	})
	lang.ParseTable[0][1] = ambiguousActionIdx
	parser := NewParser(lang)

	lookahead := Token{Symbol: 1}
	leaf := &Node{symbol: 1, parseState: 9}
	nextState, ok := parser.reuseTargetState(0, leaf, lookahead)
	if !ok {
		t.Fatal("expected reuseTargetState to accept matching shift state in ambiguous set")
	}
	if nextState != 9 {
		t.Fatalf("reuseTargetState returned state %d, want 9", nextState)
	}

	leaf.parseState = 8
	if _, ok := parser.reuseTargetState(0, leaf, lookahead); ok {
		t.Fatal("expected reuseTargetState to reject ambiguous shift when node parseState does not match any action")
	}
}

func TestLeafReuseRejectsMismatchedNodeState(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	lookahead := Token{Symbol: 1}

	leaf := &Node{symbol: 1, parseState: 4}
	if _, ok := parser.reuseTargetState(0, leaf, lookahead); ok {
		t.Fatal("expected leaf reuse to reject a unique shift that does not match the stored parse state")
	}

	leaf.parseState = 0
	nextState, ok := parser.reuseTargetState(0, leaf, lookahead)
	if !ok {
		t.Fatal("expected unique-shift fallback for a leaf without stored parse-state metadata")
	}

	leaf.parseState = nextState
	if got, ok := parser.reuseTargetState(0, leaf, lookahead); !ok || got != nextState {
		t.Fatalf("expected matching stored parse state %d, got state=%d ok=%t", nextState, got, ok)
	}
}

// A reused leaf keeps the state recorded when it was first parsed. Reuse must
// still authenticate the action from the live state, including extra shifts.
func TestLeafReuseAuthenticatesLiveStateWithHistoricalPreGoto(t *testing.T) {
	lang := buildArithmeticLanguage()
	ordinary := uint16(len(lang.ParseActions))
	lang.ParseActions = append(lang.ParseActions, ParseActionEntry{Actions: []ParseAction{{Type: ParseActionShift, State: 4}}})
	incompatible := uint16(len(lang.ParseActions))
	lang.ParseActions = append(lang.ParseActions, ParseActionEntry{Actions: []ParseAction{{Type: ParseActionShift, State: 3}}})
	extra := uint16(len(lang.ParseActions))
	lang.ParseActions = append(lang.ParseActions, ParseActionEntry{Actions: []ParseAction{{Type: ParseActionShift, Extra: true}}})
	lang.ParseTable[1][1], lang.ParseTable[2][1], lang.ParseTable[3][1] = ordinary, incompatible, extra
	p := NewParser(lang)
	leaf := &Node{symbol: 1, preGotoState: 0, parseState: 4}
	tok := Token{Symbol: 1}
	if state, ok := p.reuseTargetState(1, leaf, tok); !ok || state != 4 {
		t.Fatalf("matching live shift = %d, %t", state, ok)
	}
	if _, ok := p.reuseTargetState(2, leaf, tok); ok {
		t.Fatal("accepted live shift to a different state")
	}
	leaf.parseState = 3
	if state, ok := p.reuseTargetState(3, leaf, tok); !ok || state != 3 {
		t.Fatalf("matching extra shift = %d, %t", state, ok)
	}
	leaf.parseState = 4
	if _, ok := p.reuseTargetState(3, leaf, tok); ok {
		t.Fatal("accepted extra shift with a different stored state")
	}
	if leaf.PreGotoState() != 0 {
		t.Fatal("reuse check changed historical state")
	}
}

func TestConfigureIncrementalParseCapsPreservesConfiguredWidth(t *testing.T) {
	t.Setenv("GOT_GLR_MAX_STACKS", "18")
	t.Setenv("GOT_GLR_MAX_MERGE_PER_KEY", "16")
	ResetParseEnvConfigCacheForTests()
	defer ResetParseEnvConfigCacheForTests()

	parser := NewParser(buildArithmeticLanguage())
	var scratch parserScratch
	caps := parser.configureParseCaps([]byte("1+2"), &reuseCursor{}, arenaClassIncremental, &scratch, 0, 0, 0)
	if caps.maxStacks != 18 || caps.mergePerKeyCap != 16 {
		t.Fatalf("incremental caps = stacks:%d merge:%d, want stacks:18 merge:16", caps.maxStacks, caps.mergePerKeyCap)
	}
}

func TestReuseNonLeafTargetStateOnStackUsesPreGoto(t *testing.T) {
	lang := buildArithmeticLanguage()
	parser := NewParser(lang)
	tree := mustParse(t, parser, []byte("1+2+3"))
	root := tree.RootNode()
	if root == nil {
		t.Fatal("nil root")
	}

	var target *Node
	var walk func(*Node)
	walk = func(n *Node) {
		if n == nil || target != nil {
			return
		}
		if n.ChildCount() > 0 {
			target = n
			return
		}
		for _, c := range n.Children() {
			walk(c)
		}
	}
	walk(root)
	if target == nil {
		t.Fatal("expected non-leaf candidate")
	}
	start := target.StartByte()
	pre := target.PreGotoState()

	stackWithPre := glrStack{
		entries: []stackEntry{
			{state: lang.InitialState},
			newStackEntryNode(pre+1, &Node{endByte: start}),
			newStackEntryNode(pre, &Node{endByte: start}),
		},
	}
	nextState, depth, ok := parser.reuseNonLeafTargetStateOnStack(&stackWithPre, target)
	if !ok {
		t.Fatal("expected non-leaf stack-context match success")
	}
	if depth != stackWithPre.depth() {
		t.Fatalf("reuse depth = %d, want live depth %d", depth, stackWithPre.depth())
	}
	if nextState == 0 {
		t.Fatal("expected non-zero goto state for matched pre-goto state")
	}

	stackMissingPre := glrStack{
		entries: []stackEntry{
			newStackEntryNode(pre+1, &Node{endByte: start}),
			newStackEntryNode(pre+2, &Node{endByte: start}),
		},
	}
	if _, _, ok := parser.reuseNonLeafTargetStateOnStack(&stackMissingPre, target); ok {
		t.Fatal("expected failure when live stack does not own candidate pre-goto state")
	}

	stackWithOlderPre := glrStack{
		entries: []stackEntry{
			{state: lang.InitialState},
			newStackEntryNode(pre, &Node{endByte: start}),
			newStackEntryNode(pre+1, &Node{endByte: start}),
		},
	}
	if _, _, ok := parser.reuseNonLeafTargetStateOnStack(&stackWithOlderPre, target); ok {
		t.Fatal("expected failure when only an older stack entry owns candidate pre-goto state")
	}
}

func TestLegacyReuseLookaheadInvalidatesEarlierChildren(t *testing.T) {
	a := newNodeArena(arenaClassIncremental)
	defer a.Release()
	a.legacyReuseReads = incr.NewReads(8)
	a.legacyReuseReads.Record(0, 6) // failed longer token before rollback
	a.legacyReuseReads.Record(2, 3)
	a.legacyReuseReads.Record(6, 9) // EOF was examined
	first := newLeafNodeInArena(a, 1, true, 0, 2, Point{}, Point{Column: 2})
	second := newLeafNodeInArena(a, 1, true, 2, 3, Point{Column: 2}, Point{Column: 3})
	tail := newLeafNodeInArena(a, 1, true, 6, 8, Point{Column: 6}, Point{Column: 8})
	root := newLeafNodeInArena(a, 2, true, 0, 8, Point{}, Point{Column: 8})
	root.children = []*Node{first, second, tail}
	a.prepareLegacyReuseDependencies()
	if count, known := legacyReuseLookahead(first); !known || count != 4 {
		t.Fatalf("lookahead=%d known=%t", count, known)
	}
	editNode(root, InputEdit{StartByte: 5, OldEndByte: 6, NewEndByte: 6, StartPoint: Point{Column: 5}, OldEndPoint: Point{Column: 6}, NewEndPoint: Point{Column: 6}})
	if !root.dirty() || !first.dirty() || !second.dirty() || tail.dirty() {
		t.Fatal("changes did not follow the recorded read dependencies")
	}
	if first.endByte != 2 || second.endByte != 3 {
		t.Fatal("lookahead-only invalidation changed visible coordinates")
	}
}

func TestLegacyReuseLookaheadAtEditStartPreservesTokenSpan(t *testing.T) {
	a := newNodeArena(arenaClassIncremental)
	defer a.Release()
	a.legacyReuseReads = incr.NewReads(7)
	a.legacyReuseReads.Record(1, 3)
	colon := newLeafNodeInArena(a, 1, false, 1, 2, Point{Column: 1}, Point{Column: 2})
	a.prepareLegacyReuseDependencies()
	before := colon.Range()
	editNode(colon, InputEdit{
		StartByte: 2, OldEndByte: 7, NewEndByte: 7,
		StartPoint: Point{Column: 2}, OldEndPoint: Point{Column: 7}, NewEndPoint: Point{Column: 7},
	})
	if !colon.dirty() || colon.Range() != before {
		t.Fatalf("lookahead invalidation changed token coordinates: dirty=%t range=%+v, want %+v", colon.dirty(), colon.Range(), before)
	}
}

func TestLegacyReuseLookaheadOverflowAndKeywordProvenance(t *testing.T) {
	a := newNodeArena(arenaClassIncremental)
	defer a.Release()
	a.legacyReuseReads = incr.NewReads(3)
	a.legacyReuseReads.Record(0, 4)
	for i := 0; i < len(a.nodes); i++ {
		a.allocNode()
	}
	n := newLeafNodeInArena(a, 1, true, 0, 3, Point{}, Point{Column: 3})
	// A pooled slab can have a shorter retained sidecar. The lexer can
	// record a receipt there before sealing grows it to match the slab.
	slab := &a.nodeSlabs[0]
	slab.reuseLookahead = make([]uint32, slab.used)
	tok := Token{}
	tok.setLexFlag(tokenFlagKeyword, true)
	noteLegacyReuseLeaf(n, tok)
	a.prepareLegacyReuseDependencies()
	if count, known := legacyReuseLookahead(n); !known || count != 1 {
		t.Fatalf("overflow lookahead=%d known=%t", count, known)
	}
	word := legacyReuseWord(n, false)
	if word == nil || *word&(legacyReuseLeafKnown|legacyReuseKeyword) != legacyReuseLeafKnown|legacyReuseKeyword {
		t.Fatal("sealing lost the leaf's keyword provenance")
	}
	a.resetLegacyReuseDependencies()
	if _, known := legacyReuseLookahead(n); known {
		t.Fatal("arena reset kept a stale reuse certificate")
	}
}

func TestLegacyReuseAliasPreservesLexerReceipt(t *testing.T) {
	a := newNodeArena(arenaClassIncremental)
	defer a.Release()
	a.legacyReuseReads = incr.NewReads(3)
	a.legacyReuseReads.Record(0, 4)
	lang := &Language{TokenCount: 2, SymbolMetadata: []SymbolMetadata{{}, {Visible: true, Named: true}, {Visible: true, Named: true}, {Visible: true, Named: true}}}
	raw := newLeafNodeInArena(a, 1, true, 0, 3, Point{}, Point{Column: 3})
	tok := Token{Symbol: 1, StartByte: 0, EndByte: 3}
	tok.setLexFlag(tokenFlagKeyword, true)
	noteLegacyReuseLeaf(raw, tok)
	alias := aliasedNodeInArena(a, lang, raw, 2)
	alias = aliasedNodeInArena(a, lang, alias, 3)
	a.prepareLegacyReuseDependencies()
	if alias.symbol != 3 || raw.symbol != 1 || legacyReuseFirstLeafSymbol(alias) != tok.Symbol {
		t.Fatal("public alias replaced the underlying lexer symbol")
	}
	if legacyReuseMatchesLookahead(alias, tok) {
		t.Fatal("small-input dispatch changed its public-symbol contract")
	}
	a.legacyReuseReads = incr.NewReads(512 * 1024)
	a.legacyReuseReads.Record(0, 4)
	if !legacyReuseMatchesLookahead(alias, tok) {
		t.Fatal("large-input dispatch lost the alias lexer receipt")
	}
	word := legacyReuseWord(alias, false)
	if word == nil || *word&(legacyReuseLeafKnown|legacyReuseKeyword) != legacyReuseLeafKnown|legacyReuseKeyword {
		t.Fatal("alias lost the elected token's keyword flag")
	}
	if count, known := legacyReuseLookahead(alias); !known || count != 1 {
		t.Fatalf("alias read bound=%d/%t, want 1/true", count, known)
	}
	editNode(alias, InputEdit{StartByte: 3, OldEndByte: 3, NewEndByte: 4, StartPoint: Point{Column: 3}, OldEndPoint: Point{Column: 3}, NewEndPoint: Point{Column: 4}})
	if !alias.dirty() {
		t.Fatal("alias ignored an edit in its lexer read bound")
	}
	a.resetLegacyReuseDependencies()
	if legacyReuseFirstLeafSymbol(alias) != alias.symbol {
		t.Fatal("arena reset retained alias receipts")
	}
}

func TestLegacyReuseAliasSidecarArenaAndBudget(t *testing.T) {
	a := newNodeArena(arenaClassIncremental)
	defer a.Release()
	a.legacyReuseReads = incr.NewReads(3)
	primary := newLeafNodeInArena(a, 1, true, 0, 3, Point{}, Point{Column: 3})
	setLegacyReuseRawSymbol(primary, 0)
	if legacyReuseFirstLeafSymbol(primary) != 0 {
		t.Fatal("EOF alias receipt was treated as unknown")
	}
	for a.used < len(a.nodes) {
		a.allocNode()
	}
	overflow := newLeafNodeInArena(a, 2, true, 0, 3, Point{}, Point{Column: 3})
	setLegacyReuseRawSymbol(overflow, ^Symbol(0))
	if legacyReuseFirstLeafSymbol(overflow) != ^Symbol(0) {
		t.Fatal("overflow slab lost the largest lexer symbol")
	}
	clone := cloneNodeInArena(a, overflow)
	if legacyReuseFirstLeafSymbol(clone) != ^Symbol(0) {
		t.Fatal("clone lost its overflow slab alias receipt")
	}
	a.resetLegacyReuseDependencies()
	if legacyReuseFirstLeafSymbol(primary) != primary.symbol || legacyReuseFirstLeafSymbol(overflow) != overflow.symbol {
		t.Fatal("arena reset retained alias receipts")
	}

	b := newNodeArena(arenaClassIncremental)
	defer b.Release()
	b.legacyReuseReads = incr.NewReads(3)
	leaf := newLeafNodeInArena(b, 2, true, 0, 3, Point{}, Point{Column: 3})
	b.budgetBaselineBytes = b.allocatedBytes
	b.budgetBytes = 3
	before := b.allocatedBytes
	setLegacyReuseRawSymbol(leaf, 1)
	if b.allocatedBytes != before || legacyReuseFirstLeafSymbol(leaf) != leaf.symbol {
		t.Fatal("alias receipt exceeded its sidecar budget")
	}
	if b.legacyReuseReads.ValidForSource(3) {
		t.Fatal("unrecorded alias retained a complete reuse certificate")
	}
}

func TestLegacyReuseLookaheadRespectsSidecarBudget(t *testing.T) {
	a := newNodeArena(arenaClassIncremental)
	defer a.Release()
	n := newLeafNodeInArena(a, 1, true, 0, 3, Point{}, Point{Column: 3})
	a.legacyReuseReads = incr.NewReads(3)
	a.legacyReuseReads.Record(0, 4)
	a.setBudget(2)
	before := a.allocatedBytes
	a.prepareLegacyReuseDependencies()
	if a.allocatedBytes != before || len(a.nodeReuseLookahead) != 0 {
		t.Fatal("unfunded dependency sidecar allocated")
	}
	if _, known := legacyReuseLookahead(n); known {
		t.Fatal("missing metadata authenticated a subtree")
	}
}

func TestLegacyReuseChangedSourceAbstainsFromOldReadHistory(t *testing.T) {
	a := newNodeArena(arenaClassIncremental)
	defer a.Release()
	a.legacyReuseReads = incr.NewReads(3)
	a.legacyReuseReads.Record(0, 4)
	n := newLeafNodeInArena(a, 1, true, 0, 3, Point{}, Point{Column: 3})
	a.prepareLegacyReuseDependencies()
	if _, known := legacyReuseLookahead(n); !known {
		t.Fatal("initial parse did not authenticate its read history")
	}
	tree := &Tree{root: n, arena: a}
	tree.abstainLegacyReuseDependencies()
	if _, known := legacyReuseLookahead(n); known {
		t.Fatal("changed source retained the previous parse's scan bound")
	}
	a.resetLegacyReuseDependencies()
	if a.legacyReuseSourceChanged {
		t.Fatal("arena reset did not begin an independent source")
	}
}

func TestLegacyReuseHistoryPreservesMissingDependencyEdit(t *testing.T) {
	tree, missing, _ := newMissingDependencyTree(t)
	defer tree.Release()
	tree.arena.legacyReuseReads = incr.NewReads(len(tree.source))
	tree.arena.legacyReuseReads.Record(0, uint32(len(tree.source)+1))
	tree.Edit(InputEdit{StartByte: 3, OldEndByte: 3, NewEndByte: 4,
		StartPoint: Point{Column: 3}, OldEndPoint: Point{Column: 3}, NewEndPoint: Point{Column: 4}})
	if missing.StartByte() != 4 || missing.EndByte() != 4 {
		t.Fatalf("native history kept the missing token at %d..%d", missing.StartByte(), missing.EndByte())
	}
	if _, valid := missingNodeDependencyForNode(missing); !valid {
		t.Fatal("native history invalidated the missing-token padding receipt")
	}
}

func TestParseReuseScratchReleasePreservesBorrowedOwnership(t *testing.T) {
	inherited := acquireNodeArena(arenaClassFull)
	child := newLeafNodeInArena(inherited, 1, true, 0, 1, Point{}, Point{Column: 1})
	oldest := newTreeWithArenas(child, []byte("x"), nil, inherited, nil)
	direct := acquireNodeArena(arenaClassIncremental)
	parent := newParentNodeInArena(direct, 2, true, []*Node{child}, nil, 0)
	inherited.Retain()
	old := newTreeWithArenas(parent, []byte("x"), nil, direct, []*nodeArena{inherited})
	primary := acquireNodeArena(arenaClassIncremental)
	scratch := acquireParserScratch()
	scratch.reuseState.markReused(parent, primary)
	newest := newTreeWithUniqueArenas(parent, []byte("x"), nil, primary, scratch.reuseState.retainBorrowed(primary))
	oldest.Release()
	old.Release()
	releaseParserScratch(scratch, false)
	if scratch.reuseState.reusedAny || len(scratch.reuseState.arenaRefs) != 0 || len(scratch.reuseState.arenaWalk) != 0 {
		t.Fatal("released scratch retained parse ownership")
	}
	for _, a := range scratch.reuseState.arenaRefs[:cap(scratch.reuseState.arenaRefs)] {
		if a != nil {
			t.Fatal("scratch retained an arena pointer")
		}
	}
	for _, n := range scratch.reuseState.arenaWalk[:cap(scratch.reuseState.arenaWalk)] {
		if n != nil {
			t.Fatal("scratch retained a popped node pointer")
		}
	}
	if len(newest.borrowedArena) != 2 || direct.refs.Load() != 1 || inherited.refs.Load() != 1 {
		t.Fatalf("borrowed tree lost ownership: owners=%d refs=%d/%d", len(newest.borrowedArena), direct.refs.Load(), inherited.refs.Load())
	}
	if child.EndByte() != 1 {
		t.Fatal("borrowed child changed after prior releases")
	}
	newest.Release()
	if direct.refs.Load() != 0 || inherited.refs.Load() != 0 || primary.refs.Load() != 0 {
		t.Fatalf("refs survived release: %d/%d/%d", direct.refs.Load(), inherited.refs.Load(), primary.refs.Load())
	}
}

func TestIncrementalFreshVerifierAdmissionObservability(t *testing.T) {
	for _, mode := range []string{"plain", "logger", "trace", "ambiguity"} {
		t.Run(mode, func(t *testing.T) {
			p := NewParser(&Language{Name: "fresh_verifier"})
			p.SetAdmissionCandidateRoute(true)
			switch mode {
			case "logger":
				p.SetLogger(func(ParserLogType, string) {})
			case "trace":
				p.glrTrace = true
			case "ambiguity":
				p.ambiguityProfile = diag.NewAmbiguityProfile()
			}
			want := p.admissionCandidateFullParseEligible(nil, true)
			verifier := p.newIncrementalFreshVerifier()
			if got := verifier.admissionCandidateFullParseEligible(nil, true); got != want {
				t.Fatalf("fresh candidate eligibility: caller=%t verifier=%t", want, got)
			}
			if verifier.logger != nil || verifier.glrTrace || verifier.ambiguityProfile != nil {
				t.Fatal("hidden verifier inherited caller observers")
			}
		})
	}
}

func TestLegacyReuseDroppedInputRequiresCommittedToken(t *testing.T) {
	states := []LexState{
		{Default: -1, EOF: -1, Transitions: []LexTransition{{Lo: 'a', Hi: 'a', NextState: 1}}},
		{Default: -1, EOF: -1, AcceptToken: 1},
		{Default: -1, EOF: -1, Transitions: []LexTransition{{Lo: '#', Hi: '#', NextState: 3}}},
		{Default: -1, EOF: -1, AcceptToken: 2},
	}
	a := newNodeArena(arenaClassIncremental)
	defer a.Release()
	a.legacyReuseReads = incr.NewReads(2)
	lexer := NewLexer(states, []byte("#a"))
	lexer.reuseReads = a.legacyReuseReads
	probe := lexer.Next(0)
	if !probe.lexerDroppedInput() || !a.legacyReuseReads.ValidForSource(2) {
		t.Fatal("discarded probe changed the producer's certification")
	}
	lexer.pos, lexer.row, lexer.col = 0, 0, 0
	selected := lexer.Next(2)
	leaf := newLeafNodeInArena(a, selected.Symbol, true, selected.StartByte, selected.EndByte, selected.StartPoint, selected.EndPoint)
	noteLegacyReuseLeaf(leaf, selected)
	if selected.lexerDroppedInput() || !a.legacyReuseReads.ValidForSource(2) {
		t.Fatal("a different lex mode could not certify the selected token")
	}
	a.legacyReuseReads.Seal()
	if !a.legacyReuseReads.ValidForSource(2) || a.legacyReuseReads.ValidForSource(3) {
		t.Fatal("sealed history did not retain its exact source identity")
	}
	// Selecting the dropped-input token must invalidate even sealed history.
	leaf = newLeafNodeInArena(a, probe.Symbol, true, probe.StartByte, probe.EndByte, probe.StartPoint, probe.EndPoint)
	noteLegacyReuseLeaf(leaf, probe)
	if a.legacyReuseReads.ValidForSource(2) {
		t.Fatal("committed dropped input retained a complete receipt")
	}

	a.legacyReuseReads.Reset(1)
	lexer = NewLexer(states, []byte("#"))
	lexer.reuseReads = a.legacyReuseReads
	eof := lexer.Next(0)
	if eof.Symbol != 0 || !eof.lexerDroppedInput() {
		t.Fatal("EOF lost the dropped prefix")
	}
	var parser Parser
	var stack glrStack
	parser.applyAcceptAction(&stack, eof, a)
	if !stack.accepted || a.legacyReuseReads.ValidForSource(1) {
		t.Fatal("accepted EOF certified discarded input")
	}
}

func TestIncrementalFreshVerificationRejectsDifferentStopReason(t *testing.T) {
	lang := buildArithmeticLanguage()
	source := []byte("1+2+3")
	parser := NewParser(lang)
	parser.SetAdmissionCandidateRoute(false)
	old := mustParse(t, parser, source)
	defer old.Release()
	attempt := mustParse(t, parser, source)
	attempt.ensureParseRuntime().StopReason = ParseStopNoStacksAlive
	verified, err := parser.verifyIncrementalFreshResult(source, old, nil, attempt, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer verified.Release()
	if verified == attempt || verified.rawParseStopReason() != ParseStopAccepted {
		t.Fatalf("fresh proof retained stopped attempt: %s", verified.rawParseStopReason())
	}
}

// An unvalidated recovery marker is not authenticated by clean public flags.
func TestUnvalidatedRecoveryStillVerifiesFreshWithCleanFlags(t *testing.T) {
	lang := buildArithmeticLanguage()
	source, edited := []byte("1+2"), []byte("1++")
	parser := NewParser(lang)
	parser.SetAdmissionCandidateRoute(false)
	old := mustParse(t, parser, source)
	defer old.Release()
	if old.RootNode().HasError() {
		t.Fatal("fixture must start clean")
	}
	old.ensureParseRuntime().CRecoveryDroppedErrorForClean = true
	old.Edit(InputEdit{StartByte: 2, OldEndByte: 3, NewEndByte: 3, StartPoint: Point{Column: 2}, OldEndPoint: Point{Column: 3}, NewEndPoint: Point{Column: 3}})
	result, err := parser.ParseIncremental(edited, old)
	if err != nil {
		t.Fatal(err)
	}
	defer result.Release()
	fresh := mustParse(t, parser, edited)
	defer fresh.Release()
	if !result.incrementalFreshVerified() || !incrementalTreesStructurallyEqual(result, fresh, lang) {
		t.Fatal("clean flags bypassed the recovery verifier")
	}
}

func TestIncrementalFreshFallbackPreservesOperationStop(t *testing.T) {
	for _, sticky := range []bool{false, true} {
		t.Run(map[bool]string{false: "expired", true: "sticky"}[sticky], func(t *testing.T) {
			p := NewParser(buildArithmeticLanguage())
			p.SetAdmissionCandidateRoute(false)
			source := []byte("1+2")
			attempt := mustParse(t, p, source)
			attempt.ensureParseRuntime().StopReason = ParseStopNodeLimit
			p.SetTimeoutMicros(1_000_000)
			budget := p.beginParseOperationBudget()
			defer p.endParseOperationBudget(budget)
			if sticky {
				p.parseStoppedReason = ParseStopTimeout
			} else {
				p.parseDeadline = time.Now().Add(-time.Second)
			}
			got := p.retryIncrementalParseAsFullWithDFA(source, 1, attempt, nil)
			defer got.Release()
			if got != attempt || got.ParseStopReason() != ParseStopNodeLimit {
				t.Fatalf("stopped operation scheduled a fresh fallback: %s", got.ParseStopReason())
			}
		})
	}
}

func TestIncrementalFreshVerifierInheritsActiveDeadline(t *testing.T) {
	p := NewParser(buildArithmeticLanguage())
	p.SetTimeoutMicros(1_000_000)
	budget := p.beginParseOperationBudget()
	defer p.endParseOperationBudget(budget)
	v := p.newIncrementalFreshVerifier()
	if v.parseDeadline != p.parseDeadline || v.parseBudgetDepth == 0 {
		t.Fatal("verifier did not inherit the active timeout scope")
	}
	v.parseDeadline = time.Now().Add(-time.Second)
	tree, err := v.Parse([]byte("1+2"))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	if tree.ParseStopReason() != ParseStopTimeout {
		t.Fatalf("verifier restarted its deadline: %s", tree.ParseStopReason())
	}
}

func pruningCertificateStacks(n int, sameKey bool) []glrStack {
	stacks := make([]glrStack, n)
	for i := range stacks {
		state := StateID(42)
		if !sameKey {
			state += StateID(i)
		}
		stacks[i] = glrStack{entries: []stackEntry{{state: StateID(100 + i)}, {state: state}}}
	}
	return stacks
}

func TestPruningCertificateDiscards(t *testing.T) {
	for _, audit := range []bool{false, true} {
		for _, tc := range []struct {
			name  string
			keep  int
			prune func(*parserScratch) []glrStack
		}{
			{"global_cull", 3, func(s *parserScratch) []glrStack {
				return (&Parser{}).cullParseStacksForIteration(pruningCertificateStacks(8, false), s, arenaClassFull, 3, 3, false, nil)
			}},
			{"wide_cap_replacement", 7, func(s *parserScratch) []glrStack {
				s.merge.perKeyCap = 7
				stacks := pruningCertificateStacks(8, true)
				for i := range stacks {
					stacks[i].score = i
				}
				return mergeStacksWithScratch(stacks, &s.merge)
			}},
			{"wide_cap_rejection", 7, func(s *parserScratch) []glrStack {
				s.merge.perKeyCap = 7
				stacks := pruningCertificateStacks(8, true)
				for i := range stacks {
					stacks[i].score = -i
				}
				return mergeStacksWithScratch(stacks, &s.merge)
			}},
			{"alive_limit", 7, func(s *parserScratch) []glrStack {
				s.merge.budgetBytes = 7 * int64(unsafe.Sizeof(glrStack{})+unsafe.Sizeof(glrMergeSlot{}))
				return mergeStacksWithScratch(pruningCertificateStacks(8, false), &s.merge)
			}},
		} {
			t.Run(fmt.Sprintf("%s/audit=%t", tc.name, audit), func(t *testing.T) {
				scratch := parserScratch{}
				scratch.audit.enabled = audit
				scratch.merge.audit = &scratch.audit
				scratch.merge.beginEquivEpoch()
				if got := len(tc.prune(&scratch)); got != tc.keep {
					t.Fatalf("survivors = %d, want %d", got, tc.keep)
				}
				if !scratch.merge.policyPruned {
					t.Error("discard did not set the always-on pruning bit")
				}
				arena := newNodeArena(arenaClassFull)
				defer arena.Release()
				var runtime ParseRuntime
				captureParseScratchStats(&runtime, &scratch, arena, nil)
				if arena.legacyNoPolicyPruning {
					t.Error("discarded live alternatives certified as unpruned")
				}
				if !audit && (runtime.GlobalCullStacksIn != 0 || runtime.GlobalCullStacksOut != 0) {
					t.Error("disabled audit recorded diagnostic counters")
				}

				// Isolate the recovery proof's pruning guard. All other receipts
				// are valid, so the discarded frontier must prevent certification.
				source := make([]byte, 512*1024)
				arena.legacyReuseReads = incr.NewReads(len(source))
				arena.legacyReuseReads.Record(0, uint32(len(source)+1))
				root := newLeafNodeInArena(arena, 3, true, 0, uint32(len(source)), Point{}, Point{Column: uint32(len(source))})
				root.setHasError(true)
				tree := &Tree{root: root, arena: arena}
				tree.ensureParseRuntime().StopReason = ParseStopAccepted
				parser := NewParser(buildArithmeticLanguage())
				tree.ensureParseRuntime().MaxStacksSeen = fullParseInitialMaxStacks(parser.language, parser.maxConflictWidth, source)
				cursor := reuseCursor{cEquivalentReuse: true, freshScheduleReuse: true, oldRecoveryCertified: true, oldRuntimeNoPolicyPruning: true}
				if cursor.certifiesIncrementalResult(tree, parser, source, 0) {
					t.Error("pruned recovery result bypassed fresh verification")
				}
				arena.legacyNoPolicyPruning = true
				if !cursor.certifiesIncrementalResult(tree, parser, source, 0) {
					t.Fatal("control does not reach the pruning guard")
				}
			})
		}
	}
}

func TestPruningCertificatePreservingMergesAndReset(t *testing.T) {
	for _, audit := range []bool{false, true} {
		t.Run(fmt.Sprintf("audit=%t", audit), func(t *testing.T) {
			scratch := parserScratch{}
			scratch.audit.enabled = audit
			scratch.merge.audit = &scratch.audit
			scratch.merge.beginEquivEpoch()
			arena := newNodeArena(arenaClassFull)
			defer arena.Release()
			var runtime ParseRuntime
			assertCertificate := func(want bool) {
				t.Helper()
				captureParseScratchStats(&runtime, &scratch, arena, nil)
				if arena.legacyNoPolicyPruning != want {
					t.Fatalf("unpruned = %t, want %t", arena.legacyNoPolicyPruning, want)
				}
			}
			// Equivalent histories and dead branches lose no live alternative.
			stacks := pruningCertificateStacks(8, true)
			for i := range stacks {
				stacks[i].entries[0].state = 1
			}
			scratch.merge.perKeyCap = 7
			if got := len(mergeStacksWithScratch(stacks, &scratch.merge)); got != 1 {
				t.Fatalf("equivalent survivors = %d, want 1", got)
			}
			assertCertificate(true)
			stacks = pruningCertificateStacks(8, false)
			for i := 1; i < len(stacks); i++ {
				stacks[i].dead = true
			}
			mergeStacksWithScratch(stacks, &scratch.merge)
			assertCertificate(true)
			(&Parser{}).cullParseStacksForIteration(pruningCertificateStacks(8, false), &scratch, arenaClassFull, 3, 3, false, nil)
			scratch.merge.beginEquivEpoch()
			mergeStacksWithScratch(pruningCertificateStacks(1, false), &scratch.merge)
			assertCertificate(false)
			scratch.merge.reset()
			assertCertificate(true)
		})
	}
}

// RunLanguageCopyDoesNotAuthenticate checks the producer boundary, before
// any tree edit: copies and caller-constructed metadata are not the artifact.
func RunLanguageCopyDoesNotAuthenticate(t *testing.T, original *Language) {
	assertLegacyLanguageProducerKey(t, original, true)
	for _, variant := range []string{"copy", "modified-symbol-table", "forged-receipt"} {
		t.Run(variant, func(t *testing.T) {
			// Copy the public language configuration, including the grant pointer,
			// without copying the source's private synchronization and caches.
			clone := new(Language)
			src, dst := reflect.ValueOf(original).Elem(), reflect.ValueOf(clone).Elem()
			for i := 0; i < src.NumField(); i++ {
				if src.Type().Field(i).IsExported() {
					dst.Field(i).Set(src.Field(i))
				}
			}
			if clone.SmallSourceReuseAuthority == nil || !clone.SmallSourceReuseAuthority.Matches(original) || clone.SmallSourceReuseAuthority.Matches(clone) {
				t.Fatal("copied grant must remain bound to the original language")
			}
			switch variant {
			case "modified-symbol-table":
				clone.SymbolNames = append([]string(nil), original.SymbolNames...)
				clone.SymbolNames[0] += "_modified"
			case "forged-receipt":
				clone.SmallSourceReuseShadowArtifact = [32]byte{1}
			}
			parser := NewParser(clone)
			parser.SetAdmissionCandidateRoute(false)
			tree, err := parser.Parse([]byte("package p\nvar value = 1\n"))
			if err != nil || tree == nil {
				t.Fatalf("parse: %v", err)
			}
			defer tree.Release()
			if key := tree.arena.legacyReuseReads.DefaultProducerSchedule(len(tree.source)); key != 0 {
				t.Fatalf("untrusted %s acquired producer key %d", variant, key)
			}
		})
	}
}

func AssertLanguageProducerKey(t *testing.T, language *Language, want bool) {
	t.Helper()
	tree, err := NewParser(language).Parse([]byte("package p\nvar value = 1\n"))
	if err != nil || tree == nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()
	if key := tree.arena.legacyReuseReads.DefaultProducerSchedule(len(tree.source)); (key != 0) != want {
		t.Fatalf("producer key %d, expected present=%t", key, want)
	}
}

func assertLegacyLanguageProducerKey(t *testing.T, language *Language, want bool) {
	t.Helper()
	p := NewParser(language)
	p.SetAdmissionCandidateRoute(false)
	tree, err := p.Parse([]byte("package p\nvar value = 1\n"))
	if err != nil || tree == nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()
	if key := tree.arena.legacyReuseReads.DefaultProducerSchedule(len(tree.source)); (key != 0) != want {
		t.Fatalf("producer key %d, expected present=%t", key, want)
	}
}

// RunAuthenticatedNativeReuseWitness exercises the real default Go producer,
// then compares the bypassed tree with a separate fresh parse.
func RunAuthenticatedNativeReuseWitness(t *testing.T, language *Language) {
	if !incr.ReuseObserverEnabled {
		t.Skip("reuse observer disabled")
	}
	var b bytes.Buffer
	b.WriteString("package main\n\nimport \"fmt\"\n\n")
	for i := 0; b.Len() < 137*1024; i++ {
		fmt.Fprintf(&b, "func f%d(a int, b int) int {\n\tx := a + b\n\tfmt.Println(\"f%d\", x)\n\treturn x\n}\n\n", i, i)
	}
	source := b.Bytes()
	at := bytes.Index(source, []byte("x := a + b"))
	if at < 0 {
		t.Fatal("identifier fixture missing")
	}
	point := Point{}
	for _, c := range source[:at] {
		if c == '\n' {
			point.Row++
			point.Column = 0
		} else {
			point.Column++
		}
	}
	after := append(append(append([]byte(nil), source[:at]...), 'x'), source[at:]...)
	parser := NewParser(language)
	parser.SetAdmissionCandidateRoute(false)
	old, err := parser.Parse(source)
	if err != nil || old == nil || old.RootNode().HasError() {
		t.Fatalf("initial parse: %v", err)
	}
	defer old.Release()
	key := old.arena.legacyReuseReads.DefaultProducerSchedule(len(source))
	if key == 0 {
		t.Fatal("default Go producer lacks authority")
	}
	old.Edit(InputEdit{StartByte: uint32(at), OldEndByte: uint32(at), NewEndByte: uint32(at + 1), StartPoint: point, OldEndPoint: point, NewEndPoint: Point{Row: point.Row, Column: point.Column + 1}})
	bypasses, verifiers := 0, 0
	incr.ReuseObserver.Lock()
	incr.ReuseObserver.Call = func(event incr.ReuseObservation) {
		if event.Parser == parser {
			if event.Bypassed {
				bypasses++
			} else {
				verifiers++
			}
		}
	}
	incr.ReuseObserver.Unlock()
	defer func() {
		incr.ReuseObserver.Lock()
		incr.ReuseObserver.Call = nil
		incr.ReuseObserver.Unlock()
	}()
	result, err := parser.ParseIncremental(after, old)
	if err != nil || result == nil {
		t.Fatalf("incremental parse: %v", err)
	}
	defer result.Release()
	if bypasses != 1 || verifiers != 0 || !result.hasCertifiedIncrementalReuse() || result.incrementalFreshVerified() {
		t.Fatalf("bypasses=%d verifiers=%d certified=%t fresh=%t", bypasses, verifiers, result.hasCertifiedIncrementalReuse(), result.incrementalFreshVerified())
	}
	fresh, err := NewParser(language).Parse(after)
	if err != nil || fresh == nil {
		t.Fatalf("fresh parse: %v", err)
	}
	defer fresh.Release()
	if !incrementalTreesStructurallyEqual(result, fresh, language) {
		t.Fatal("bypassed tree differs from fresh parse")
	}
	type pair struct{ a, b *Node }
	stack := []pair{{result.RootNode(), fresh.RootNode()}}
	for len(stack) > 0 {
		q := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if q.a.ParseState() != q.b.ParseState() || q.a.PreGotoState() != q.b.PreGotoState() || q.a.dynamicPrecedence != q.b.dynamicPrecedence {
			t.Fatalf("state mismatch at %d", q.a.StartByte())
		}
		for i := 0; i < q.a.ChildCount(); i++ {
			stack = append(stack, pair{q.a.Child(i), q.b.Child(i)})
		}
	}
}

// A reduction pushes its trailing extra leaves again with the goto state and
// stores that state in them, so the stored parse state no longer names the
// shift. Reuse of such a leaf authenticates the shift from the live state and
// the state that was live before the first push.
func TestReuseExtraLeafTargetState(t *testing.T) {
	lang := buildArithmeticLanguage()
	addAction := func(actions ...ParseAction) uint16 {
		lang.ParseActions = append(lang.ParseActions, ParseActionEntry{Actions: actions})
		return uint16(len(lang.ParseActions) - 1)
	}
	lang.ParseTable[1][1] = addAction(ParseAction{Type: ParseActionShift, Extra: true})
	lang.ParseTable[2][1] = addAction(ParseAction{Type: ParseActionShift, Extra: true, State: 4})
	lang.ParseTable[3][1] = addAction(ParseAction{Type: ParseActionShift, Extra: true}, ParseAction{Type: ParseActionShift, State: 4})
	lang.ParseTable[4][1] = addAction(ParseAction{Type: ParseActionReduce, Symbol: 3, ChildCount: 1})
	p := NewParser(lang)
	tok := Token{Symbol: 1, StartByte: 0, EndByte: 1}
	newLeaf := func(preGoto, stored StateID) *Node {
		leaf := &Node{symbol: 1, startByte: 0, endByte: 1, preGotoState: preGoto, parseState: stored}
		leaf.setExtra(true)
		return leaf
	}

	if state, ok := p.reuseExtraLeafTargetState(1, newLeaf(1, 9), tok); !ok || state != 1 {
		t.Fatalf("extra shift that keeps the state = %d, %t; want 1, true", state, ok)
	}
	if state, ok := p.reuseExtraLeafTargetState(2, newLeaf(2, 9), tok); !ok || state != 4 {
		t.Fatalf("extra shift with an explicit target = %d, %t; want 4, true", state, ok)
	}

	notExtra := newLeaf(1, 9)
	notExtra.setExtra(false)
	wrongEnd := tok
	wrongEnd.EndByte = 2
	wrongSymbol := tok
	wrongSymbol.Symbol = 2
	parent := &Node{symbol: 1, startByte: 0, endByte: 1, preGotoState: 1, children: []*Node{newLeaf(1, 9)}}
	parent.setExtra(true)
	for _, tc := range []struct {
		name  string
		state StateID
		leaf  *Node
		tok   Token
	}{
		{"other state before the push", 1, newLeaf(0, 9), tok},
		{"not an extra leaf", 1, notExtra, tok},
		{"token ends elsewhere", 1, newLeaf(1, 9), wrongEnd},
		{"different symbol", 1, newLeaf(1, 9), wrongSymbol},
		{"non-leaf node", 1, parent, tok},
		{"more than one action", 3, newLeaf(3, 9), tok},
		{"not a shift", 4, newLeaf(4, 9), tok},
		{"ordinary shift", 0, newLeaf(0, 9), tok},
	} {
		if state, ok := p.reuseExtraLeafTargetState(tc.state, tc.leaf, tc.tok); ok {
			t.Errorf("%s: accepted with target %d", tc.name, state)
		}
	}
	leaf := newLeaf(1, 9)
	p.reuseExtraLeafTargetState(1, leaf, tok)
	if leaf.PreGotoState() != 1 || leaf.parseState != 9 {
		t.Fatal("authenticating an extra leaf changed its recorded states")
	}
}

// A reduction-repushed named extra has a stored goto distinct from its shift.
// The fallback must not bypass the scanner checkpoint at the token start.
func TestReviewExtraLeafFallbackRequiresScannerCheckpoint(t *testing.T) {
	lang := buildArithmeticLanguage()
	lang.ParseActions = append(lang.ParseActions, ParseActionEntry{Actions: []ParseAction{{Type: ParseActionShift, Extra: true, State: 4}}})
	lang.ParseTable[2][1] = uint16(len(lang.ParseActions) - 1)
	scanner := newC26lCheckpointScanner()
	lang.ExternalScanner = scanner
	arena := newNodeArena(arenaClassFull)
	defer arena.Release()
	if !arena.setExternalScannerCheckpointIdentityForLanguage(lang) {
		t.Fatal("identity")
	}
	leaf := newLeafNodeInArena(arena, 1, true, 0, 3, Point{}, Point{Column: 3})
	leaf.setExtra(true)
	leaf.preGotoState, leaf.parseState = 2, 9
	if !arena.recordExternalScannerLeafCheckpoint(leaf, []byte{1, 2, 3}, []byte{4, 5, 6}) {
		t.Fatal("checkpoint")
	}
	tok := Token{Symbol: 1, StartByte: 0, EndByte: 3}
	p := NewParser(lang)
	if _, ok := p.reuseTargetState(2, leaf, tok); ok {
		t.Fatal("old path accepted the repushed leaf")
	}
	if state, ok := p.reuseExtraLeafTargetState(2, leaf, tok); !ok || state != 4 {
		t.Fatalf("fallback = %d, %t", state, ok)
	}
	ts := &dfaTokenSource{language: lang, externalPayload: scanner.Create(), lastExternalTokenValid: true, lastExternalTokenStartByte: 0, externalTokenStart: []byte{1, 2, 3}}
	if _, ok := canReuseNodeWithExternalScannerCheckpointAtLookahead(ts, 2, leaf, tok.StartByte); !ok {
		t.Fatal("matching start checkpoint rejected")
	}
	ts.externalTokenStart = []byte{9, 9, 9}
	if _, ok := canReuseNodeWithExternalScannerCheckpointAtLookahead(ts, 2, leaf, tok.StartByte); ok {
		t.Fatal("mismatched start checkpoint admitted")
	}
}
