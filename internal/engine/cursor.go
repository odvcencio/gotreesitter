package engine

import (
	"sort"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

const (
	cursorEagerChildrenThreshold = 64
	maxCursorRetainedChildrenCap = 256
)

// cursorFrame tracks one level of TreeCursor navigation.
// For core-backed trees, exposed stays nil until CurrentNode() is requested,
// and children is lazily populated and reused per depth across sibling walks so
// sequential traversal is O(1) amortized without allocating *Node headers.
// For synthetic trees, exposed is always populated and value.Ordinal stores
// the child index within the parent.
type cursorFrame struct {
	value    ccore.Node
	exposed  *Node
	children []ccore.Node
	steps    uint32 // sibling steps among the children that did not need the list
}

// TreeCursor provides stateful, O(1) amortized tree navigation.
// It maintains a stack of frames enabling efficient parent, child, and sibling
// movement without allocating public *Node wrappers until CurrentNode is called.
//
// The cursor holds references to the starting Node and its owning tree. If the
// underlying Tree is released, edited, or replaced via incremental reparse, the
// cursor should be recreated.
type TreeCursor struct {
	stack []cursorFrame
	tree  *Tree
}

// cursorRootValue is the core node of a cursor that starts at node, or none for
// a node without a live core tree: a zero, hand-built or released one.
func cursorRootValue(node *Node) ccore.Node {
	if node == nil || !node.owner.isLiveCore() {
		return ccore.Node{}
	}
	return *node.core()
}

// NewTreeCursor creates a cursor starting at the given node.
// The optional tree reference enables field name resolution and text extraction.
func NewTreeCursor(node *Node, tree *Tree) *TreeCursor {
	return &TreeCursor{
		stack: []cursorFrame{{value: cursorRootValue(node), exposed: node}},
		tree:  tree,
	}
}

// NewTreeCursorFromTree creates a cursor starting at the tree's root node.
func NewTreeCursorFromTree(tree *Tree) *TreeCursor {
	if tree == nil {
		return NewTreeCursor(nil, nil)
	}
	return NewTreeCursor(tree.RootNode(), tree)
}

func (c *TreeCursor) ensureStack() {
	if len(c.stack) == 0 {
		c.stack = []cursorFrame{{}}
	}
}

func (c *TreeCursor) coreOwner() *treeOwner {
	if c == nil || len(c.stack) == 0 {
		return nil
	}
	root := c.stack[0].exposed
	if root == nil || root.owner == nil || root.owner.synthetic != nil || !root.owner.isLiveCore() {
		return nil
	}
	return root.owner
}

func (c *TreeCursor) pushFrame(val ccore.Node, exposed *Node) {
	idx := len(c.stack)
	if idx < cap(c.stack) {
		c.stack = c.stack[:idx+1]
		f := &c.stack[idx]
		f.value = val
		f.exposed = exposed
		f.steps = 0
		if f.children != nil {
			if cap(f.children) > maxCursorRetainedChildrenCap {
				f.children = nil
			} else {
				f.children = f.children[:0]
			}
		}
		return
	}
	c.stack = append(c.stack, cursorFrame{value: val, exposed: exposed})
}

func (c *TreeCursor) pushSyntheticFrame(ord uint32, exposed *Node) {
	idx := len(c.stack)
	if idx < cap(c.stack) {
		c.stack = c.stack[:idx+1]
		f := &c.stack[idx]
		f.exposed = exposed
		f.value.Ordinal = ord
		return
	}
	c.stack = append(c.stack, cursorFrame{value: ccore.Node{Ordinal: ord}, exposed: exposed})
}

func (c *TreeCursor) setTopFrame(val ccore.Node, exposed *Node) {
	f := &c.stack[len(c.stack)-1]
	f.value = val
	f.exposed = exposed
	f.steps = 0
	if f.children != nil {
		if cap(f.children) > maxCursorRetainedChildrenCap {
			f.children = nil
		} else {
			f.children = f.children[:0]
		}
	}
}

func (c *TreeCursor) setTopSyntheticFrame(ord uint32, exposed *Node) {
	f := &c.stack[len(c.stack)-1]
	f.exposed = exposed
	f.value.Ordinal = ord
}

func (c *TreeCursor) ensureChildren(o *treeOwner, frame *cursorFrame) []ccore.Node {
	if len(frame.children) == 0 {
		frame.children = o.rd.Children(frame.value, frame.children[:0])
	}
	return frame.children
}

// siblingAt returns the child at ord of the node that parent is on. A cursor that goes over
// a long list needs all of it, and one that looks at a few siblings does not. So the first
// steps look up one child each, up to a small part of the time that reading the list takes.
func (c *TreeCursor) siblingAt(o *treeOwner, parent *cursorFrame, ord uint32) (ccore.Node, bool) {
	if len(parent.children) == 0 && parent.steps < o.rd.ChildCount(parent.value)/cursorEagerChildrenThreshold {
		parent.steps++
		return o.rd.Child(parent.value, ord)
	}
	kids := c.ensureChildren(o, parent)
	if uint64(ord) >= uint64(len(kids)) {
		return ccore.Node{}, false
	}
	return kids[ord], true
}

// CurrentNode returns the node the cursor is currently pointing to.
// Returns nil for a nil cursor.
func (c *TreeCursor) CurrentNode() *Node {
	if c == nil || len(c.stack) == 0 {
		return nil
	}
	top := len(c.stack) - 1
	if n := c.stack[top].exposed; n != nil {
		return n
	}
	root := c.stack[0].exposed
	if root == nil || root.owner == nil || !root.owner.isLiveCore() {
		return nil
	}
	o := root.owner
	k := top - 1
	for k > 0 && c.stack[k].exposed == nil {
		k--
	}
	parent := c.stack[k].exposed
	for i := k + 1; i <= top; i++ {
		parent = o.intern(c.stack[i].value, parent)
		c.stack[i].exposed = parent
	}
	return parent
}

// Depth returns the cursor's current depth (0 at the root). Returns 0 for
// a nil cursor.
func (c *TreeCursor) Depth() int {
	if c == nil || len(c.stack) == 0 {
		return 0
	}
	return len(c.stack) - 1
}

// GotoFirstChild moves the cursor to the first child of the current node.
// Returns false if the current node has no children.
func (c *TreeCursor) GotoFirstChild() bool {
	if c == nil || len(c.stack) == 0 {
		return false
	}
	if o := c.coreOwner(); o != nil {
		cur := &c.stack[len(c.stack)-1]
		if cur.value.H == 0 {
			return false
		}
		if len(cur.children) > 0 {
			c.pushFrame(cur.children[0], nil)
			return true
		}
		count := int(o.rd.ChildCount(cur.value))
		if count == 0 {
			return false
		}
		if count <= cursorEagerChildrenThreshold {
			kids := c.ensureChildren(o, cur)
			if len(kids) == 0 {
				return false
			}
			c.pushFrame(kids[0], nil)
			return true
		}
		first, ok := o.rd.Child(cur.value, 0)
		if !ok {
			return false
		}
		c.pushFrame(first, nil)
		return true
	}
	node := c.stack[len(c.stack)-1].exposed
	if node == nil || node.owner == nil || node.owner.synthetic == nil {
		return false
	}
	kids := node.owner.synthetic.children
	if len(kids) == 0 {
		return false
	}
	c.pushSyntheticFrame(0, kids[0])
	return true
}

// GotoLastChild moves the cursor to the last child of the current node.
// Returns false if the current node has no children.
func (c *TreeCursor) GotoLastChild() bool {
	if c == nil || len(c.stack) == 0 {
		return false
	}
	if o := c.coreOwner(); o != nil {
		cur := &c.stack[len(c.stack)-1]
		if cur.value.H == 0 {
			return false
		}
		if len(cur.children) > 0 {
			c.pushFrame(cur.children[len(cur.children)-1], nil)
			return true
		}
		count := int(o.rd.ChildCount(cur.value))
		if count == 0 {
			return false
		}
		if count <= cursorEagerChildrenThreshold {
			kids := c.ensureChildren(o, cur)
			if len(kids) == 0 {
				return false
			}
			c.pushFrame(kids[len(kids)-1], nil)
			return true
		}
		last, ok := o.rd.Child(cur.value, uint32(count-1))
		if !ok {
			return false
		}
		c.pushFrame(last, nil)
		return true
	}
	node := c.stack[len(c.stack)-1].exposed
	if node == nil || node.owner == nil || node.owner.synthetic == nil {
		return false
	}
	kids := node.owner.synthetic.children
	if len(kids) == 0 {
		return false
	}
	last := len(kids) - 1
	c.pushSyntheticFrame(uint32(last), kids[last])
	return true
}

// GotoNextSibling moves the cursor to the next sibling.
// Returns false if the cursor is at the root or the last sibling, or the
// cursor is nil.
func (c *TreeCursor) GotoNextSibling() bool {
	if c == nil || len(c.stack) < 2 {
		return false
	}
	if o := c.coreOwner(); o != nil {
		next, ok := c.siblingAt(o, &c.stack[len(c.stack)-2], c.stack[len(c.stack)-1].value.Ordinal+1)
		if ok {
			c.setTopFrame(next, nil)
		}
		return ok
	}
	parentNode := c.stack[len(c.stack)-2].exposed
	if parentNode == nil || parentNode.owner == nil || parentNode.owner.synthetic == nil {
		return false
	}
	next := int(c.stack[len(c.stack)-1].value.Ordinal) + 1
	kids := parentNode.owner.synthetic.children
	if next >= len(kids) {
		return false
	}
	c.setTopSyntheticFrame(uint32(next), kids[next])
	return true
}

// GotoPrevSibling moves the cursor to the previous sibling.
// Returns false if the cursor is at the root or the first sibling, or the
// cursor is nil.
func (c *TreeCursor) GotoPrevSibling() bool {
	if c == nil || len(c.stack) < 2 {
		return false
	}
	if o := c.coreOwner(); o != nil {
		curOrd := c.stack[len(c.stack)-1].value.Ordinal
		if curOrd == 0 {
			return false
		}
		prev, ok := c.siblingAt(o, &c.stack[len(c.stack)-2], curOrd-1)
		if ok {
			c.setTopFrame(prev, nil)
		}
		return ok
	}
	parentNode := c.stack[len(c.stack)-2].exposed
	if parentNode == nil || parentNode.owner == nil || parentNode.owner.synthetic == nil {
		return false
	}
	curOrd := c.stack[len(c.stack)-1].value.Ordinal
	if curOrd == 0 {
		return false
	}
	prev := int(curOrd) - 1
	c.setTopSyntheticFrame(uint32(prev), parentNode.owner.synthetic.children[prev])
	return true
}

// GotoParent moves the cursor to the parent of the current node.
// Returns false if the cursor is at the root, or the cursor is nil.
func (c *TreeCursor) GotoParent() bool {
	if c == nil || len(c.stack) < 2 {
		return false
	}
	idx := len(c.stack) - 1
	f := &c.stack[idx]
	f.exposed = nil
	if f.children != nil {
		if cap(f.children) > maxCursorRetainedChildrenCap {
			f.children = nil
		} else {
			f.children = f.children[:0]
		}
	}
	c.stack = c.stack[:idx]
	return true
}

// CurrentFieldID returns the field ID of the current node within its parent.
// Returns 0 if the cursor is nil, is at the root, or the node has no field
// assignment.
func (c *TreeCursor) CurrentFieldID() FieldID {
	if c == nil || len(c.stack) < 2 {
		return 0
	}
	if o := c.coreOwner(); o != nil {
		return FieldID(c.stack[len(c.stack)-1].value.CField)
	}
	parentNode := c.stack[len(c.stack)-2].exposed
	if parentNode == nil {
		return 0
	}
	return nodeCursorFieldAt(parentNode, int(c.stack[len(c.stack)-1].value.Ordinal))
}

// CurrentFieldName returns the field name of the current node within its parent.
// Returns "" if the cursor is nil, no tree is associated, the cursor is at
// the root, or the node has no field assignment.
func (c *TreeCursor) CurrentFieldName() string {
	fid := c.CurrentFieldID()
	if fid == 0 || c.tree == nil {
		return ""
	}
	lang := c.tree.Language()
	if lang == nil || int(fid) >= len(lang.fieldNames()) {
		return ""
	}
	return lang.fieldNames()[fid]
}

// GotoChildByFieldID moves the cursor to the first child with the given field ID.
// Returns false if no child has that field.
func (c *TreeCursor) GotoChildByFieldID(fid FieldID) bool {
	if fid == 0 || c == nil || len(c.stack) == 0 {
		// Field ID 0 is a sentinel meaning "no field assignment".
		return false
	}
	if o := c.coreOwner(); o != nil {
		cur := &c.stack[len(c.stack)-1]
		if cur.value.H == 0 || o.rd.ChildCount(cur.value) == 0 {
			return false
		}
		kids := c.ensureChildren(o, cur)
		for i := range kids {
			if FieldID(kids[i].CField) == fid {
				c.pushFrame(kids[i], nil)
				return true
			}
		}
		return false
	}
	node := c.CurrentNode()
	if node == nil {
		return false
	}
	count := node.ChildCount()
	for i := 0; i < count; i++ {
		if nodeCursorFieldAt(node, i) == fid {
			c.pushFrame(ccore.Node{Ordinal: uint32(i)}, node.Child(i))
			return true
		}
	}
	return false
}

// GotoChildByFieldName moves the cursor to the first child with the given field name.
// Returns false if the cursor is nil, the tree has no language, the field
// name is unknown, or no child has that field.
func (c *TreeCursor) GotoChildByFieldName(name string) bool {
	if c == nil || c.tree == nil {
		return false
	}
	lang := c.tree.Language()
	if lang == nil {
		return false
	}
	fid, ok := lang.FieldByName(name)
	if !ok || fid == 0 {
		return false
	}
	return c.GotoChildByFieldID(fid)
}

// GotoFirstNamedChild moves the cursor to the first named child of the
// current node, skipping anonymous nodes. Returns false if no named child exists.
func (c *TreeCursor) GotoFirstNamedChild() bool {
	if c == nil || len(c.stack) == 0 {
		return false
	}
	if o := c.coreOwner(); o != nil {
		cur := &c.stack[len(c.stack)-1]
		if cur.value.H == 0 {
			return false
		}
		if len(cur.children) > 0 {
			for i := range cur.children {
				if o.rd.Named(cur.children[i]) {
					c.pushFrame(cur.children[i], nil)
					return true
				}
			}
			return false
		}
		count := int(o.rd.ChildCount(cur.value))
		if count == 0 {
			return false
		}
		if count <= cursorEagerChildrenThreshold {
			kids := c.ensureChildren(o, cur)
			for i := range kids {
				if o.rd.Named(kids[i]) {
					c.pushFrame(kids[i], nil)
					return true
				}
			}
			return false
		}
		k, found, quirk := o.rd.NamedChildChecked(cur.value, 0)
		if !quirk {
			if !found {
				return false
			}
			c.pushFrame(k, nil)
			return true
		}
		kids := c.ensureChildren(o, cur)
		for i := range kids {
			if o.rd.Named(kids[i]) {
				c.pushFrame(kids[i], nil)
				return true
			}
		}
		return false
	}
	node := c.CurrentNode()
	if node == nil {
		return false
	}
	count := node.ChildCount()
	for i := 0; i < count; i++ {
		child := node.Child(i)
		if child != nil && child.IsNamed() {
			c.pushFrame(ccore.Node{Ordinal: uint32(i)}, child)
			return true
		}
	}
	return false
}

// GotoLastNamedChild moves the cursor to the last named child of the
// current node, skipping anonymous nodes. Returns false if no named child exists.
func (c *TreeCursor) GotoLastNamedChild() bool {
	if c == nil || len(c.stack) == 0 {
		return false
	}
	if o := c.coreOwner(); o != nil {
		cur := &c.stack[len(c.stack)-1]
		if cur.value.H == 0 {
			return false
		}
		if len(cur.children) > 0 {
			for i := len(cur.children) - 1; i >= 0; i-- {
				if o.rd.Named(cur.children[i]) {
					c.pushFrame(cur.children[i], nil)
					return true
				}
			}
			return false
		}
		count := int(o.rd.ChildCount(cur.value))
		if count == 0 {
			return false
		}
		if count <= cursorEagerChildrenThreshold {
			kids := c.ensureChildren(o, cur)
			for i := len(kids) - 1; i >= 0; i-- {
				if o.rd.Named(kids[i]) {
					c.pushFrame(kids[i], nil)
					return true
				}
			}
			return false
		}
		nc := o.rd.NamedChildCount(cur.value)
		if nc == 0 {
			return false
		}
		k, found, quirk := o.rd.NamedChildChecked(cur.value, nc-1)
		if !quirk && found {
			c.pushFrame(k, nil)
			return true
		}
		kids := c.ensureChildren(o, cur)
		for i := len(kids) - 1; i >= 0; i-- {
			if o.rd.Named(kids[i]) {
				c.pushFrame(kids[i], nil)
				return true
			}
		}
		return false
	}
	node := c.CurrentNode()
	if node == nil {
		return false
	}
	for i := node.ChildCount() - 1; i >= 0; i-- {
		child := node.Child(i)
		if child != nil && child.IsNamed() {
			c.pushFrame(ccore.Node{Ordinal: uint32(i)}, child)
			return true
		}
	}
	return false
}

// GotoNextNamedSibling moves the cursor to the next named sibling,
// skipping anonymous nodes. Returns false if no named sibling follows, or
// the cursor is nil.
func (c *TreeCursor) GotoNextNamedSibling() bool {
	if c == nil || len(c.stack) < 2 {
		return false
	}
	if o := c.coreOwner(); o != nil {
		for ord := c.stack[len(c.stack)-1].value.Ordinal + 1; ; ord++ {
			next, ok := c.siblingAt(o, &c.stack[len(c.stack)-2], ord)
			if !ok {
				return false
			}
			if o.rd.Named(next) {
				c.setTopFrame(next, nil)
				return true
			}
		}
	}
	parentNode := c.stack[len(c.stack)-2].exposed
	if parentNode == nil {
		return false
	}
	count := parentNode.ChildCount()
	for i := int(c.stack[len(c.stack)-1].value.Ordinal) + 1; i < count; i++ {
		child := parentNode.Child(i)
		if child != nil && child.IsNamed() {
			c.setTopFrame(ccore.Node{Ordinal: uint32(i)}, child)
			return true
		}
	}
	return false
}

// GotoPrevNamedSibling moves the cursor to the previous named sibling,
// skipping anonymous nodes. Returns false if no named sibling precedes, or
// the cursor is nil.
func (c *TreeCursor) GotoPrevNamedSibling() bool {
	if c == nil || len(c.stack) < 2 {
		return false
	}
	if o := c.coreOwner(); o != nil {
		for ord := c.stack[len(c.stack)-1].value.Ordinal; ord > 0; ord-- {
			prev, ok := c.siblingAt(o, &c.stack[len(c.stack)-2], ord-1)
			if ok && o.rd.Named(prev) {
				c.setTopFrame(prev, nil)
				return true
			}
		}
		return false
	}
	parentNode := c.stack[len(c.stack)-2].exposed
	if parentNode == nil {
		return false
	}
	curOrd := c.stack[len(c.stack)-1].value.Ordinal
	if curOrd == 0 {
		return false
	}
	for i := int(curOrd) - 1; i >= 0; i-- {
		child := parentNode.Child(i)
		if child != nil && child.IsNamed() {
			c.setTopFrame(ccore.Node{Ordinal: uint32(i)}, child)
			return true
		}
	}
	return false
}

func pointGreaterThan(a, b Point) bool {
	if a.Row != b.Row {
		return a.Row > b.Row
	}
	return a.Column > b.Column
}

// GotoFirstChildForByte moves the cursor to the first child whose byte range
// contains targetByte (i.e., first child where endByte > targetByte).
// Returns the child index, or -1 when no child contains the byte.
func (c *TreeCursor) GotoFirstChildForByte(targetByte uint32) int64 {
	if c == nil || len(c.stack) == 0 {
		return -1
	}
	if o := c.coreOwner(); o != nil {
		cur := &c.stack[len(c.stack)-1]
		if cur.value.H == 0 {
			return -1
		}
		if o.overlay != nil {
			states, hasOff := o.overlayChildrenForStack(c.stack)
			if len(states) == 0 {
				return -1
			}
			i := len(states)
			if o.offset != nil || hasOff {
				for j := range states {
					if states[j].endByte > targetByte {
						i = j
						break
					}
				}
			} else {
				i = sort.Search(len(states), func(i int) bool {
					return states[i].endByte > targetByte
				})
			}
			if i >= len(states) {
				return -1
			}
			if len(cur.children) > 0 || len(states) <= cursorEagerChildrenThreshold {
				kids := c.ensureChildren(o, cur)
				if i >= len(kids) {
					return -1
				}
				c.pushFrame(kids[i], nil)
				return int64(i)
			}
			k, ok := o.rd.Child(cur.value, uint32(i))
			if !ok {
				return -1
			}
			c.pushFrame(k, nil)
			return int64(i)
		}
		childCount := int(o.rd.ChildCount(cur.value))
		if childCount == 0 {
			return -1
		}
		if len(cur.children) > 0 || childCount <= cursorEagerChildrenThreshold {
			kids := c.ensureChildren(o, cur)
			i := len(kids)
			if o.offset != nil {
				for j := range kids {
					_, eb := o.valueByteRange(kids[j])
					if eb > targetByte {
						i = j
						break
					}
				}
			} else {
				i = sort.Search(len(kids), func(i int) bool {
					_, eb := o.valueByteRange(kids[i])
					return eb > targetByte
				})
			}
			if i >= len(kids) {
				return -1
			}
			c.pushFrame(kids[i], nil)
			return int64(i)
		}
		if o.offset != nil {
			for i := 0; i < childCount; i++ {
				k, ok := o.rd.Child(cur.value, uint32(i))
				if !ok {
					break
				}
				_, eb := o.valueByteRange(k)
				if eb > targetByte {
					c.pushFrame(k, nil)
					return int64(i)
				}
			}
			return -1
		}
		var found ccore.Node
		foundIdx := -1
		i := sort.Search(childCount, func(i int) bool {
			k, ok := o.rd.Child(cur.value, uint32(i))
			if !ok {
				return false
			}
			_, eb := o.valueByteRange(k)
			if eb > targetByte {
				found = k
				foundIdx = i
				return true
			}
			return false
		})
		if i >= childCount {
			return -1
		}
		if foundIdx != i {
			var ok bool
			found, ok = o.rd.Child(cur.value, uint32(i))
			if !ok {
				return -1
			}
		}
		c.pushFrame(found, nil)
		return int64(i)
	}
	node := c.CurrentNode()
	childCount := node.ChildCount()
	if node == nil || childCount == 0 {
		return -1
	}
	needsLinear := node.owner != nil && node.owner.synthetic != nil && node.owner.synthetic.flags&nodeFlagHasOffset != 0
	if !needsLinear && childCount > 1 {
		first, last := node.Child(0), node.Child(childCount-1)
		if first != nil && last != nil && first.EndByte() > last.EndByte() {
			needsLinear = true
		}
	}
	i := childCount
	if needsLinear {
		for j := 0; j < childCount; j++ {
			child := node.Child(j)
			if child != nil && child.EndByte() > targetByte {
				i = j
				break
			}
		}
	} else {
		i = sort.Search(childCount, func(i int) bool {
			child := node.Child(i)
			return child != nil && child.EndByte() > targetByte
		})
	}
	if i >= childCount {
		return -1
	}
	c.pushFrame(ccore.Node{Ordinal: uint32(i)}, node.Child(i))
	return int64(i)
}

// GotoFirstChildForPoint moves the cursor to the first child whose point range
// contains targetPoint (i.e., first child where endPoint > targetPoint).
// Returns the child index, or -1 when no child contains the point.
func (c *TreeCursor) GotoFirstChildForPoint(targetPoint Point) int64 {
	if c == nil || len(c.stack) == 0 {
		return -1
	}
	if o := c.coreOwner(); o != nil {
		cur := &c.stack[len(c.stack)-1]
		if cur.value.H == 0 {
			return -1
		}
		if o.overlay != nil {
			states, hasOff := o.overlayChildrenForStack(c.stack)
			if len(states) == 0 {
				return -1
			}
			i := len(states)
			if o.offset != nil || hasOff {
				for j := range states {
					if pointGreaterThan(states[j].endPoint, targetPoint) {
						i = j
						break
					}
				}
			} else {
				i = sort.Search(len(states), func(i int) bool {
					return pointGreaterThan(states[i].endPoint, targetPoint)
				})
			}
			if i >= len(states) {
				return -1
			}
			if len(cur.children) > 0 || len(states) <= cursorEagerChildrenThreshold {
				kids := c.ensureChildren(o, cur)
				if i >= len(kids) {
					return -1
				}
				c.pushFrame(kids[i], nil)
				return int64(i)
			}
			k, ok := o.rd.Child(cur.value, uint32(i))
			if !ok {
				return -1
			}
			c.pushFrame(k, nil)
			return int64(i)
		}
		childCount := int(o.rd.ChildCount(cur.value))
		if childCount == 0 {
			return -1
		}
		if len(cur.children) > 0 || childCount <= cursorEagerChildrenThreshold {
			kids := c.ensureChildren(o, cur)
			i := len(kids)
			if o.offset != nil {
				for j := range kids {
					if pointGreaterThan(o.valueEndPoint(kids[j]), targetPoint) {
						i = j
						break
					}
				}
			} else {
				i = sort.Search(len(kids), func(i int) bool {
					return pointGreaterThan(o.valueEndPoint(kids[i]), targetPoint)
				})
			}
			if i >= len(kids) {
				return -1
			}
			c.pushFrame(kids[i], nil)
			return int64(i)
		}
		if o.offset != nil {
			for i := 0; i < childCount; i++ {
				k, ok := o.rd.Child(cur.value, uint32(i))
				if !ok {
					break
				}
				if pointGreaterThan(o.valueEndPoint(k), targetPoint) {
					c.pushFrame(k, nil)
					return int64(i)
				}
			}
			return -1
		}
		var found ccore.Node
		foundIdx := -1
		i := sort.Search(childCount, func(i int) bool {
			k, ok := o.rd.Child(cur.value, uint32(i))
			if !ok {
				return false
			}
			if pointGreaterThan(o.valueEndPoint(k), targetPoint) {
				found = k
				foundIdx = i
				return true
			}
			return false
		})
		if i >= childCount {
			return -1
		}
		if foundIdx != i {
			var ok bool
			found, ok = o.rd.Child(cur.value, uint32(i))
			if !ok {
				return -1
			}
		}
		c.pushFrame(found, nil)
		return int64(i)
	}
	node := c.CurrentNode()
	childCount := node.ChildCount()
	if node == nil || childCount == 0 {
		return -1
	}
	needsLinear := node.owner != nil && node.owner.synthetic != nil && node.owner.synthetic.flags&nodeFlagHasOffset != 0
	if !needsLinear && childCount > 1 {
		first, last := node.Child(0), node.Child(childCount-1)
		if first != nil && last != nil && pointGreaterThan(first.EndPoint(), last.EndPoint()) {
			needsLinear = true
		}
	}
	i := childCount
	if needsLinear {
		for j := 0; j < childCount; j++ {
			child := node.Child(j)
			if child != nil && pointGreaterThan(child.EndPoint(), targetPoint) {
				i = j
				break
			}
		}
	} else {
		i = sort.Search(childCount, func(i int) bool {
			child := node.Child(i)
			return child != nil && pointGreaterThan(child.EndPoint(), targetPoint)
		})
	}
	if i >= childCount {
		return -1
	}
	c.pushFrame(ccore.Node{Ordinal: uint32(i)}, node.Child(i))
	return int64(i)
}

// Reset resets the cursor to a new root node, clearing the navigation
// stack. Does nothing for a nil cursor.
func (c *TreeCursor) Reset(node *Node) {
	if c == nil {
		return
	}
	c.ensureStack()
	for i := 1; i < len(c.stack); i++ {
		c.stack[i].exposed = nil
		if c.stack[i].children != nil {
			if cap(c.stack[i].children) > maxCursorRetainedChildrenCap {
				c.stack[i].children = nil
			} else {
				c.stack[i].children = c.stack[i].children[:0]
			}
		}
	}
	c.stack = c.stack[:1]
	f := &c.stack[0]
	f.exposed = node
	f.value, f.steps = cursorRootValue(node), 0
	if f.children != nil {
		if cap(f.children) > maxCursorRetainedChildrenCap {
			f.children = nil
		} else {
			f.children = f.children[:0]
		}
	}
}

// ResetTree resets the cursor to the root of a new tree. Does nothing for
// a nil cursor.
func (c *TreeCursor) ResetTree(tree *Tree) {
	if c == nil {
		return
	}
	c.tree = tree
	if tree == nil {
		c.Reset(nil)
		return
	}
	c.Reset(tree.RootNode())
}

// Copy returns an independent copy of the cursor. The copy shares the same
// tree reference but has its own navigation stack. Returns nil for a nil
// cursor.
func (c *TreeCursor) Copy() *TreeCursor {
	if c == nil {
		return nil
	}
	newStack := make([]cursorFrame, len(c.stack))
	for i := range c.stack {
		// Do not share cached children slices across independent cursors.
		newStack[i] = cursorFrame{
			value:   c.stack[i].value,
			exposed: c.stack[i].exposed,
		}
	}
	return &TreeCursor{
		stack: newStack,
		tree:  c.tree,
	}
}

// CurrentNodeType returns the type name of the current node.
// Requires a tree with a language to be associated. Returns "" for a nil
// cursor.
func (c *TreeCursor) CurrentNodeType() string {
	if c == nil || c.tree == nil || len(c.stack) == 0 {
		return ""
	}
	lang := c.tree.Language()
	if lang == nil {
		return ""
	}
	if o := c.coreOwner(); o != nil {
		val := c.stack[len(c.stack)-1].value
		if val.H == 0 {
			return ""
		}
		return symbolTypeName(Symbol(o.rd.Symbol(val)), lang)
	}
	node := c.CurrentNode()
	if node == nil {
		return ""
	}
	return node.Type(lang)
}

// CurrentNodeText returns the source text of the current node.
// Requires a tree with source to be associated. Returns "" for a nil
// cursor.
func (c *TreeCursor) CurrentNodeText() string {
	if c == nil || c.tree == nil || len(c.stack) == 0 {
		return ""
	}
	source := c.tree.Source()
	if o := c.coreOwner(); o != nil {
		var sb, eb uint32
		if o.overlay != nil {
			st := o.overlayStateForStack(c.stack)
			if st == nil {
				return ""
			}
			sb, eb = st.startByte, st.endByte
		} else {
			val := c.stack[len(c.stack)-1].value
			if val.H == 0 {
				return ""
			}
			sb, eb = o.valueByteRange(val)
		}
		if eb < sb || uint64(eb) > uint64(len(source)) {
			return ""
		}
		return string(source[int(sb):int(eb)])
	}
	node := c.CurrentNode()
	if node == nil {
		return ""
	}
	return node.Text(source)
}

// CurrentNodeIsNamed returns whether the current node is a named node.
func (c *TreeCursor) CurrentNodeIsNamed() bool {
	if c == nil || len(c.stack) == 0 {
		return false
	}
	if o := c.coreOwner(); o != nil {
		val := c.stack[len(c.stack)-1].value
		if val.H == 0 {
			return false
		}
		return o.rd.Named(val)
	}
	node := c.CurrentNode()
	if node == nil {
		return false
	}
	return node.IsNamed()
}
