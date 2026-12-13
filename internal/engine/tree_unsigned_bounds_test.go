package engine

import "testing"

// TestTreeUnsignedBounds checks that Node.Text and
// TreeCursor.CurrentNodeText compare unsigned byte offsets against the
// source length before narrowing them to int. On 32-bit targets a
// span shifted by 1<<31 would otherwise narrow to a negative int and
// slice out of range instead of returning empty text.
func TestTreeUnsignedBounds(t *testing.T) {
	const shifted = uint32(1) << 31

	// A synthetic leaf entirely beyond a one-byte source.
	bigLeaf := newTestLeafNode(Symbol(1), true, shifted, shifted+1, Point{Column: shifted}, Point{Column: shifted + 1})
	if got := bigLeaf.Text([]byte("1")); got != "" {
		t.Fatalf("shifted leaf Text = %q, want empty", got)
	}
	// Inverted span.
	inverted := newTestLeafNode(Symbol(1), true, 5, 3, Point{Column: 5}, Point{Column: 3})
	if got := inverted.Text([]byte("12345")); got != "" {
		t.Fatalf("inverted leaf Text = %q, want empty", got)
	}
	// Valid small control keeps its text.
	small := newTestLeafNode(Symbol(1), true, 0, 1, Point{}, Point{Column: 1})
	if got := small.Text([]byte("1")); got != "1" {
		t.Fatalf("small leaf Text = %q, want %q", got, "1")
	}
	var nilNode *Node
	if got := nilNode.Text([]byte("1")); got != "" {
		t.Fatalf("nil leaf Text = %q, want empty", got)
	}

	// The same bounds through a core-backed tree shifted by 1<<31.
	tree := arithmeticCoreView(t, "1")
	defer tree.Release()
	if got := tree.RootNode().Text([]byte("1")); got != "1" {
		t.Fatalf("unshifted core root Text = %q, want %q", got, "1")
	}
	shiftedRoot := tree.RootNodeWithOffset(shifted, Point{})
	if shiftedRoot == nil {
		t.Fatal("RootNodeWithOffset returned nil")
	}
	if shiftedRoot.StartByte() != shifted || shiftedRoot.EndByte() != shifted+1 {
		t.Fatalf("shifted root span = %d-%d, want %d-%d", shiftedRoot.StartByte(), shiftedRoot.EndByte(), shifted, shifted+1)
	}
	if got := shiftedRoot.Text([]byte("1")); got != "" {
		t.Fatalf("shifted core root Text = %q, want empty", got)
	}

	shiftedTree := NewTree(shiftedRoot, []byte("1"), tree.Language())
	defer shiftedTree.Release()
	cursor := NewTreeCursor(shiftedRoot, shiftedTree)
	if got := cursor.CurrentNodeText(); got != "" {
		t.Fatalf("shifted cursor CurrentNodeText = %q, want empty", got)
	}

	plainCursor := NewTreeCursorFromTree(tree)
	if got := plainCursor.CurrentNodeText(); got != "1" {
		t.Fatalf("unshifted cursor CurrentNodeText = %q, want %q", got, "1")
	}

	// UTF16SourceForNode with an inconsistent map whose byte offsets map
	// past the end of its one-unit source: the range lookup must decline
	// (nil, false) instead of slicing beyond the source. A consistent
	// map over the same leaf still returns its unit.
	utf16Tree := &Tree{
		sourceEncoding: InputEncodingUTF16,
		utf16Map: &utf16SourceMap{
			source:         []uint16{'1'},
			utf8:           []byte("1"),
			byteToUnit:     []uint32{0, 2},
			byteBoundary:   []bool{true, true},
			unitToByte:     []uint32{0, 1},
			unitBoundary:   []bool{true, true},
			lineStartUnits: []uint32{0},
			lineStartBytes: []uint32{0},
		},
	}
	if got, ok := utf16Tree.UTF16SourceForNode(small); ok || got != nil {
		t.Fatalf("inconsistent UTF16SourceForNode = %v, %t; want nil, false", got, ok)
	}
	utf16Tree.utf16Map.byteToUnit = []uint32{0, 1}
	if got, ok := utf16Tree.UTF16SourceForNode(small); !ok || len(got) != 1 || got[0] != '1' {
		t.Fatalf("consistent UTF16SourceForNode = %v, %t; want ['1'], true", got, ok)
	}

	// A valid coordinate map can outlive access to the UTF-16 source.
	utf16Tree.sourceEncoding = InputEncodingUTF8
	if rng, ok := utf16Tree.UTF16RangeForNode(small); !ok || rng.StartCodeUnit != 0 || rng.EndCodeUnit != 1 || utf16Tree.SourceUTF16() != nil {
		t.Fatalf("expected valid range [0,1) with no UTF-16 source, got %+v, %t", rng, ok)
	}
	if got, ok := utf16Tree.UTF16SourceForNode(small); ok || got != nil {
		t.Fatalf("missing UTF16SourceForNode = %v, %t; want nil, false", got, ok)
	}
}
