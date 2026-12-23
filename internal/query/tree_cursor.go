package query

import (
	"math"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

// TreeStep mirrors C TreeCursorStep (C/tree_cursor.h).
type TreeStep = ccore.WalkStep

const (
	TreeStepNone    = ccore.WalkNone    // the start node has no sibling, or a node nothing below it
	TreeStepHidden  = ccore.WalkHidden  // a hidden node with visible nodes below it
	TreeStepVisible = ccore.WalkVisible // a visible node
	TreeStepParent  = ccore.WalkParent  // no later sibling: the visible parent
)

// NodeView is what the matching loop tests about every node. Its Symbol is the
// public symbol of a visible node, and the symbol of the record of a hidden one.
type NodeView = ccore.View

// NodeRange is where a node starts and ends.
type NodeRange struct {
	StartPoint, EndPoint Point
	StartByte, EndByte   uint32
}

// NodeStatus holds the facts C ts_tree_cursor_current_status computes
// (C/tree_cursor.c:506-624).
type NodeStatus struct {
	FieldID                           uint16
	HasLaterSiblings                  bool
	HasLaterNamedSiblings             bool
	CanHaveLaterSiblingsWithThisField bool
	Supertypes                        []uint16
}

// HasSupertype reports whether sym is among the recorded supertypes on s.
func (s *NodeStatus) HasSupertype(sym uint16) bool {
	for _, have := range s.Supertypes {
		if have == sym {
			return true
		}
	}
	return false
}

// TreeCursor walks a tree for GenericCursor, in the order of C's tree cursor
// (C/tree_cursor.c). N is a node as a capture keeps it.
//
// The matching loop calls a TreeCursor through the type parameter, which the
// compiler cannot inline. So one call does all that every node needs, and the rest
// is asked only when a step of the query depends on it.
type TreeCursor[N comparable] interface {
	// Start reports the start node, Down goes to the first child, and Next to the
	// next sibling, or else to the visible parent. Each reports where it arrives.
	// With through, Down and Next go on from a hidden node to the first visible one
	// below it, but stop at one that is NodeView.Odd.
	Start(*NodeView)
	Down(v *NodeView, through bool) TreeStep
	Next(v *NodeView, through bool) TreeStep

	// AtStart, Status, Ranges, ParentIsError and HasChildWithField answer for the
	// current node. Status fills in the supertypes only on request. Ranges reports
	// whether there is a visible parent.
	AtStart() bool
	Status(status *NodeStatus, supertypes bool)
	Ranges(node, parent *NodeRange) bool
	ParentIsError() bool
	HasChildWithField(fieldID uint16) bool

	// Capture returns the current node, and CaptureParent its visible parent with
	// the bytes where that starts and ends. Here is Capture for a caller that needs the
	// node only until the next step.
	Capture() N
	Here() N
	CaptureParent() (n N, startByte, endByte uint32)
	// Forget says that live holds the only captures still in use. It can change the
	// form of their nodes. It returns how many nodes the cursor still keeps.
	Forget(live [][]GenericCapture[N]) int

	SameNode(a, b N) bool
	NodeStartPoint(N) Point
	NodeEndPoint(N) Point
	NodeType(N) string
	NodeIsNamed(N) bool
}

// NodeRef names a node that a Cursor captured: Cursor.Kept gives it. A NodeRef is
// valid until the next call of NextMatch, NextCapture, RemoveMatch or Exec, as the
// captures of a match are, and not after ClearTree. The start node of Exec is 0.
type NodeRef uint32

// Here is the NodeRef of the node that the cursor is on, unless that is the start node.
// The cursor has no record of it yet.
const Here NodeRef = math.MaxUint32

// ccoreTreeCursor walks a tree of the core without making a node on the heap.
type ccoreTreeCursor struct {
	walk     ccore.Walk
	reader   ccore.NodeReader
	lang     *Language
	public   []uint16 // C ts_language_public_symbol
	rootMask uint32   // the supertypes of the start node, which has no hidden nodes above it
	symbols  []ccore.Symbol
	back     ccore.Walk // goes to nodes that walk has left: see Cursor.At
	backOn   bool       // back is in this tree
}

var _ TreeCursor[NodeRef] = (*ccoreTreeCursor)(nil)

// reset is C ts_tree_cursor_init / ts_tree_cursor_reset (C/tree_cursor.c:168-186).
func (tc *ccoreTreeCursor) reset(reader ccore.NodeReader, lang *Language, node ccore.Node) {
	tc.walk.Reset(reader, node)
	if tc.backOn {
		tc.back.Clear(cursorMaxRetainedLevels, 0)
		tc.backOn = false
	}
	tc.reader, tc.lang, tc.rootMask = reader, lang, node.Mask
	tc.public = nil
	if lang != nil {
		lang.ensureInit()
		tc.public = lang.publicMap
	}
}

func (tc *ccoreTreeCursor) publish(v *NodeView) {
	if int(v.Symbol) < len(tc.public) {
		v.Symbol = ccore.Symbol(tc.public[v.Symbol])
	}
}

func (tc *ccoreTreeCursor) Start(v *NodeView) {
	tc.walk.Start(v)
	tc.publish(v)
}

func (tc *ccoreTreeCursor) Down(v *NodeView, through bool) TreeStep {
	step := tc.walk.Down(v)
	for step == TreeStepHidden && through && !v.Odd {
		step = tc.walk.Down(v)
	}
	if step == TreeStepVisible {
		tc.publish(v)
	}
	return step
}

func (tc *ccoreTreeCursor) Next(v *NodeView, through bool) TreeStep {
	step := tc.walk.Next(v)
	for step == TreeStepHidden && through && !v.Odd {
		step = tc.walk.Down(v)
	}
	if step == TreeStepVisible {
		tc.publish(v)
	}
	return step
}

func (tc *ccoreTreeCursor) AtStart() bool { return tc.walk.AtStart() }

func (tc *ccoreTreeCursor) ParentIsError() bool { return tc.walk.ParentIsError() }

// Status is C ts_tree_cursor_current_status (C/tree_cursor.c:506-624).
func (tc *ccoreTreeCursor) Status(status *NodeStatus, supertypes bool) {
	status.FieldID, status.CanHaveLaterSiblingsWithThisField = tc.walk.Field()
	status.HasLaterSiblings, status.HasLaterNamedSiblings = tc.walk.LaterSiblings()
	status.Supertypes = status.Supertypes[:0]
	if !supertypes {
		return
	}
	if tc.walk.AtStart() {
		if tc.rootMask != 0 && tc.reader.T != nil {
			for sym, bit := range tc.reader.T.SuperBit {
				if tc.rootMask&bit != 0 {
					status.Supertypes = append(status.Supertypes, tc.lang.publicSymbol(uint16(sym)))
				}
			}
		}
		return
	}
	tc.symbols = tc.walk.HiddenSymbols(tc.symbols[:0])
	for _, sym := range tc.symbols {
		if tc.lang.symbolMetadata(uint16(sym)).Supertype {
			status.Supertypes = append(status.Supertypes, uint16(sym))
		}
	}
}

func nodeRange(start, end ccore.Length) NodeRange {
	return NodeRange{
		StartPoint: Point{Row: start.Row(), Column: start.Col()}, EndPoint: Point{Row: end.Row(), Column: end.Col()},
		StartByte: start.Bytes(), EndByte: end.Bytes(),
	}
}

func (tc *ccoreTreeCursor) Ranges(node, parent *NodeRange) bool {
	*node = nodeRange(tc.walk.Range())
	start, end, ok := tc.walk.ParentRange()
	*parent = nodeRange(start, end)
	return ok
}

func (tc *ccoreTreeCursor) Capture() NodeRef { return NodeRef(tc.walk.Keep()) }

func (tc *ccoreTreeCursor) Here() NodeRef {
	if tc.walk.AtStart() {
		return 0
	}
	return Here
}

func (tc *ccoreTreeCursor) CaptureParent() (n NodeRef, startByte, endByte uint32) {
	start, end, _ := tc.walk.ParentRange()
	return NodeRef(tc.walk.KeepParent()), start.Bytes(), end.Bytes()
}

func (tc *ccoreTreeCursor) Forget(live [][]NodeCapture) int {
	tc.walk.MarkNone()
	for _, captures := range live {
		for _, c := range captures {
			tc.walk.Mark(uint32(c.Node))
		}
	}
	tc.walk.Forget()
	for _, captures := range live {
		for i := range captures {
			captures[i].Node = NodeRef(tc.walk.Moved(uint32(captures[i].Node)))
		}
	}
	return tc.walk.KeptCount()
}

func (tc *ccoreTreeCursor) node(n NodeRef) (node ccore.Node) {
	if n != Here {
		return tc.walk.Kept(uint32(n)).Node
	}
	tc.walk.Read(tc.walk.Level(), &node)
	return node
}

// SameNode compares what C compares as the id of a node (`left.id == right.id`,
// C/query.c:3671 and :3708). A record that a tree shares gives its children the same
// id in both places, so two kept nodes can be the same.
func (tc *ccoreTreeCursor) SameNode(a, b NodeRef) bool { return tc.walk.SameSlot(uint32(a), uint32(b)) }

func (tc *ccoreTreeCursor) NodeStartPoint(n NodeRef) Point {
	row, col := tc.reader.StartPoint(tc.node(n))
	return Point{Row: row, Column: col}
}

func (tc *ccoreTreeCursor) NodeEndPoint(n NodeRef) Point {
	end := tc.reader.End(tc.node(n))
	return Point{Row: end.Row(), Column: end.Col()}
}

// NodeType is C ts_node_type (C/node.c:463-467).
func (tc *ccoreTreeCursor) NodeType(n NodeRef) string {
	return tc.lang.symbolName(uint16(tc.reader.Symbol(tc.node(n))))
}

// NodeIsNamed is C ts_node_is_named (C/node.c:505-510).
func (tc *ccoreTreeCursor) NodeIsNamed(n NodeRef) bool { return tc.reader.Named(tc.node(n)) }

// HasChildWithField reports whether C ts_node_child_by_field_id(node, fieldID)
// returns a non-null node (C/node.c:601-671, called at C/query.c:4312).
func (tc *ccoreTreeCursor) HasChildWithField(fieldID uint16) bool {
	return tc.hasChildWithField(tc.walk.Handle(), fieldID)
}

// hasChildWithField mirrors C ts_node_child_by_field_id (C/node.c:601-671)
// without assuming FieldMapEntries are sorted by FieldID.
func (tc *ccoreTreeCursor) hasChildWithField(h ccore.Handle, fieldID uint16) bool {
	s := tc.reader.S
	lang := tc.lang
recur:
	if fieldID == 0 || s.VisibleChildCount(h) == 0 {
		return false
	}
	prod := s.ProductionID(h)
	fmap := lang.fieldMap(prod)
	if len(fmap) == 0 {
		return false
	}
	var local [8]FieldEntry
	sub := local[:0]
	for _, e := range fmap {
		if e.FieldID == fieldID {
			sub = append(sub, e)
		}
	}
	if len(sub) == 0 {
		return false
	}
	k := 0

	list, count := s.ChildSlots(h)
	var structIdx uint32
	for i := uint32(0); i < count; i++ {
		child := s.ChildHandle(list, count, i)
		if s.Extra(child) {
			continue
		}
		idx := structIdx
		structIdx++
		if idx < uint32(sub[k].ChildIndex) {
			continue
		}
		if sub[k].Inherited {
			if k+1 == len(sub) {
				h = child
				goto recur
			}
			if tc.hasChildWithField(child, fieldID) {
				return true
			}
			k++
			if k == len(sub) {
				return false
			}
			continue
		}
		relevant := s.Visible(child) || lang.aliasAt(prod, idx) != 0
		if relevant || s.VisibleChildCount(child) > 0 {
			return true
		}
		k++
		if k == len(sub) {
			return false
		}
	}
	return false
}
