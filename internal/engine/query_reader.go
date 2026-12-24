package engine

import (
	"slices"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

// queryNodeReader is the compile-time-specialized syntax-tree seam used by
// the non-streaming matcher. N and C are value types selected by the caller;
// concrete readers must not manufacture public *Node proxies for other tree
// backings.
//
// The type parameter keeps the hot matcher monomorphic. This is intentionally
// not a stored interface: reader calls do not box nodes while walking a tree.
type queryNodeReader[N comparable, C any] interface {
	IsNil(N) bool
	Symbol(N) Symbol
	IsNamed(N) bool
	IsMissing(N) bool
	// SupertypeMask returns the node\'s recorded hidden-supertype bits (see
	// Node.supertypeMask); a store without that record returns 0.
	SupertypeMask(N) uint32
	Type(N, *Language) string
	StartByte(N) uint32
	EndByte(N) uint32
	Text(N, []byte) string
	Parent(N) (N, bool)
	ChildCount(N) int
	Child(N, int) (N, bool)
	ChildNamed(N, int) (bool, bool)
	ChildHasField(N, int, FieldID, *Language) bool
	// childCanHaveLaterSiblingsWithField is can_have_later_siblings_with_this_field of
	// C's tree cursor for the child (C/tree_cursor.c:506-621); true when the reader cannot tell.
	childCanHaveLaterSiblingsWithField(N, int) bool
	HasChildWithField(N, FieldID, *Language) bool

	NewCapture(string, N) C
	CaptureName(C) string
	CaptureNode(C) N
	CaptureTextOverride(C) string
	SetCaptureTextOverride(*C, string)
	// CaptureRangeOverride returns the capture's #offset!-adjusted byte and
	// point range, and whether one has been set. See SetCaptureRangeOverride.
	CaptureRangeOverride(C) (startByte, endByte uint32, startPoint, endPoint Point, ok bool)
	// SetCaptureRangeOverride records an #offset!-adjusted range on the
	// capture, so downstream consumers report the adjusted range instead of
	// the underlying node's own (immutable) range.
	SetCaptureRangeOverride(*C, uint32, uint32, Point, Point)
}

// queryValueCapture is the compact-consumer capture representation. It keeps
// the reader's node value directly and therefore never requires a public Node
// proxy. Readers for alternate immutable stores can use this type unchanged.
type queryValueCapture[N comparable] struct {
	captureName  string
	Node         N
	TextOverride string
	// HasRangeOverride, when true, means the four fields below replace the
	// node's own byte and point range. See QueryCapture's equivalent fields.
	HasRangeOverride   bool
	StartByteOverride  uint32
	EndByteOverride    uint32
	StartPointOverride Point
	EndPointOverride   Point
}

// publicQueryReader preserves the public Node/QueryCapture representation for
// public predicate and directive evaluation.
type publicQueryReader struct{}

func (publicQueryReader) IsNil(node *Node) bool                  { return node == nil }
func (publicQueryReader) Symbol(node *Node) Symbol               { return node.typeSymbol() }
func (publicQueryReader) IsNamed(node *Node) bool                { return node.IsNamed() }
func (publicQueryReader) SupertypeMask(node *Node) uint32        { return node.supertypeMask() }
func (publicQueryReader) IsMissing(node *Node) bool              { return node.IsMissing() }
func (publicQueryReader) Type(node *Node, lang *Language) string { return node.Type(lang) }
func (publicQueryReader) StartByte(node *Node) uint32            { return node.StartByte() }
func (publicQueryReader) EndByte(node *Node) uint32              { return node.EndByte() }
func (publicQueryReader) Text(node *Node, source []byte) string  { return node.Text(source) }
func (publicQueryReader) Parent(node *Node) (*Node, bool) {
	if node == nil {
		return nil, false
	}
	parent := node.Parent()
	return parent, parent != nil
}
func (publicQueryReader) ChildCount(node *Node) int {
	return nodeChildCountNoMaterialize(node)
}
func (publicQueryReader) Child(node *Node, index int) (*Node, bool) {
	entry, ok := nodeChildEntryAtNoMaterialize(node, index)
	if !ok {
		return nil, false
	}
	if child := stackEntryNode(entry); child != nil {
		return child, true
	}
	child := nodeChildAtForReason(node, index, materializeForQuery)
	return child, child != nil
}
func (publicQueryReader) ChildNamed(node *Node, index int) (bool, bool) {
	entry, ok := nodeChildEntryAtNoMaterialize(node, index)
	return ok && stackEntryNodeIsNamed(entry), ok
}
func (publicQueryReader) ChildHasField(parent *Node, index int, field FieldID, lang *Language) bool {
	if field == 0 {
		return true
	}
	if parent == nil || lang == nil || int(field) <= 0 || int(field) >= len(lang.fieldNames()) {
		return false
	}
	name := lang.fieldNames()[field]
	if name == "" {
		return false
	}
	if o := parent.owner; o != nil && (o.isLiveCore() || (o.synthetic != nil && len(o.synthetic.cursorFields) > 0)) {
		// a tree built by internal/ccore: C's query engine reads the cursor's field
		return nodeCursorFieldAt(parent, index) == field
	}
	return parent.FieldNameForChild(index, lang) == name
}

// queryChildCanHaveLaterSiblingsWithField is the can_have_later_siblings_with_this_field
// answer of C's tree cursor for the i-th child (C/tree_cursor.c:506-621). It is true for a
// tree the core did not build: only the core knows the hidden levels the answer reads.
func queryChildCanHaveLaterSiblingsWithField(parent *Node, index int) bool {
	if parent == nil || index < 0 || parent.owner == nil {
		return true
	}
	o := parent.owner
	if s := o.synthetic; s != nil {
		if len(s.queryStops) > 0 {
			_, stopped := slices.BinarySearch(s.queryStops, uint32(index))
			return !stopped
		}
		return true
	}
	if !o.isLiveCore() || parent.core().H == 0 || uint64(index) >= 1<<32 {
		return true
	}
	later, ok := o.rd.CanHaveLaterSiblingsWithThisField(*parent.core(), uint32(index))
	return !ok || later
}

func (publicQueryReader) childCanHaveLaterSiblingsWithField(parent *Node, index int) bool {
	return queryChildCanHaveLaterSiblingsWithField(parent, index)
}

func (r publicQueryReader) HasChildWithField(parent *Node, field FieldID, lang *Language) bool {
	if parent == nil {
		return false
	}
	if o := parent.owner; o != nil && (o.isLiveCore() || (o.synthetic != nil && o.synthetic.fieldLookup != nil)) { // C answers an absent-field constraint with ts_node_child_by_field_id
		return nodeHasChildWithField(parent, field)
	}
	for index := 0; index < r.ChildCount(parent); index++ {
		if r.ChildHasField(parent, index, field, lang) {
			return true
		}
	}
	return false
}
func (publicQueryReader) NewCapture(name string, node *Node) QueryCapture {
	return QueryCapture{CaptureName: name, Node: node}
}
func (publicQueryReader) CaptureName(capture QueryCapture) string { return capture.CaptureName }
func (publicQueryReader) CaptureNode(capture QueryCapture) *Node  { return capture.Node }
func (publicQueryReader) CaptureTextOverride(capture QueryCapture) string {
	if capture.override == nil {
		return ""
	}
	return capture.override.text
}
func (publicQueryReader) SetCaptureTextOverride(capture *QueryCapture, text string) {
	o := captureOverride{}
	if capture.override != nil {
		o = *capture.override
	}
	o.text = text
	capture.override = &o
}
func (publicQueryReader) CaptureRangeOverride(capture QueryCapture) (uint32, uint32, Point, Point, bool) {
	o := capture.override
	if o == nil || !o.hasRange {
		return 0, 0, Point{}, Point{}, false
	}
	return o.startByte, o.endByte, o.startPoint, o.endPoint, true
}
func (publicQueryReader) SetCaptureRangeOverride(capture *QueryCapture, startByte, endByte uint32, startPoint, endPoint Point) {
	o := captureOverride{hasRange: true, startByte: startByte, endByte: endByte, startPoint: startPoint, endPoint: endPoint}
	if capture.override != nil {
		o.text = capture.override.text
	}
	capture.override = &o
}

func queryValueCaptureText(c queryValueCapture[ccore.Node], rd ccore.NodeReader, source []byte) string {
	if c.TextOverride != "" {
		return c.TextOverride
	}
	if c.HasRangeOverride {
		if source == nil || c.EndByteOverride < c.StartByteOverride || uint64(c.EndByteOverride) > uint64(len(source)) {
			return ""
		}
		return string(source[c.StartByteOverride:c.EndByteOverride])
	}
	return coreNodeText(rd, c.Node, source)
}

func queryValueCaptureRange(c queryValueCapture[ccore.Node], rd ccore.NodeReader) Range {
	if c.HasRangeOverride {
		return Range{
			StartByte:  c.StartByteOverride,
			EndByte:    c.EndByteOverride,
			StartPoint: c.StartPointOverride,
			EndPoint:   c.EndPointOverride,
		}
	}
	return coreNodeRange(rd, c.Node)
}

// coreApplyDirectives applies #select-adjacent!, #strip!, and #offset! in
// source order directly over value captures without interning *Node headers.
func coreApplyDirectives(
	predicates []QueryPredicate,
	caps []queryValueCapture[ccore.Node],
	rd ccore.NodeReader,
	source []byte,
) []queryValueCapture[ccore.Node] {
	for _, pred := range predicates {
		switch pred.kind {
		case predicateSelectAdjacent:
			var inline [8]captureBoundary
			anchors := inline[:0]
			for _, capture := range caps {
				if capture.captureName == pred.rightCapture && !capture.Node.Null() {
					anchors = append(anchors, captureBoundary{rd.StartByte(capture.Node), rd.EndByte(capture.Node)})
				}
			}
			out := caps[:0]
			for _, capture := range caps {
				if capture.captureName != pred.leftCapture {
					out = append(out, capture)
					continue
				}
				adjacent := false
				if !capture.Node.Null() {
					start, end := rd.StartByte(capture.Node), rd.EndByte(capture.Node)
					for _, anchor := range anchors {
						if end == anchor.start || start == anchor.end {
							adjacent = true
							break
						}
					}
				}
				if adjacent {
					out = append(out, capture)
				}
			}
			caps = out
		case predicateStrip:
			if pred.regex == nil {
				continue
			}
			for i := range caps {
				if caps[i].captureName != pred.leftCapture || caps[i].Node.Null() {
					continue
				}
				text := coreNodeText(rd, caps[i].Node, source)
				if stripped := pred.regex.ReplaceAllString(text, ""); stripped != text {
					caps[i].TextOverride = stripped
				}
			}
		case predicateOffset:
			for i := range caps {
				if caps[i].captureName != pred.leftCapture {
					continue
				}
				var startPoint, endPoint Point
				if caps[i].HasRangeOverride {
					startPoint, endPoint = caps[i].StartPointOverride, caps[i].EndPointOverride
				} else if !caps[i].Node.Null() {
					startPoint = pointForByte(source, rd.StartByte(caps[i].Node))
					endPoint = pointForByte(source, rd.EndByte(caps[i].Node))
				} else {
					continue
				}
				newStartPoint := Point{
					Row:    addOffsetComponent(startPoint.Row, pred.offset[0]),
					Column: addOffsetComponent(startPoint.Column, pred.offset[1]),
				}
				newEndPoint := Point{
					Row:    addOffsetComponent(endPoint.Row, pred.offset[2]),
					Column: addOffsetComponent(endPoint.Column, pred.offset[3]),
				}
				newStartByte := byteForPoint(source, newStartPoint)
				newEndByte := byteForPoint(source, newEndPoint)
				if newEndByte < newStartByte {
					newEndByte = newStartByte
				}
				caps[i].HasRangeOverride = true
				caps[i].StartByteOverride = newStartByte
				caps[i].EndByteOverride = newEndByte
				caps[i].StartPointOverride = newStartPoint
				caps[i].EndPointOverride = newEndPoint
			}
		}
	}
	return caps
}
