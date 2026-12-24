package engine

import (
	"slices"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

// The lookups of tree-sitter's C API that go from a node to one near it. The sources are in
// cgo_harness/internal/coracle/src. In three cases C does not do what its header says, and the
// methods here do:
//   - ts_node_next_sibling and ts_node_next_named_sibling (C/node.c:251) leave out a sibling
//     without text that comes right after the node.
//   - ts_node_first_child_for_byte and its named variant (C/node.c:310) can find no child, or
//     one that comes later, when the first one is behind a hidden node.
//   - The functions for named children go into an anonymous child that has named children itself,
//     which ts_node_named_child_count does not count. For all methods here the named children
//     of a node are those of its children that are named.

// NextNamedSibling returns the next sibling that is named, or nil when none follows.
func (n *Node) NextNamedSibling() *Node {
	s := n.NextSibling()
	for s != nil && !s.IsNamed() {
		s = s.NextSibling()
	}
	return s
}

// PrevNamedSibling returns the previous sibling that is named, or nil when there is none
// (C ts_node_prev_named_sibling, C/node.c:190).
func (n *Node) PrevNamedSibling() *Node {
	s := n.PrevSibling()
	for s != nil && !s.IsNamed() {
		s = s.PrevSibling()
	}
	return s
}

// FirstChildForByte returns the first child that ends after offset: the child that contains
// the byte there, or else the first one behind it. It returns nil when all children end before.
func (n *Node) FirstChildForByte(offset uint32) *Node { return n.childForByte(offset, false) }

// FirstNamedChildForByte is FirstChildForByte for the children that are named.
func (n *Node) FirstNamedChildForByte(offset uint32) *Node { return n.childForByte(offset, true) }

func (n *Node) childForByte(offset uint32, named bool) *Node {
	if n == nil || n.owner == nil {
		return nil
	}
	o := n.owner
	if o.synthetic != nil || o.overlay != nil {
		for _, child := range n.Children() {
			if child.EndByte() > offset && (!named || child.IsNamed()) {
				return child
			}
		}
		return nil
	}
	if !o.isLiveCore() || n.core().H == 0 {
		return nil
	}
	s := o.lockNodes()
	defer o.unlockNodes(s)
	walk := o.walkLocked(s)
	if !walk.Goto(n.val.Index) {
		return nil
	}
	var at ccore.View
	for step := walk.Down(&at); ; {
		switch before := o.offset.applyByte(at.EndByte) <= offset; {
		case step != ccore.WalkHidden && step != ccore.WalkVisible:
			return nil
		case step == ccore.WalkHidden && !before:
			step = walk.Down(&at)
		case before || named && !at.Named:
			step = walk.Next(&at) // out of a hidden node too, if none of its children is the one
		default:
			child, _ := o.hereLocked(s, walk)
			return child
		}
	}
}

// FieldNameForNamedChild returns the field name of the i-th named child, or an empty string when
// it has none (C ts_node_field_name_for_named_child, C/node.c:731).
func (n *Node) FieldNameForNamedChild(i int, lang *Language) string {
	if child := n.NamedChild(i); child != nil {
		return n.FieldNameForChild(int(child.val.Ordinal), lang)
	}
	return ""
}

// DescendantCount returns the number of nodes from n down, n among them
// (C ts_node_descendant_count, C/node.c:529).
func (n *Node) DescendantCount() int {
	if n == nil || n.owner == nil {
		return 0
	}
	if o := n.owner; o.synthetic == nil {
		if !o.isLiveCore() || n.core().H == 0 {
			return 0
		}
		return int(o.rd.S.VisibleDescendants(n.core().H)) + 1
	}
	count := 1
	for _, child := range n.Children() {
		count += child.DescendantCount()
	}
	return count
}

// ChildWithDescendant returns the child of n that descendant lies in, or descendant itself if
// that is a child of n. It returns nil when descendant does not lie below n
// (C ts_node_child_with_descendant, C/node.c:560).
func (n *Node) ChildWithDescendant(descendant *Node) *Node {
	for child := descendant; n != nil && child != nil; {
		parent := child.Parent()
		if parent == n {
			return child
		}
		child = parent
	}
	return nil
}

// GotoDescendant moves the cursor to the node that is number index of the nodes from the start
// of the cursor down, in document order; 0 is the start itself. It returns false, and leaves the
// cursor where it is, when there is no such node
// (C ts_tree_cursor_goto_descendant, C/tree_cursor.c:426).
func (c *TreeCursor) GotoDescendant(index int) bool {
	o := c.coreOwner() // none for hand-built nodes
	if o == nil || index < 0 || index >= c.stack[0].exposed.DescendantCount() {
		return false
	}
	goal := c.stack[0].value.Index + uint32(index)
	above := func() *ccore.Node { return &c.stack[len(c.stack)-1].value }
	// Up to the node that has the goal below it. If the goal comes before the node that the
	// cursor is on, the difference wraps to a large number.
	for goal-above().Index > o.rd.S.VisibleDescendants(above().H) {
		c.GotoParent()
	}
	var room [32]*Node
	path := room[:0] // from the goal up to that node
	for at := goal; at != above().Index; at = path[len(path)-1].up {
		path = append(path, o.nodeFor(at))
	}
	for i := len(path) - 1; i >= 0; i-- {
		c.pushFrame(*path[i].core(), path[i])
	}
	return true
}

// CurrentDescendantIndex returns the number of the current node among the nodes from the start
// of the cursor down, as GotoDescendant takes it
// (C ts_tree_cursor_current_descendant_index, C/tree_cursor.c:471).
func (c *TreeCursor) CurrentDescendantIndex() int {
	if c.coreOwner() == nil {
		return 0
	}
	return int(c.stack[len(c.stack)-1].value.Index - c.stack[0].value.Index)
}

// IncludedRanges returns the parts of the text that the tree was parsed from, each at the place
// where Edit moved it (C ts_tree_included_ranges, C/tree.c:107). It returns nil when the parser
// had no included ranges, where C returns one range over everything.
func (t *Tree) IncludedRanges() []Range {
	if t == nil {
		return nil
	}
	return slices.Clone(t.includedRanges)
}
