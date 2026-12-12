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
}
