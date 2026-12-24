package engine

import (
	"reflect"
	"testing"
	"unsafe"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

func TestTreeCursorNew(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)
	root := tree.RootNode()

	c := NewTreeCursor(root, tree)
	if c.CurrentNode() != root {
		t.Fatal("CurrentNode should be root")
	}
	if c.Depth() != 0 {
		t.Fatalf("Depth at root should be 0, got %d", c.Depth())
	}
}

func TestTreeCursorCoreInheritedFieldUnderExtra(t *testing.T) {
	// The first visible child is below an extra hidden node. Its node field is
	// inherited (fieldIDs[0] == 1), but the cursor field stops at the extra node
	// (cursorFields[0] == 0).
	first := newTestLeafNode(1, true, 0, 1, Point{}, Point{Column: 1})
	second := newTestLeafNode(1, true, 1, 2, Point{Column: 1}, Point{Column: 2})
	root := newTestParentNode(2, true, []*Node{first, second}, []FieldID{1, 1}, 0)
	root.owner.synthetic.cursorFields = []FieldID{0, 1}
	tree := NewTree(root, []byte("ab"), queryTestLanguage())
	c := NewTreeCursorFromTree(tree)
	if !c.GotoChildByFieldID(1) || c.CurrentNode() != second || c.CurrentFieldID() != 1 {
		t.Fatalf("cursor landed on %p with field %d, want second child %p with field 1", c.CurrentNode(), c.CurrentFieldID(), second)
	}
	c = NewTreeCursorFromTree(tree)
	if !c.GotoChildByFieldName("name") || c.CurrentNode() != second || c.CurrentFieldID() != 1 {
		t.Fatalf("field-name lookup landed on %p with field %d", c.CurrentNode(), c.CurrentFieldID())
	}
	reader := publicQueryReader{}
	if reader.ChildHasField(root, 0, 1, tree.language) {
		t.Error("cursor field under extra must be absent")
	}
	if !reader.ChildHasField(root, 1, 1, tree.language) {
		t.Error("cursor field on second child must be present")
	}
	for _, pattern := range []string{"(_ name: (_) @c)", "(_ !name) @n"} {
		q, err := NewQuery(pattern, tree.language)
		if err != nil {
			t.Fatal(err)
		}
		type capture struct {
			pattern int
			name    string
			start   uint32
		}
		collect := func(ms []QueryMatch) []capture {
			var out []capture
			for _, m := range ms {
				for _, c := range m.Captures {
					out = append(out, capture{m.PatternIndex, c.CaptureName, c.Node.StartByte()})
				}
			}
			return out
		}
		gotExec := collect(q.Execute(tree))
		cursor := q.Exec(tree.RootNode(), tree.language, nil)
		var matches []QueryMatch
		for {
			m, ok := cursor.NextMatch()
			if !ok {
				break
			}
			matches = append(matches, m)
		}
		gotCursor := collect(matches)
		if !reflect.DeepEqual(gotExec, gotCursor) {
			t.Fatalf("%s: execute %v != cursor %v", pattern, gotExec, gotCursor)
		}
	}
}

func TestTreeCursorNewWithNilNodeIsSafe(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)
	c := NewTreeCursor(nil, tree)
	if c.CurrentNode() != nil {
		t.Fatal("CurrentNode should be nil")
	}
	if c.GotoFirstChild() {
		t.Fatal("GotoFirstChild should fail on nil node cursor")
	}
	if c.GotoNextSibling() {
		t.Fatal("GotoNextSibling should fail on nil node cursor")
	}
	if c.GotoChildByFieldID(1) {
		t.Fatal("GotoChildByFieldID should fail on nil node cursor")
	}
}

func TestTreeCursorFromNilTreeIsSafe(t *testing.T) {
	c := NewTreeCursorFromTree(nil)
	if c.CurrentNode() != nil {
		t.Fatal("CurrentNode should be nil")
	}
	if c.Depth() != 0 {
		t.Fatalf("Depth should be 0, got %d", c.Depth())
	}
	if c.GotoFirstChild() {
		t.Fatal("GotoFirstChild should fail for nil tree cursor")
	}
}

func TestTreeCursorGotoFirstChild(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	c := NewTreeCursor(tree.RootNode(), tree)

	if !c.GotoFirstChild() {
		t.Fatal("GotoFirstChild should succeed on program node")
	}
	// First child of program is function_declaration
	if c.CurrentNode().Symbol() != Symbol(5) {
		t.Fatalf("expected function_declaration (5), got %d", c.CurrentNode().Symbol())
	}
	if c.Depth() != 1 {
		t.Fatalf("Depth should be 1, got %d", c.Depth())
	}

	// Descend again: first child of function_declaration is "func" keyword
	if !c.GotoFirstChild() {
		t.Fatal("GotoFirstChild should succeed on function_declaration")
	}
	if c.CurrentNode().Symbol() != Symbol(8) {
		t.Fatalf("expected func keyword (8), got %d", c.CurrentNode().Symbol())
	}
	if c.Depth() != 2 {
		t.Fatalf("Depth should be 2, got %d", c.Depth())
	}
}

func TestTreeCursorGotoNextSibling(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	c := NewTreeCursor(tree.RootNode(), tree)
	c.GotoFirstChild() // function_declaration
	c.GotoFirstChild() // "func" keyword

	// Traverse siblings: func -> identifier -> parameter_list -> block
	expected := []Symbol{1, 13, 14}
	for i, sym := range expected {
		if !c.GotoNextSibling() {
			t.Fatalf("GotoNextSibling should succeed at step %d", i)
		}
		if c.CurrentNode().Symbol() != sym {
			t.Fatalf("step %d: expected symbol %d, got %d", i, sym, c.CurrentNode().Symbol())
		}
	}

	// No more siblings
	if c.GotoNextSibling() {
		t.Fatal("GotoNextSibling should return false at last sibling")
	}
}

func TestTreeCursorGotoPrevSibling(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	c := NewTreeCursor(tree.RootNode(), tree)
	c.GotoFirstChild() // function_declaration
	c.GotoFirstChild() // "func" keyword

	// Move to last sibling
	for c.GotoNextSibling() {
	}
	// Now at block (14)
	if c.CurrentNode().Symbol() != Symbol(14) {
		t.Fatalf("expected block (14), got %d", c.CurrentNode().Symbol())
	}

	// Go back: block -> parameter_list -> identifier -> func
	expected := []Symbol{13, 1, 8}
	for i, sym := range expected {
		if !c.GotoPrevSibling() {
			t.Fatalf("GotoPrevSibling should succeed at step %d", i)
		}
		if c.CurrentNode().Symbol() != sym {
			t.Fatalf("step %d: expected symbol %d, got %d", i, sym, c.CurrentNode().Symbol())
		}
	}

	// No more prev siblings
	if c.GotoPrevSibling() {
		t.Fatal("GotoPrevSibling should return false at first sibling")
	}
}

func TestTreeCursorGotoParent(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	c := NewTreeCursor(tree.RootNode(), tree)
	c.GotoFirstChild() // function_declaration
	c.GotoFirstChild() // "func" keyword

	if !c.GotoParent() {
		t.Fatal("GotoParent should succeed")
	}
	if c.CurrentNode().Symbol() != Symbol(5) {
		t.Fatalf("expected function_declaration (5), got %d", c.CurrentNode().Symbol())
	}
	if c.Depth() != 1 {
		t.Fatalf("Depth should be 1, got %d", c.Depth())
	}

	if !c.GotoParent() {
		t.Fatal("GotoParent should succeed to root")
	}
	if c.CurrentNode().Symbol() != Symbol(7) {
		t.Fatalf("expected program (7), got %d", c.CurrentNode().Symbol())
	}
	if c.Depth() != 0 {
		t.Fatalf("Depth should be 0, got %d", c.Depth())
	}
}

func TestTreeCursorGotoLastChild(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	c := NewTreeCursor(tree.RootNode(), tree)
	c.GotoFirstChild() // function_declaration

	if !c.GotoLastChild() {
		t.Fatal("GotoLastChild should succeed")
	}
	// Last child of function_declaration is block (14)
	if c.CurrentNode().Symbol() != Symbol(14) {
		t.Fatalf("expected block (14), got %d", c.CurrentNode().Symbol())
	}
}

func TestTreeCursorAtLeaf(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	c := NewTreeCursor(tree.RootNode(), tree)
	c.GotoFirstChild() // function_declaration
	c.GotoFirstChild() // "func" keyword (leaf)

	if c.GotoFirstChild() {
		t.Fatal("GotoFirstChild should return false on leaf node")
	}
	if c.GotoLastChild() {
		t.Fatal("GotoLastChild should return false on leaf node")
	}
}

func TestTreeCursorBoundary(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	c := NewTreeCursor(tree.RootNode(), tree)

	// At root: parent should fail
	if c.GotoParent() {
		t.Fatal("GotoParent at root should return false")
	}

	// At root: siblings should fail
	if c.GotoNextSibling() {
		t.Fatal("GotoNextSibling at root should return false")
	}
	if c.GotoPrevSibling() {
		t.Fatal("GotoPrevSibling at root should return false")
	}
}

func TestTreeCursorFromTree(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	c := NewTreeCursorFromTree(tree)
	if c.CurrentNode() != tree.RootNode() {
		t.Fatal("NewTreeCursorFromTree should start at root")
	}
	if c.Depth() != 0 {
		t.Fatalf("Depth should be 0, got %d", c.Depth())
	}
}

func TestTreeCursorCurrentFieldID(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	// buildSimpleTree: function_declaration children have fields:
	// [0: func(no field), 1: identifier(name=1), 2: parameter_list(parameters=5), 3: block(body=2)]
	c := NewTreeCursor(tree.RootNode(), tree)
	c.GotoFirstChild() // function_declaration
	c.GotoFirstChild() // "func" keyword — no field

	if fid := c.CurrentFieldID(); fid != 0 {
		t.Fatalf("func keyword should have field ID 0, got %d", fid)
	}

	c.GotoNextSibling() // identifier — field "name" (1)
	if fid := c.CurrentFieldID(); fid != FieldID(1) {
		t.Fatalf("identifier should have field ID 1 (name), got %d", fid)
	}

	c.GotoNextSibling() // parameter_list — field "parameters" (5)
	if fid := c.CurrentFieldID(); fid != FieldID(5) {
		t.Fatalf("parameter_list should have field ID 5 (parameters), got %d", fid)
	}

	c.GotoNextSibling() // block — field "body" (2)
	if fid := c.CurrentFieldID(); fid != FieldID(2) {
		t.Fatalf("block should have field ID 2 (body), got %d", fid)
	}
}

func TestTreeCursorCurrentFieldName(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	c := NewTreeCursor(tree.RootNode(), tree)
	c.GotoFirstChild() // function_declaration
	c.GotoFirstChild() // "func" keyword

	if name := c.CurrentFieldName(); name != "" {
		t.Fatalf("func keyword should have empty field name, got %q", name)
	}

	c.GotoNextSibling() // identifier
	if name := c.CurrentFieldName(); name != "name" {
		t.Fatalf("identifier field name should be 'name', got %q", name)
	}

	c.GotoNextSibling() // parameter_list
	if name := c.CurrentFieldName(); name != "parameters" {
		t.Fatalf("parameter_list field name should be 'parameters', got %q", name)
	}

	c.GotoNextSibling() // block
	if name := c.CurrentFieldName(); name != "body" {
		t.Fatalf("block field name should be 'body', got %q", name)
	}
}

func TestTreeCursorGotoChildByFieldName(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	c := NewTreeCursor(tree.RootNode(), tree)
	c.GotoFirstChild() // function_declaration

	if !c.GotoChildByFieldName("body") {
		t.Fatal("GotoChildByFieldName('body') should succeed")
	}
	if c.CurrentNode().Symbol() != Symbol(14) {
		t.Fatalf("expected block (14), got %d", c.CurrentNode().Symbol())
	}

	// Go back to function_declaration and try "name"
	c.GotoParent()
	if !c.GotoChildByFieldName("name") {
		t.Fatal("GotoChildByFieldName('name') should succeed")
	}
	if c.CurrentNode().Symbol() != Symbol(1) {
		t.Fatalf("expected identifier (1), got %d", c.CurrentNode().Symbol())
	}

	// Non-existent field
	c.GotoParent()
	if c.GotoChildByFieldName("nonexistent") {
		t.Fatal("GotoChildByFieldName('nonexistent') should return false")
	}
}

func TestTreeCursorGotoChildByFieldIDZeroSentinel(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)
	c := NewTreeCursor(tree.RootNode(), tree)
	c.GotoFirstChild() // function_declaration

	if c.GotoChildByFieldID(0) {
		t.Fatal("GotoChildByFieldID(0) should fail; 0 is the no-field sentinel")
	}
}

func TestTreeCursorFieldIDAtRoot(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	c := NewTreeCursor(tree.RootNode(), tree)
	if fid := c.CurrentFieldID(); fid != 0 {
		t.Fatalf("field ID at root should be 0, got %d", fid)
	}
	if name := c.CurrentFieldName(); name != "" {
		t.Fatalf("field name at root should be empty, got %q", name)
	}
}

func TestTreeCursorGotoFirstNamedChild(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	c := NewTreeCursor(tree.RootNode(), tree)
	c.GotoFirstChild() // function_declaration

	// function_declaration children: func(anon), identifier(named), parameter_list(named), block(named)
	// GotoFirstNamedChild should skip "func" keyword and land on identifier
	if !c.GotoFirstNamedChild() {
		t.Fatal("GotoFirstNamedChild should succeed")
	}
	if c.CurrentNode().Symbol() != Symbol(1) {
		t.Fatalf("expected identifier (1), got %d", c.CurrentNode().Symbol())
	}
}

func TestTreeCursorGotoNextNamedSibling(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	c := NewTreeCursor(tree.RootNode(), tree)
	c.GotoFirstChild()      // function_declaration
	c.GotoFirstNamedChild() // identifier

	// Next named sibling: parameter_list (13)
	if !c.GotoNextNamedSibling() {
		t.Fatal("GotoNextNamedSibling should succeed")
	}
	if c.CurrentNode().Symbol() != Symbol(13) {
		t.Fatalf("expected parameter_list (13), got %d", c.CurrentNode().Symbol())
	}

	// Next named sibling: block (14)
	if !c.GotoNextNamedSibling() {
		t.Fatal("GotoNextNamedSibling should succeed")
	}
	if c.CurrentNode().Symbol() != Symbol(14) {
		t.Fatalf("expected block (14), got %d", c.CurrentNode().Symbol())
	}

	// No more named siblings
	if c.GotoNextNamedSibling() {
		t.Fatal("GotoNextNamedSibling should return false at end")
	}
}

func TestTreeCursorGotoPrevNamedSibling(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	c := NewTreeCursor(tree.RootNode(), tree)
	c.GotoFirstChild() // function_declaration
	c.GotoLastChild()  // block (14, named)

	// Prev named sibling: parameter_list (13)
	if !c.GotoPrevNamedSibling() {
		t.Fatal("GotoPrevNamedSibling should succeed")
	}
	if c.CurrentNode().Symbol() != Symbol(13) {
		t.Fatalf("expected parameter_list (13), got %d", c.CurrentNode().Symbol())
	}

	// Prev named sibling: identifier (1) — skips "func" keyword
	if !c.GotoPrevNamedSibling() {
		t.Fatal("GotoPrevNamedSibling should succeed")
	}
	if c.CurrentNode().Symbol() != Symbol(1) {
		t.Fatalf("expected identifier (1), got %d", c.CurrentNode().Symbol())
	}

	// No more prev named siblings (func keyword is anonymous)
	if c.GotoPrevNamedSibling() {
		t.Fatal("GotoPrevNamedSibling should return false — func keyword is anonymous")
	}
}

func TestTreeCursorGotoLastNamedChild(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	c := NewTreeCursor(tree.RootNode(), tree)
	c.GotoFirstChild() // function_declaration

	// Last named child: block (14)
	if !c.GotoLastNamedChild() {
		t.Fatal("GotoLastNamedChild should succeed")
	}
	if c.CurrentNode().Symbol() != Symbol(14) {
		t.Fatalf("expected block (14), got %d", c.CurrentNode().Symbol())
	}

	// Test on parameter_list which has only anonymous children: "(" and ")"
	c.GotoParent()                       // back to function_declaration
	c.GotoChildByFieldName("parameters") // parameter_list
	if c.GotoFirstNamedChild() {
		t.Fatal("GotoFirstNamedChild should return false on parameter_list with only anonymous children")
	}
	if c.GotoLastNamedChild() {
		t.Fatal("GotoLastNamedChild should return false on parameter_list with only anonymous children")
	}
}

func TestTreeCursorGotoFirstChildForByte(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)
	// Tree: func main() { 42 }
	// function_declaration children:
	//   func(0-4), identifier(5-9), parameter_list(9-11), block(14-16? endByte from tree)

	c := NewTreeCursor(tree.RootNode(), tree)
	c.GotoFirstChild() // function_declaration

	// Byte 6 is inside "main" (5-9), so first child where endByte > 6 is identifier
	if idx := c.GotoFirstChildForByte(6); idx != 1 {
		t.Fatalf("GotoFirstChildForByte(6) index: got %d, want 1", idx)
	}
	if c.CurrentNode().Symbol() != Symbol(1) {
		t.Fatalf("expected identifier (1), got %d", c.CurrentNode().Symbol())
	}

	// Go back and try byte 0, should land on "func" keyword
	c.GotoParent()
	if idx := c.GotoFirstChildForByte(0); idx != 0 {
		t.Fatalf("GotoFirstChildForByte(0) index: got %d, want 0", idx)
	}
	if c.CurrentNode().Symbol() != Symbol(8) {
		t.Fatalf("expected func keyword (8), got %d", c.CurrentNode().Symbol())
	}

	// Try byte 15, should land on block (which contains number at 14-16)
	c.GotoParent()
	if idx := c.GotoFirstChildForByte(15); idx != 3 {
		t.Fatalf("GotoFirstChildForByte(15) index: got %d, want 3", idx)
	}
	if c.CurrentNode().Symbol() != Symbol(14) {
		t.Fatalf("expected block (14), got %d", c.CurrentNode().Symbol())
	}
}

func TestTreeCursorGotoFirstChildForByteOutOfRange(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	c := NewTreeCursor(tree.RootNode(), tree)
	c.GotoFirstChild() // function_declaration

	// Byte way past end of all children
	if idx := c.GotoFirstChildForByte(9999); idx != -1 {
		t.Fatalf("GotoFirstChildForByte with out-of-range byte should return -1, got %d", idx)
	}

	// Leaf node
	c.GotoFirstChild() // "func" keyword
	if idx := c.GotoFirstChildForByte(0); idx != -1 {
		t.Fatalf("GotoFirstChildForByte on leaf should return -1, got %d", idx)
	}
}

func TestTreeCursorGotoFirstChildForPoint(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)
	// All nodes in buildSimpleTree are on row 0 with column == byte offset

	c := NewTreeCursor(tree.RootNode(), tree)
	c.GotoFirstChild() // function_declaration

	// Point at column 6 (inside "main") should land on identifier
	if idx := c.GotoFirstChildForPoint(Point{Row: 0, Column: 6}); idx != 1 {
		t.Fatalf("GotoFirstChildForPoint index: got %d, want 1", idx)
	}
	if c.CurrentNode().Symbol() != Symbol(1) {
		t.Fatalf("expected identifier (1), got %d", c.CurrentNode().Symbol())
	}

	// Point at column 0 should land on "func" keyword
	c.GotoParent()
	if idx := c.GotoFirstChildForPoint(Point{Row: 0, Column: 0}); idx != 0 {
		t.Fatalf("GotoFirstChildForPoint(0,0) index: got %d, want 0", idx)
	}
	if c.CurrentNode().Symbol() != Symbol(8) {
		t.Fatalf("expected func keyword (8), got %d", c.CurrentNode().Symbol())
	}
}

func TestTreeCursorGotoFirstChildForByteExactBoundary(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)
	c := NewTreeCursor(tree.RootNode(), tree)
	c.GotoFirstChild() // function_declaration

	// targetByte == endByte of "func" (4) should pick the next child (identifier).
	if idx := c.GotoFirstChildForByte(4); idx != 1 {
		t.Fatalf("GotoFirstChildForByte(4) index: got %d, want 1", idx)
	}
	if c.CurrentNode().Symbol() != Symbol(1) {
		t.Fatalf("expected identifier (1), got %d", c.CurrentNode().Symbol())
	}
}

func buildMultiRowCursorTree() *Tree {
	c0 := newTestLeafNode(Symbol(1), true, 0, 3, Point{Row: 0, Column: 0}, Point{Row: 0, Column: 3})
	c1 := newTestLeafNode(Symbol(2), true, 4, 8, Point{Row: 1, Column: 0}, Point{Row: 1, Column: 4})
	c2 := newTestLeafNode(Symbol(3), true, 9, 14, Point{Row: 2, Column: 0}, Point{Row: 2, Column: 5})
	root := newTestParentNode(Symbol(4), true, []*Node{c0, c1, c2}, []FieldID{0, 0, 0}, 0)
	return NewTree(root, []byte("aaa\nbbbb\nccccc"), nil)
}

func TestTreeCursorGotoFirstChildForPointMultiRow(t *testing.T) {
	tree := buildMultiRowCursorTree()
	c := NewTreeCursorFromTree(tree)

	if idx := c.GotoFirstChildForPoint(Point{Row: 1, Column: 1}); idx != 1 {
		t.Fatalf("GotoFirstChildForPoint(Row1) index: got %d, want 1", idx)
	}
	if c.CurrentNode().Symbol() != Symbol(2) {
		t.Fatalf("expected symbol 2, got %d", c.CurrentNode().Symbol())
	}

	c.GotoParent()
	if idx := c.GotoFirstChildForPoint(Point{Row: 0, Column: 3}); idx != 1 {
		t.Fatalf("GotoFirstChildForPoint(boundary) index: got %d, want 1", idx)
	}
}

func TestTreeCursorGotoParentThenGotoNextSibling(t *testing.T) {
	leafA := newTestLeafNode(Symbol(1), true, 0, 1, Point{Row: 0, Column: 0}, Point{Row: 0, Column: 1})
	leafB := newTestLeafNode(Symbol(2), true, 1, 2, Point{Row: 0, Column: 1}, Point{Row: 0, Column: 2})
	child0 := newTestParentNode(Symbol(3), true, []*Node{leafA}, []FieldID{0}, 0)
	child1 := newTestParentNode(Symbol(4), true, []*Node{leafB}, []FieldID{0}, 0)
	root := newTestParentNode(Symbol(5), true, []*Node{child0, child1}, []FieldID{0, 0}, 0)
	tree := NewTree(root, []byte("ab"), nil)
	c := NewTreeCursorFromTree(tree)

	if !c.GotoFirstChild() { // child0
		t.Fatal("GotoFirstChild should succeed")
	}
	if !c.GotoFirstChild() { // leafA
		t.Fatal("GotoFirstChild on child0 should succeed")
	}
	if !c.GotoParent() { // back to child0
		t.Fatal("GotoParent should succeed")
	}
	if !c.GotoNextSibling() { // child1
		t.Fatal("GotoNextSibling after GotoParent should succeed")
	}
	if c.CurrentNode().Symbol() != Symbol(4) {
		t.Fatalf("expected symbol 4, got %d", c.CurrentNode().Symbol())
	}
}

func TestTreeCursorReset(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	c := NewTreeCursorFromTree(tree)
	c.GotoFirstChild() // function_declaration
	c.GotoFirstChild() // "func" keyword

	if c.Depth() != 2 {
		t.Fatalf("expected depth 2, got %d", c.Depth())
	}

	// Reset to root
	c.Reset(tree.RootNode())
	if c.Depth() != 0 {
		t.Fatalf("after Reset, depth should be 0, got %d", c.Depth())
	}
	if c.CurrentNode() != tree.RootNode() {
		t.Fatal("after Reset, CurrentNode should be the new root")
	}

	// Verify navigation still works after reset
	if !c.GotoFirstChild() {
		t.Fatal("GotoFirstChild should work after Reset")
	}
}

func TestTreeCursorResetZeroValue(t *testing.T) {
	var c TreeCursor
	c.Reset(nil)
	if c.CurrentNode() != nil {
		t.Fatal("CurrentNode should be nil after Reset(nil)")
	}
	if c.Depth() != 0 {
		t.Fatalf("Depth should be 0, got %d", c.Depth())
	}
	if c.GotoFirstChild() {
		t.Fatal("GotoFirstChild should fail after Reset(nil)")
	}
}

func TestTreeCursorResetTree(t *testing.T) {
	lang := queryTestLanguage()
	tree1 := buildSimpleTree(lang)
	tree2 := buildSimpleTree(lang)

	c := NewTreeCursorFromTree(tree1)
	c.GotoFirstChild()
	c.GotoFirstChild()

	c.ResetTree(tree2)
	if c.CurrentNode() != tree2.RootNode() {
		t.Fatal("ResetTree should place cursor at new tree root")
	}
	if c.Depth() != 0 {
		t.Fatalf("Depth should be 0 after ResetTree, got %d", c.Depth())
	}
	if !c.GotoFirstChild() {
		t.Fatal("GotoFirstChild should work after ResetTree")
	}
}

func TestTreeCursorResetTreeNil(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)
	c := NewTreeCursorFromTree(tree)
	c.GotoFirstChild()

	c.ResetTree(nil)
	if c.CurrentNode() != nil {
		t.Fatal("CurrentNode should be nil after ResetTree(nil)")
	}
	if c.GotoFirstChild() {
		t.Fatal("GotoFirstChild should fail after ResetTree(nil)")
	}
}

func TestTreeCursorCopy(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	c := NewTreeCursorFromTree(tree)
	c.GotoFirstChild() // function_declaration
	c.GotoFirstChild() // "func" keyword

	cp := c.Copy()

	// Both should be at the same node
	if cp.CurrentNode() != c.CurrentNode() {
		t.Fatal("Copy should point to same node")
	}
	if cp.Depth() != c.Depth() {
		t.Fatal("Copy should have same depth")
	}

	// Moving the copy should not affect the original
	cp.GotoNextSibling() // identifier
	if cp.CurrentNode().Symbol() == c.CurrentNode().Symbol() {
		t.Fatal("moving copy should not affect original")
	}
	if c.CurrentNode().Symbol() != Symbol(8) {
		t.Fatalf("original should still be at func (8), got %d", c.CurrentNode().Symbol())
	}
}

func TestTreeCursorDFSTraversal(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	// Collect nodes via Walk
	var walkSymbols []Symbol
	Walk(tree.RootNode(), func(n *Node, depth int) WalkAction {
		walkSymbols = append(walkSymbols, n.Symbol())
		return WalkContinue
	})

	// Collect nodes via cursor DFS
	var cursorSymbols []Symbol
	c := NewTreeCursorFromTree(tree)
	// Iterative DFS using cursor
	reachedRoot := false
	for !reachedRoot {
		cursorSymbols = append(cursorSymbols, c.CurrentNode().Symbol())

		// Try to go deeper
		if c.GotoFirstChild() {
			continue
		}
		// Try next sibling
		if c.GotoNextSibling() {
			continue
		}
		// Go up until we can go to a sibling or reach root
		for {
			if !c.GotoParent() {
				reachedRoot = true
				break
			}
			if c.GotoNextSibling() {
				break
			}
		}
	}

	if len(cursorSymbols) != len(walkSymbols) {
		t.Fatalf("cursor DFS found %d nodes, Walk found %d", len(cursorSymbols), len(walkSymbols))
	}
	for i := range walkSymbols {
		if cursorSymbols[i] != walkSymbols[i] {
			t.Fatalf("node %d: cursor got symbol %d, Walk got %d", i, cursorSymbols[i], walkSymbols[i])
		}
	}
}

func TestTreeCursorConvenienceAccessors(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	c := NewTreeCursorFromTree(tree)
	c.GotoFirstChild() // function_declaration

	if typ := c.CurrentNodeType(); typ != "function_declaration" {
		t.Fatalf("expected 'function_declaration', got %q", typ)
	}
	if !c.CurrentNodeIsNamed() {
		t.Fatal("function_declaration should be named")
	}

	c.GotoFirstChild() // "func" keyword
	if typ := c.CurrentNodeType(); typ != "func" {
		t.Fatalf("expected 'func', got %q", typ)
	}
	if c.CurrentNodeIsNamed() {
		t.Fatal("func keyword should not be named")
	}
	if text := c.CurrentNodeText(); text != "func" {
		t.Fatalf("expected text 'func', got %q", text)
	}

	c.GotoNextSibling() // identifier "main"
	if text := c.CurrentNodeText(); text != "main" {
		t.Fatalf("expected text 'main', got %q", text)
	}
}

func TestTreeCursorBoundTree(t *testing.T) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)
	bt := Bind(tree)

	c := bt.TreeCursor()
	if c.CurrentNode() != tree.RootNode() {
		t.Fatal("BoundTree.TreeCursor should start at root")
	}

	c.GotoFirstChild() // function_declaration
	if typ := c.CurrentNodeType(); typ != "function_declaration" {
		t.Fatalf("expected 'function_declaration', got %q", typ)
	}
}

func BenchmarkTreeCursorDFS(b *testing.B) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)
	c := NewTreeCursorFromTree(tree)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.Reset(tree.RootNode())
		reachedRoot := false
		for !reachedRoot {
			_ = c.CurrentNode()
			if c.GotoFirstChild() {
				continue
			}
			if c.GotoNextSibling() {
				continue
			}
			for {
				if !c.GotoParent() {
					reachedRoot = true
					break
				}
				if c.GotoNextSibling() {
					break
				}
			}
		}
	}
}

func BenchmarkWalkDFS(b *testing.B) {
	lang := queryTestLanguage()
	tree := buildSimpleTree(lang)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		Walk(tree.RootNode(), func(n *Node, depth int) WalkAction {
			_ = n
			return WalkContinue
		})
	}
}

// arithmeticCoreView bypasses admission so the tests can inspect a small core tree.
func arithmeticCoreView(t *testing.T, src string) *Tree {
	t.Helper()
	lang := buildArithmeticLanguage()
	ccoreTablesMu.Lock()
	st := ccoreLanguageTablesForLocked(lang)
	ccoreTablesMu.Unlock()
	p, err := st.get(lang)
	if err != nil {
		t.Fatal(err)
	}
	ct, stop := p.Parse([]byte(src))
	if stop != "" || ct == nil || ct.Root() == 0 {
		t.Fatalf("core parse %q: %s", src, stop)
	}
	var end ccoreConvEnd
	tree := ccorePublishTree(ct, []byte(src), lang, st, &ccore.Ledger{}, &end)
	if tree == nil {
		t.Fatal("core tree unavailable")
	}
	return tree
}

// TestCcoreViewsSharedSlot: a record that is at two places of a tree has a Node for each.
func TestCcoreViewsSharedSlot(t *testing.T) {
	tree := arithmeticCoreView(t, "1+2")
	defer tree.Release()
	o := tree.ccoreOwnerOf()
	if o == nil || !o.isLiveCore() {
		t.Fatal("missing core owner")
	}
	child, ok := o.rd.Child(*tree.root.core(), 0)
	if !ok {
		t.Fatal("missing child")
	}
	first := o.nodeOf(&child, 0)
	child.Index++
	second := o.nodeOf(&child, first.val.Index)
	if first == second || first.Parent() != tree.root || second.Parent() != first || first.val.H != second.val.H {
		t.Fatal("a record at two places does not have a Node with its own parent for each")
	}
	if o.nodeOf(&child, first.val.Index) != second || o.nodeAt(first.val.Index) != first {
		t.Fatal("a place got another Node the second time")
	}
	for _, index := range []uint32{o.rd.S.VisibleDescendants(tree.root.val.H) + 1, 1 << 20, 1<<32 - 1} {
		if n := o.nodeFor(index); n != nil {
			t.Fatalf("there is a node with the index %d behind the last one: %v", index, n)
		}
	}
}

// TestBlockListPlaces: a value keeps its address and its place while the list grows, and no
// place is given out twice. A run that is longer than a block has a block for itself.
func TestBlockListPlaces(t *testing.T) {
	type run struct {
		values []int
		place  uint32
	}
	var l blockList[int]
	var runs []run
	for i := 0; i < 2000; i++ {
		n := 1 + i%7
		if i%500 == 499 {
			n = 1500
		}
		values, place := l.take(n, maxKidBlock)
		if len(values) != n || cap(values) != n || place == 0 {
			t.Fatalf("run %d: %d values with room for %d at place %d, want %d", i, len(values), cap(values), place, n)
		}
		for j := range values {
			if values[j] != 0 {
				t.Fatalf("run %d: value %d was given out before, to run %d", i, j, values[j]-1)
			}
			values[j] = i + 1
		}
		runs = append(runs, run{values, place})
	}
	for i, r := range runs {
		got := l.run(r.place)
		if l.at(r.place) != &r.values[0] || len(got) < len(r.values) || &got[len(r.values)-1] != &r.values[len(r.values)-1] {
			t.Fatalf("run %d is no longer at place %d", i, r.place)
		}
		for j, v := range r.values {
			if v != i+1 {
				t.Fatalf("run %d: value %d belongs to run %d", i, j, v-1)
			}
		}
	}
}

func TestCcoreViewsErrorRootCopy(t *testing.T) {
	tree := arithmeticCoreView(t, "?")
	defer tree.Release()
	if !tree.root.IsError() || !tree.root.HasError() {
		t.Fatal("setup: expected an ERROR root")
	}
	o := tree.ccoreOwnerOf()
	h := o.ct.Root()
	if h&1 != 0 {
		t.Fatal("setup: expected a heap record")
	}
	// Give the error record zero cost so publication itself must set HasError.
	// The core store has no public constructor for this record shape.
	pages := reflect.ValueOf(o.rd.S).Elem().FieldByName("recs")
	pageSize := pages.Type().Elem().Elem().Len()
	index := int(h >> 1)
	cost := pages.Index(index / pageSize).Elem().Index(index % pageSize).FieldByName("errorCost")
	costPtr := (*uint32)(unsafe.Pointer(cost.UnsafeAddr()))
	old := *costPtr
	*costPtr = 0
	defer func() { *costPtr = old }()
	if o.rd.HasError(o.rd.RootNode(h)) {
		t.Fatal("setup: core error cost remains nonzero")
	}
	cp := tree.Copy()
	if cp == nil || !cp.root.IsError() || !cp.root.HasError() {
		t.Fatalf("copy of ERROR root: %#v", cp)
	}
	cp.Release()
}

// coreRecordField and coreChildSlot let a fixture arrange records after parsing.
func coreRecordField(o *treeOwner, h ccore.Handle, name string) reflect.Value {
	store := reflect.ValueOf(o.rd.S).Elem()
	pages := store.FieldByName("recs")
	pageSize := pages.Type().Elem().Elem().Len()
	i := int(h >> 1)
	page, off := i/pageSize, i%pageSize
	if f := pages.Index(page).Elem().Index(off).FieldByName(name); f.IsValid() {
		return f
	}
	return store.FieldByName("refs").Index(page).Elem().FieldByName("meta").Index(off).FieldByName(name)
}

func coreChildSlot(o *treeOwner, slot uint32) *ccore.Handle {
	pages := reflect.ValueOf(o.rd.S).Elem().FieldByName("kids")
	pageSize := pages.Type().Elem().Elem().Len()
	entry := pages.Index(int(slot) / pageSize).Elem().Index(int(slot) % pageSize)
	return (*ccore.Handle)(unsafe.Pointer(entry.UnsafeAddr()))
}

func TestCcoreViewsInheritedFieldUnderExtra(t *testing.T) {
	tree := arithmeticCoreView(t, "1+2")
	defer tree.Release()
	o := tree.ccoreOwnerOf()
	rh := o.ct.Root()
	start, count := o.rd.S.ChildSlots(rh)
	if count < 3 || ccore.LargeSlot(start) {
		t.Fatalf("setup: child slots %d/%d handles=%v", start, count, o.rd.S.Children(rh))
	}
	first, second := coreChildSlot(o, start), coreChildSlot(o, start+1)
	oldFirst, oldSecond := *first, *second
	if oldFirst&1 != 0 || oldSecond&1 == 0 {
		t.Fatal("setup: expected an internal node and an inline token")
	}
	flags := (*uint16)(unsafe.Pointer(coreRecordField(o, oldFirst, "flags").UnsafeAddr()))
	visible := (*uint32)(unsafe.Pointer(coreRecordField(o, rh, "visibleChildCount").UnsafeAddr()))
	oldFlags, oldVisible := *flags, *visible
	production := (*uint16)(unsafe.Pointer(coreRecordField(o, rh, "productionID").UnsafeAddr()))
	oldProduction := *production
	*production = 1
	// A hidden token precedes the hidden extra; the final child has the same field.
	*first, *second = oldSecond&^2, oldFirst
	*flags = (*flags &^ 1) | 4
	*visible = 2
	defer func() {
		*first, *second = oldFirst, oldSecond
		*flags, *visible = oldFlags, oldVisible
		*production = oldProduction
	}()
	lang := tree.language
	lang.StandaloneFields().FieldNames = []string{"", "name"}
	lang.StandaloneFields().FieldCount = 1
	lang.StandaloneFields().FieldMapSlices = [][2]uint16{{}, {0, 2}}
	lang.StandaloneFields().FieldMapEntries = []FieldMapEntry{{FieldID: 1, ChildIndex: 0}, {FieldID: 1, ChildIndex: 1}}
	o.rd.T.FieldSlices = lang.fieldMapSlices()
	o.rd.T.FieldEntries = []ccore.FieldEntry{{FieldID: 1, ChildIndex: 0}, {FieldID: 1, ChildIndex: 1}}
	coreRoot := o.rd.RootNode(rh)
	children := o.rd.Children(coreRoot, nil)
	if len(children) != 2 || children[0].Field != 1 || children[0].CField != 0 || children[1].CField != 1 {
		t.Fatalf("setup: unexpected fields: %+v", children)
	}
	eager := CcoreTestEager(tree)
	if eager == nil {
		t.Fatal("snapshot conversion failed")
	}
	defer eager.Release()
	for _, byName := range []bool{false, true} {
		vc, ec := NewTreeCursorFromTree(tree), NewTreeCursorFromTree(eager)
		var a, b bool
		if byName {
			a, b = vc.GotoChildByFieldName("name"), ec.GotoChildByFieldName("name")
		} else {
			a, b = vc.GotoChildByFieldID(1), ec.GotoChildByFieldID(1)
		}
		if !a || a != b || vc.CurrentFieldID() != ec.CurrentFieldID() || vc.CurrentNode().StartByte() != ec.CurrentNode().StartByte() {
			t.Fatalf("cursor field lookup differs: view=%v eager=%v", a, b)
		}
	}
	type capture struct {
		pattern int
		name    string
		start   uint32
	}
	collect := func(ms []QueryMatch) []capture {
		var out []capture
		for _, m := range ms {
			for _, c := range m.Captures {
				out = append(out, capture{m.PatternIndex, c.CaptureName, c.Node.StartByte()})
			}
		}
		return out
	}
	for _, pattern := range []string{"(_ name: (_) @c)", "(_ !name) @n"} {
		q, err := NewQuery(pattern, lang)
		if err != nil {
			t.Fatal(err)
		}
		var results [4][]capture
		for i, tr := range []*Tree{eager, tree} {
			results[2*i] = collect(q.Execute(tr))
			cursor := q.Exec(tr.root, lang, tree.source)
			var matches []QueryMatch
			for {
				m, ok := cursor.NextMatch()
				if !ok {
					break
				}
				matches = append(matches, m)
			}
			results[2*i+1] = collect(matches)
		}
		for i := 1; i < len(results); i++ {
			if !reflect.DeepEqual(results[0], results[i]) {
				t.Fatalf("%s: %v", pattern, results)
			}
		}
	}
}

func TestCcoreViewsSharedCoreRecord(t *testing.T) {
	tree := arithmeticCoreView(t, "1+2")
	defer tree.Release()
	o := tree.ccoreOwnerOf()
	start, count := o.rd.S.ChildSlots(o.ct.Root())
	if count < 3 || ccore.LargeSlot(start) {
		t.Fatal("setup: expected three child slots")
	}
	first, third := coreChildSlot(o, start), coreChildSlot(o, start+2)
	if *first&1 != 0 {
		t.Fatal("setup: first child has no heap record")
	}
	old := *third
	*third = *first
	defer func() { *third = old }()
	a, b := tree.root.Child(0), tree.root.Child(2)
	if a == nil || b == nil || a == b {
		t.Fatal("setup: shared record did not produce two parent occurrences")
	}
	ca, cb := a.Child(0), b.Child(0)
	if ca == nil || cb == nil || ca == cb || ca.Parent() != a || cb.Parent() != b || a.Child(0) != ca || b.Child(0) != cb {
		t.Fatal("shared record's child slots did not produce stable parent-specific headers")
	}
	// Editing a tree with shared core records must keep both parent-specific
	// occurrences distinct and stable via sparse rebind.
	tree.Edit(InputEdit{
		StartByte: 0, OldEndByte: 0, NewEndByte: 1,
		StartPoint: Point{}, OldEndPoint: Point{}, NewEndPoint: Point{Column: 1},
	})
	if a.Child(0) != ca || b.Child(0) != cb || ca.Parent() != a || cb.Parent() != b {
		t.Fatal("edit changed a shared occurrence")
	}
}

func TestQueryCaptureRepeatedZeroWidthSharedParentRecords(t *testing.T) {
	tree := arithmeticCoreView(t, "1+2")
	defer tree.Release()
	o := tree.ccoreOwnerOf()
	start, count := o.rd.S.ChildSlots(o.ct.Root())
	if count < 3 || ccore.LargeSlot(start) {
		t.Fatal("setup: expected three child slots")
	}
	first, second := coreChildSlot(o, start), coreChildSlot(o, start+1)
	if *first&1 != 0 {
		t.Fatal("setup: first child has no heap record")
	}
	// Make the shared parent record zero-width and duplicate it in slot 1 so
	// root.Child(0) and root.Child(1) are two zero-width occurrences of the
	// same shared parent record at byte 0, giving their children the same
	// record, slot, start and alias.
	sizePtr := (*ccore.Length)(unsafe.Pointer(coreRecordField(o, *first, "size").UnsafeAddr()))
	padPtr := (*ccore.Length)(unsafe.Pointer(coreRecordField(o, *first, "padding").UnsafeAddr()))
	oldSize, oldPad := *sizePtr, *padPtr
	oldSecond := *second
	*sizePtr = ccore.Length{}
	*padPtr = ccore.Length{}
	*second = *first
	defer func() {
		*second = oldSecond
		*sizePtr = oldSize
		*padPtr = oldPad
	}()

	a, b := tree.root.Child(0), tree.root.Child(1)
	if a == nil || b == nil || a == b {
		t.Fatal("setup: expected two distinct parent occurrences")
	}
	ca, cb := a.Child(0), b.Child(0)
	if ca == nil || cb == nil || ca == cb || ca.Parent() != a || cb.Parent() != b {
		t.Fatalf("setup: expected distinct children under distinct parents: ca=%p cb=%p", ca, cb)
	}
	if va, vb := *ca.core(), *cb.core(); va.H != vb.H || va.Start != vb.Start || va.Alias != vb.Alias {
		t.Fatalf("setup: expected children to share record, start and alias: %+v vs %+v", va, vb)
	}

	childType := ca.Type(tree.language)
	q, err := NewQuery("("+childType+") @leaf", tree.language)
	if err != nil {
		t.Fatalf("NewQuery: %v", err)
	}
	checkMatches := func(mode string, matches []QueryMatch) {
		t.Helper()
		if len(matches) < 2 {
			t.Fatalf("%s: expected at least 2 matches, got %d", mode, len(matches))
		}
		got0 := matches[0].Captures[0].Node
		got1 := matches[1].Captures[0].Node
		if got0 != ca || got1 != cb {
			t.Fatalf("%s: captures resolved to (%p parent=%p, %p parent=%p), want (%p parent=%p, %p parent=%p)",
				mode, got0, got0.Parent(), got1, got1.Parent(), ca, a, cb, b)
		}
	}

	checkMatches("Execute", q.Execute(tree))

	cur := q.Exec(tree.RootNode(), tree.language, tree.Source())
	var streamed []QueryMatch
	for {
		m, ok := cur.NextMatch()
		if !ok {
			break
		}
		streamed = append(streamed, m)
	}
	checkMatches("Exec", streamed)

	// Skipped wildcard-root parent captures (_ (<child>) @c) @p capture
	// ParentNode(), which must also carry its occurrence Ordinal so repeated
	// zero-width shared parents resolve to distinct nodes a and b.
	qWild, err := NewQuery("(_ ("+childType+") @c) @p", tree.language)
	if err != nil {
		t.Fatalf("NewQuery wildcard parent: %v", err)
	}
	checkWild := func(mode string, matches []QueryMatch) {
		t.Helper()
		if len(matches) < 2 {
			t.Fatalf("%s wildcard: expected at least 2 matches, got %d", mode, len(matches))
		}
		if len(matches[0].Captures) != 2 || len(matches[1].Captures) != 2 {
			t.Fatalf("%s wildcard: expected 2 captures per match, got %d and %d", mode, len(matches[0].Captures), len(matches[1].Captures))
		}
		p0, c0 := matches[0].Captures[0].Node, matches[0].Captures[1].Node
		p1, c1 := matches[1].Captures[0].Node, matches[1].Captures[1].Node
		if p0 != a || c0 != ca || p1 != b || c1 != cb {
			t.Fatalf("%s wildcard: got [(%p,%p), (%p,%p)], want [(%p,%p), (%p,%p)]",
				mode, p0, c0, p1, c1, a, ca, b, cb)
		}
	}
	checkWild("Execute", qWild.Execute(tree))
	curWild := qWild.Exec(tree.RootNode(), tree.language, tree.Source())
	var streamedWild []QueryMatch
	for {
		m, ok := curWild.NextMatch()
		if !ok {
			break
		}
		streamedWild = append(streamedWild, m)
	}
	checkWild("Exec", streamedWild)
}

func TestCompactRecordsRefusesOverlayAndSubtreeRooted(t *testing.T) {
	tree := arithmeticCoreView(t, "1+2")
	defer tree.Release()
	if h, rows := ccoreCompactRecords(tree, nil); h == 0 || rows == 0 {
		t.Fatalf("setup: expected direct compact records before overlay, got hash=%d rows=%d", h, rows)
	}

	// Borrowed subtree copy must not report donor's full-tree records.
	sub := tree.RootNode().Child(0)
	subCopy := NewTree(sub, tree.Source(), tree.Language()).Copy()
	defer subCopy.Release()
	if h, rows := ccoreCompactRecords(subCopy, nil); h != 0 || rows != 0 {
		t.Fatalf("ccoreCompactRecords on subtree-rooted copy = (%d, %d), want (0, 0)", h, rows)
	}

	// Refused / unrepresentable edit activates overlay; ccoreCompactRecords must
	// refuse to emit stale pre-edit records.
	tree.Edit(InputEdit{
		StartByte:   0,
		OldEndByte:  0,
		NewEndByte:  ^uint32(0),
		NewEndPoint: Point{Column: ^uint32(0)},
	})
	if !tree.ccoreOwnerOf().hasEditOverlay() {
		t.Fatal("setup: expected overlay active after unrepresentable edit")
	}
	if h, rows := ccoreCompactRecords(tree, nil); h != 0 || rows != 0 {
		t.Fatalf("ccoreCompactRecords on overlay tree = (%d, %d), want (0, 0)", h, rows)
	}
}

func TestSnapshotAndClonePreserveFieldLookup(t *testing.T) {
	// Verify snapshotNodeToSynthetic and cloneSyntheticSubtree both preserve
	// inherited FieldPath lookups (where ChildByFieldName resolves to a
	// non-direct descendant stored in syntheticNode.fieldLookup).
	tree := arithmeticCoreView(t, "1+2")
	defer tree.Release()
	o := tree.ccoreOwnerOf()
	rh := o.ct.Root()
	start, count := o.rd.S.ChildSlots(rh)
	if count < 3 || ccore.LargeSlot(start) {
		t.Fatalf("setup: child slots %d/%d", start, count)
	}
	first := coreChildSlot(o, start)
	if *first&1 != 0 {
		t.Fatal("setup: expected first child to be a heap record")
	}
	rootProd := (*uint16)(unsafe.Pointer(coreRecordField(o, rh, "productionID").UnsafeAddr()))
	childProd := (*uint16)(unsafe.Pointer(coreRecordField(o, *first, "productionID").UnsafeAddr()))
	oldRootProd, oldChildProd := *rootProd, *childProd
	*rootProd = 1
	*childProd = 2
	defer func() {
		*rootProd = oldRootProd
		*childProd = oldChildProd
	}()
	lang := tree.language
	lang.StandaloneFields().FieldNames = []string{"", "name"}
	lang.StandaloneFields().FieldCount = 1
	// Production 1 (root) inherits field "name" from visible child 0;
	// production 2 (child 0) assigns field "name" to its own child 0.
	lang.StandaloneFields().FieldMapSlices = [][2]uint16{{}, {0, 1}, {1, 1}}
	lang.StandaloneFields().FieldMapEntries = []FieldMapEntry{
		{FieldID: 1, ChildIndex: 0, Inherited: true},
		{FieldID: 1, ChildIndex: 0, Inherited: false},
	}
	o.rd.T.FieldSlices = lang.fieldMapSlices()
	o.rd.T.FieldEntries = []ccore.FieldEntry{
		{FieldID: 1, ChildIndex: 0, Inherited: true},
		{FieldID: 1, ChildIndex: 0, Inherited: false},
	}

	want := tree.RootNode().ChildByFieldName("name", lang)
	wantGrandchild := tree.RootNode().Child(0).Child(0)
	if want == nil || want != wantGrandchild {
		t.Fatalf("setup: expected inherited field target to be grandchild %p, got %p", wantGrandchild, want)
	}

	// Activate overlay, then snapshot and offset-clone the snapshot.
	tree.RootNode().Edit(InputEdit{
		StartByte: 0, OldEndByte: 0, NewEndByte: 2,
		NewEndPoint: Point{Column: 2},
	})
	snap := snapshotNodeToSynthetic(tree.RootNode())
	if len(snap.owner.synthetic.fieldLookup) == 0 {
		t.Fatal("snapshotNodeToSynthetic did not populate inherited fieldLookup")
	}
	gotSnap := snap.ChildByFieldName("name", lang)
	if gotSnap == nil || gotSnap != snap.Child(0).Child(0) || gotSnap.StartByte() != want.StartByte() || gotSnap.EndByte() != want.EndByte() {
		t.Fatalf("snapshotNodeToSynthetic dropped inherited field lookup: got %v, want grandchild span %d..%d", gotSnap, want.StartByte(), want.EndByte())
	}
	cloned := cloneSyntheticSubtree(snap, &treeOffset{byteDelta: 5, point: Point{Column: 5}})
	if len(cloned.owner.synthetic.fieldLookup) == 0 {
		t.Fatal("cloneSyntheticSubtree did not remap inherited fieldLookup")
	}
	gotCloned := cloned.ChildByFieldName("name", lang)
	if gotCloned == nil || gotCloned == gotSnap || gotCloned != cloned.Child(0).Child(0) ||
		gotCloned.StartByte() != want.StartByte()+5 || gotCloned.EndByte() != want.EndByte()+5 {
		t.Fatalf("cloneSyntheticSubtree dropped/mis-remapped fieldLookup: got %v", gotCloned)
	}
	if snap.owner.lang != lang || cloned.owner.lang != lang {
		t.Fatal("a snapshot lost its language, which Node.Symbol needs")
	}
}

// TestOverlayEditAtChildBoundary checks that a non-insertion edit at a
// child boundary does not resize the preceding child through the overlay
// route (Node.Edit and borrowed-root Tree.Edit), matching the ordinary
// core edit route. Pure insertions keep extending the first touched
// child, per C/subtree.c:707,732-735,817-828.
func TestOverlayEditAtChildBoundary(t *testing.T) {
	t.Run("no-op", func(t *testing.T) {
		changed := func(borrow bool) bool {
			tree := arithmeticCoreView(t, "1+2")
			defer tree.Release()
			root := tree.RootNode()
			if borrow {
				tree = NewTree(root, []byte("1+2"), tree.Language())
				defer tree.Release()
			}
			at := Point{Column: 1}
			tree.Edit(InputEdit{StartByte: 1, OldEndByte: 1, NewEndByte: 1, StartPoint: at, OldEndPoint: at, NewEndPoint: at})
			if (root.owner.overlay != nil) != borrow {
				t.Fatalf("unexpected edit route, wanted overlay=%t", borrow)
			}
			return root.Child(0).HasChanges()
		}
		if want, got := changed(false), changed(true); !want || got != want {
			t.Fatalf("first expression changed: ordinary=%t borrowed=%t, want both true", want, got)
		}
	})

	cases := []struct {
		name             string
		edit             InputEdit
		wantFirstEnd     uint32
		wantFirstEndCol  uint32
		wantRootEnd      uint32
		wantRootEndCol   uint32
		wantFirstChanged bool
	}{
		{
			name: "replacement",
			edit: InputEdit{StartByte: 1, OldEndByte: 2, NewEndByte: 3,
				StartPoint: Point{Column: 1}, OldEndPoint: Point{Column: 2}, NewEndPoint: Point{Column: 3}},
			wantFirstEnd: 1, wantFirstEndCol: 1, wantRootEnd: 4, wantRootEndCol: 4,
		},
		{
			name: "deletion",
			edit: InputEdit{StartByte: 1, OldEndByte: 2, NewEndByte: 1,
				StartPoint: Point{Column: 1}, OldEndPoint: Point{Column: 2}, NewEndPoint: Point{Column: 1}},
			wantFirstEnd: 1, wantFirstEndCol: 1, wantRootEnd: 2, wantRootEndCol: 2,
		},
		{
			name: "single-byte replacement",
			edit: InputEdit{StartByte: 1, OldEndByte: 2, NewEndByte: 2,
				StartPoint: Point{Column: 1}, OldEndPoint: Point{Column: 2}, NewEndPoint: Point{Column: 2}},
			wantFirstEnd: 1, wantFirstEndCol: 1, wantRootEnd: 3, wantRootEndCol: 3,
		},
		{
			name:             "insertion",
			edit:             InputEdit{StartByte: 1, OldEndByte: 1, NewEndByte: 2, StartPoint: Point{Column: 1}, OldEndPoint: Point{Column: 1}, NewEndPoint: Point{Column: 2}},
			wantFirstEnd:     2,
			wantFirstEndCol:  2,
			wantRootEnd:      4,
			wantRootEndCol:   4,
			wantFirstChanged: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Capture HasChanges from the ordinary (sparse core) route,
			// which runs the C subtree-edit port (C/subtree.c:716,788,
			// 826-827), and require every route to agree with it.
			ordinaryChanged := make(map[string]bool, 4)
			{
				tree := arithmeticCoreView(t, "1+2")
				root := tree.RootNode()
				heldFirst := root.Child(0)
				if heldFirst == nil {
					t.Fatal("setup: missing first child")
				}
				heldLeaf := heldFirst.Child(0)
				if heldLeaf == nil {
					t.Fatal("setup: missing leaf under first child")
				}
				tree.Edit(tc.edit)
				fetchedFirst := root.Child(0)
				if fetchedFirst == nil {
					t.Fatal("setup: missing first child after ordinary edit")
				}
				fetchedLeaf := fetchedFirst.Child(0)
				if fetchedLeaf == nil {
					t.Fatal("setup: missing leaf after ordinary edit")
				}
				ordinaryChanged["heldFirst"] = heldFirst.HasChanges()
				ordinaryChanged["fetchedFirst"] = fetchedFirst.HasChanges()
				ordinaryChanged["heldLeaf"] = heldLeaf.HasChanges()
				ordinaryChanged["fetchedLeaf"] = fetchedLeaf.HasChanges()
				tree.Release()
			}
			routes := []struct {
				name string
				edit func(tree *Tree, edit InputEdit)
			}{
				{"ordinary", func(tree *Tree, edit InputEdit) { tree.Edit(edit) }},
				{"node", func(tree *Tree, edit InputEdit) { tree.RootNode().Edit(edit) }},
				{"borrowed", func(tree *Tree, edit InputEdit) {
					borrowed := NewTree(tree.RootNode(), []byte("1+2"), tree.Language())
					borrowed.Edit(edit)
				}},
			}
			for _, route := range routes {
				t.Run(route.name, func(t *testing.T) {
					tree := arithmeticCoreView(t, "1+2")
					defer tree.Release()
					root := tree.RootNode()
					heldFirst := root.Child(0)
					if heldFirst == nil {
						t.Fatal("setup: missing first child")
					}
					heldLeaf := heldFirst.Child(0)
					if heldLeaf == nil {
						t.Fatal("setup: missing leaf under first child")
					}
					route.edit(tree, tc.edit)
					// For the borrowed route the edited tree is a NewTree
					// wrapper; root still points at the shared core root,
					// whose spans now go through the overlay.
					fetchedFirst := root.Child(0)
					if fetchedFirst == nil {
						t.Fatal("missing first child after edit")
					}
					fetchedLeaf := fetchedFirst.Child(0)
					if fetchedLeaf == nil {
						t.Fatal("missing leaf after edit")
					}
					check := func(label string, n *Node) {
						t.Helper()
						if n.StartByte() != 0 || n.EndByte() != tc.wantFirstEnd ||
							n.StartPoint() != (Point{}) || n.EndPoint() != (Point{Column: tc.wantFirstEndCol}) {
							t.Errorf("%s span = %d-%d %d,%d-%d,%d, want 0-%d col %d",
								label, n.StartByte(), n.EndByte(), n.StartPoint().Row, n.StartPoint().Column,
								n.EndPoint().Row, n.EndPoint().Column, tc.wantFirstEnd, tc.wantFirstEndCol)
						}
						if got, want := n.HasChanges(), ordinaryChanged[label]; got != want {
							t.Errorf("%s HasChanges = %t, want %t (ordinary route)", label, got, want)
						}
					}
					check("heldFirst", heldFirst)
					check("fetchedFirst", fetchedFirst)
					check("heldLeaf", heldLeaf)
					check("fetchedLeaf", fetchedLeaf)
					if root.EndByte() != tc.wantRootEnd || root.EndPoint() != (Point{Column: tc.wantRootEndCol}) {
						t.Errorf("root end = %d %+v, want %d col %d", root.EndByte(), root.EndPoint(), tc.wantRootEnd, tc.wantRootEndCol)
					}
				})
			}
		})
	}
}

func TestOverlayHeapLeafLookahead(t *testing.T) {
	lang := buildArithmeticLanguage()
	ccoreTablesMu.Lock()
	st := ccoreLanguageTablesForLocked(lang)
	ccoreTablesMu.Unlock()
	src := []byte("1+234")
	changed := func(look, at uint32, overlay bool) bool {
		t.Helper()
		p, err := st.getForStream(lang)
		if err != nil {
			t.Fatal(err)
		}
		ts := &nextOnlyTokenSource{tokens: []Token{
			{Symbol: 1, EndByte: 1, ExternalScannerToken: true, lexerLookaheadEndByte: 1 + look},
			{Symbol: 2, StartByte: 1, EndByte: 2},
			{Symbol: 1, StartByte: 2, EndByte: 5},
			{StartByte: 5, EndByte: 5},
		}}
		stream := newCcoreStreamAdapter(ts, src, nil)
		ct, stop := p.ParseWithStream(src, ccore.TokenStreamFunc(stream.nextToken))
		if stop != "" || ct == nil || ct.Root() == 0 {
			t.Fatalf("stream parse failed: %s", stop)
		}
		var end ccoreConvEnd
		tree := ccorePublishTree(ct, src, lang, st, &ccore.Ledger{}, &end)
		defer tree.Release()
		root := tree.RootNode()
		leaf := root.Child(0).Child(0)
		if root.HasError() || leaf == nil || leaf.EndByte() != 1 || leaf.core().H&1 != 0 {
			t.Fatal("expected a heap leaf ending at byte 1")
		}
		edit := InputEdit{StartByte: at, OldEndByte: at + 1, NewEndByte: at + 1,
			StartPoint: Point{Column: at}, OldEndPoint: Point{Column: at + 1}, NewEndPoint: Point{Column: at + 1}}
		if overlay {
			root.Edit(edit)
		} else {
			tree.Edit(edit)
		}
		if (root.owner.overlay != nil) != overlay {
			t.Fatalf("unexpected edit route, wanted overlay=%t", overlay)
		}
		return root.Child(0).Child(0).HasChanges()
	}
	for _, look := range []uint32{0, 2} {
		for _, at := range []uint32{look, look + 1} {
			want, got := changed(look, at, false), changed(look, at, true)
			if got != want || want != (at < 1+look) {
				t.Errorf("lookahead=%d edit=%d: ordinary=%t overlay=%t", look, at, want, got)
			}
		}
	}
}
