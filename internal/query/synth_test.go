package query

import "github.com/odvcencio/gotreesitter/internal/ccore"

// synthNode is a node of a hand-made tree.
type synthNode struct {
	id         int
	sym        uint16
	named      bool
	missing    bool
	startByte  uint32
	endByte    uint32
	field      uint16
	supertypes []uint16
	children   []*synthNode
}

type synthCursor struct {
	lang  *Language
	stack []struct {
		node     *synthNode
		childIdx int
	}
}

func newSynthCursor(lang *Language, root *synthNode) *synthCursor {
	tc := &synthCursor{lang: lang}
	if root != nil {
		tc.stack = append(tc.stack, struct {
			node     *synthNode
			childIdx int
		}{node: root, childIdx: -1})
	}
	return tc
}

func (tc *synthCursor) node() *synthNode { return tc.stack[len(tc.stack)-1].node }

func (tc *synthCursor) parent() *synthNode {
	if tc.AtStart() {
		return nil
	}
	return tc.stack[len(tc.stack)-2].node
}

func (tc *synthCursor) Start(v *NodeView) {
	n := tc.node()
	*v = NodeView{
		StartByte: n.startByte, EndByte: n.endByte, Symbol: ccore.Symbol(tc.lang.PublicSymbol(n.sym)),
		Named: n.named, Missing: n.missing, Children: len(n.children) != 0,
	}
}

func (tc *synthCursor) Down(v *NodeView, _ bool) TreeStep {
	top := tc.node()
	if len(top.children) == 0 {
		return TreeStepNone
	}
	tc.stack = append(tc.stack, struct {
		node     *synthNode
		childIdx int
	}{node: top.children[0], childIdx: 0})
	tc.Start(v)
	return TreeStepVisible
}

func (tc *synthCursor) Next(v *NodeView, _ bool) TreeStep {
	if tc.AtStart() {
		return TreeStepNone
	}
	cur, parent := &tc.stack[len(tc.stack)-1], tc.parent()
	if cur.childIdx+1 >= len(parent.children) {
		tc.stack = tc.stack[:len(tc.stack)-1]
		tc.Start(v)
		return TreeStepParent
	}
	cur.childIdx++
	cur.node = parent.children[cur.childIdx]
	tc.Start(v)
	return TreeStepVisible
}

func (tc *synthCursor) AtStart() bool { return len(tc.stack) < 2 }

func (tc *synthCursor) ParentIsError() bool {
	parent := tc.parent()
	return parent != nil && parent.sym == symError
}

func (tc *synthCursor) Status(st *NodeStatus, supertypes bool) {
	*st = NodeStatus{}
	cur := tc.stack[len(tc.stack)-1]
	if supertypes {
		st.Supertypes = cur.node.supertypes
	}
	parent := tc.parent()
	if parent == nil {
		return
	}
	st.FieldID = cur.node.field
	for _, later := range parent.children[cur.childIdx+1:] {
		st.HasLaterSiblings = true
		if later.named {
			st.HasLaterNamedSiblings = true
		}
		if st.FieldID != 0 && later.field == st.FieldID {
			st.CanHaveLaterSiblingsWithThisField = true
		}
	}
}

func (tc *synthCursor) Ranges(node, parent *NodeRange) bool {
	extent := func(n *synthNode) NodeRange {
		return NodeRange{
			StartPoint: tc.NodeStartPoint(n), EndPoint: tc.NodeEndPoint(n), StartByte: n.startByte, EndByte: n.endByte,
		}
	}
	*node, *parent = extent(tc.node()), NodeRange{}
	if tc.AtStart() {
		return false
	}
	*parent = extent(tc.parent())
	return true
}

func (tc *synthCursor) HasChildWithField(fid uint16) bool {
	for _, ch := range tc.node().children {
		if ch.field == fid {
			return true
		}
	}
	return false
}

func (tc *synthCursor) Capture() *synthNode { return tc.node() }

func (tc *synthCursor) Here() *synthNode { return tc.node() }
func (tc *synthCursor) CaptureParent() (*synthNode, uint32, uint32) {
	parent := tc.parent()
	return parent, parent.startByte, parent.endByte
}
func (tc *synthCursor) Forget([][]GenericCapture[*synthNode]) int { return 0 }

func (tc *synthCursor) SameNode(a, b *synthNode) bool     { return a == b }
func (tc *synthCursor) NodeStartPoint(n *synthNode) Point { return Point{Column: n.startByte} }
func (tc *synthCursor) NodeEndPoint(n *synthNode) Point   { return Point{Column: n.endByte} }
func (tc *synthCursor) NodeType(n *synthNode) string      { return tc.lang.symbolName(n.sym) }
func (tc *synthCursor) NodeIsNamed(n *synthNode) bool     { return n.named }

// synthCapture is a capture of n as the cursor makes it.
func synthCapture(n *synthNode, index uint16) GenericCapture[*synthNode] {
	return GenericCapture[*synthNode]{Node: n, StartByte: n.startByte, EndByte: n.endByte, Index: index}
}
