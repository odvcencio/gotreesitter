package engine

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

// Range is a span of source text.
type Range struct {
	StartByte  uint32
	EndByte    uint32
	StartPoint Point
	EndPoint   Point
}

type nodeFlags uint16

const (
	nodeFlagNamed nodeFlags = 1 << iota
	nodeFlagExtra
	nodeFlagMissing
	nodeFlagHasError
	nodeFlagDirty
	nodeFlagExternalScannerToken
	nodeFlagDependsOnColumn
	nodeFlagExtendAtEndBoundary
	nodeFlagHasOffset
)

// Node is a syntax tree node representing one visible occurrence in one tree owner.
// Layout is performance-sensitive. Keep TestNodeLayoutSizeBudget updated
// when changing field order or adding fields.
type Node struct {
	_      [0]func()  // preserves value non-comparability while *Node stays comparable
	owner  *treeOwner // owning tree backing (nil for zero-value Node)
	parent *Node      // canonical visible parent occurrence (nil for root)
	kids   atomic.Pointer[nodeKids]
	val    ccore.Node // read it through core: Tree.Edit leaves it out of date
	edits  uint32     // owner.nodeEdits when val was stored; readers load it atomically
	ord    uint32     // index in parent; no edit changes it, so read this and not val.Ordinal
}

// nodeKids holds the children of a node that exist as Nodes, one slot for each
// visible child. A slot is set once, under treeOwner.mu, and read without a lock.
type nodeKids struct {
	slots []atomic.Pointer[Node]
}

// kid returns the child at ordinal ord if it exists already.
func (n *Node) kid(ord uint32) *Node {
	k := n.kids.Load()
	if k == nil || uint64(ord) >= uint64(len(k.slots)) {
		return nil
	}
	return k.slots[ord].Load()
}

// core returns n's core node, up to date with every Tree.Edit.
func (n *Node) core() *ccore.Node {
	if atomic.LoadUint32(&n.edits) != n.owner.nodeEdits {
		n.owner.refresh(n)
	}
	return &n.val
}

// treeOffset stores a chained RootNodeWithOffset coordinate transform using
// C's wrapping uint32 point_add arithmetic.
type treeOffset struct {
	byteDelta uint32
	point     Point
	prev      *treeOffset
}

func (o *treeOffset) applyByte(b uint32) uint32 {
	if o == nil {
		return b
	}
	if o.prev != nil {
		b = o.prev.applyByte(b)
	}
	return b + o.byteDelta
}

func (o *treeOffset) applyPoint(p Point) Point {
	if o == nil {
		return p
	}
	if o.prev != nil {
		p = o.prev.applyPoint(p)
	}
	originalRow := p.Row
	p.Row += o.point.Row
	if originalRow == 0 {
		p.Column += o.point.Column
	}
	return p
}

// overlayEditKind records the effect an overlay operation had on a node so its
// children can lazily replay the exact same operation when discovered later.
type overlayEditKind uint8

const (
	overlayEditNone overlayEditKind = iota
	overlayEditShift
	overlayEditColumnMark
	overlayEditShiftAndMark
	overlayEditRecurse
	overlayEditOffset
	overlayEditNoopMark
)

type overlayOp struct {
	isOffset       bool
	includePadding bool
	edit           InputEdit
	offsetBytes    uint32
	offsetPoint    Point
}

type overlayNodeState struct {
	padStartByte uint32
	startByte    uint32
	endByte      uint32
	startPoint   Point
	endPoint     Point
	dirty        bool
	// visibleFirstChild records whether this node is its visible
	// parent's first child (the root counts as reached); it is only
	// used by the fallback in editHitsPadding when no first-edit
	// value is available for this edit step.
	visibleFirstChild bool
	dependsOnCol      bool
	hasError          bool
	isMissing         bool
	kidsBuilt         bool
	// kidsFirstEditAssigned records that the first-edit values of this
	// node's kids have been decided (assigned, or conclusively not
	// assignable) in overlayChildrenAtLocked.
	kidsFirstEditAssigned bool
	syncedEdits           int
	actions               []overlayEditKind
	postStartRow          []uint32
	kids                  []*overlayNodeState
	// handle and store identify the pinned core record this state was
	// built from, for deriving its lookahead bytes (see lookaheadBytes).
	handle ccore.Handle
	store  *ccore.Store
	// firstEdit is the first edit (op 0, when it can touch padding) as
	// C hands it to this node, in this node's raw coordinates; it is
	// valid only when hasFirstEdit is set. firstReached reports whether
	// C's descent reaches and marks this node for that edit. See
	// editHitsPadding and treeOwner.overlayAssignFirstEditKids.
	firstEdit    overlayRawEdit
	hasFirstEdit bool
	firstReached bool
	isRoot       bool
}

// overlayRawLen is a C Length (bytes plus row/column extent) kept as plain
// numbers so the overlay can replay C's length_add/length_sub/
// length_saturating_sub (C/length.h) on raw child offsets.
type overlayRawLen struct {
	bytes uint32
	row   uint32
	col   uint32
}

func overlayRawLenAdd(a, b overlayRawLen) overlayRawLen {
	r := overlayRawLen{bytes: a.bytes + b.bytes}
	if b.row > 0 {
		r.row, r.col = a.row+b.row, b.col
	} else {
		r.row, r.col = a.row, a.col+b.col
	}
	return r
}

func overlayRawLenSub(a, b overlayRawLen) overlayRawLen {
	var r overlayRawLen
	if a.bytes >= b.bytes {
		r.bytes = a.bytes - b.bytes
	}
	if a.row > b.row {
		r.row, r.col = a.row-b.row, a.col
	} else if a.col >= b.col {
		r.col = a.col - b.col
	}
	return r
}

func overlayRawLenSatSub(a, b overlayRawLen) overlayRawLen {
	if a.bytes > b.bytes {
		return overlayRawLenSub(a, b)
	}
	return overlayRawLen{}
}

func overlayRawLenOf(l ccore.Length) overlayRawLen {
	return overlayRawLen{bytes: l.Bytes(), row: l.Row(), col: l.Col()}
}

// overlayRawEdit is an edit in one raw node's padded-start coordinates:
// C's Edit struct (C/subtree.c:16-20).
type overlayRawEdit struct {
	start  overlayRawLen
	oldEnd overlayRawLen
	newEnd overlayRawLen
}

func (s *overlayNodeState) recordStep(kind overlayEditKind) {
	s.actions = append(s.actions, kind)
	s.postStartRow = append(s.postStartRow, s.startPoint.Row)
	s.syncedEdits++
}

// noopEditMarks reports whether C would mark s changed for a no-op edit
// at edit.StartByte: C/subtree.c:788 visits a child whose
// childRight+lookahead_bytes reaches the edit start, gives it a no-op
// edit (C/subtree.c:826-827), and drops that edit only when the start is
// exactly the node's end plus its lookahead (C/subtree.c:716). The
// caller handles insertions that resize the touching child separately.
func (s *overlayNodeState) noopEditMarks(edit InputEdit) bool {
	cur := overlayRawEditOf(edit)
	cur.oldEnd = cur.start
	cur.newEnd = cur.start
	return overlayRawEditReachesNode(s.endByte, s.lookaheadBytes(), cur)
}

// rootEditMarks reports whether C would mark the root changed for edit:
// C/subtree.c:706,715-716 drops the edit only when the start is past
// end+lookahead, or when the edit is a no-op (old_end == new_end ==
// start) and the start is exactly end+lookahead; every node C does not
// drop is marked at C/subtree.c:777. Unlike a child before the edit,
// which C hands a no-op child edit (C/subtree.c:826-827) and which
// therefore keeps the strict < in noopEditMarks, the root receives the
// edit itself, so a real edit starting exactly at end+lookahead still
// marks it.
func (s *overlayNodeState) rootEditMarks(edit InputEdit) bool {
	return overlayRawEditReachesNode(s.endByte, s.lookaheadBytes(), overlayRawEditOf(edit))
}

// lookaheadBytes reads the pinned subtree's lookahead (C/subtree.h:246).
func (s *overlayNodeState) lookaheadBytes() uint32 {
	if s.store == nil || s.handle == 0 {
		return 0
	}
	return s.store.LookaheadBytes(s.handle)
}

// editHitsPadding reports whether C's ts_subtree_edit descent reaches s
// for an edit with OldEndByte <= s.startByte (the call sites keep kid
// states synced to the previous step, so edit is in that step's
// coordinates). The visible index of s must not decide this: the raw
// descent to s may pass through hidden nodes and past invisible
// siblings, and C applies its conditions at every raw level
// (C/subtree.c:703-830: the no-op early skip at C/subtree.c:716, the
// padding rewrite at C/subtree.c:720-729, has_changes being set on
// every visited node at C/subtree.c:777, the ends-before-the-edit skip
// at C/subtree.c:788, the break at C/subtree.c:793-805 including its
// two column clauses, the child-coordinate transform at
// C/subtree.c:807-812, the new_end rewrite after the first child that
// touches the edit at C/subtree.c:820-821, and the no-op child edit
// for a child before the edit at C/subtree.c:824-827). The
// C/subtree.c:716 check on a kid and the C/subtree.c:824-827 no-op
// child edit cannot be observed through any current call site; both
// are kept to mirror C.
//
// That descent is not replayed per node. treeOwner.overlayAssignFirstEditKids
// runs C's loop once per reached parent for the first edit and stores
// only the resulting O(1) value on each kid: the edit as C hands it to
// the kid (s.firstEdit) and whether the descent reaches the kid at all
// (s.firstReached, which includes the C/subtree.c:716 check on the kid
// itself). The replay is in the pinned tree's original coordinates, so
// it is used only while s is synced to step 0, only for owners rooted
// at the tree root with no offset, and only when op 0 can touch padding
// (includePadding). In every other case -- later steps (whose edits
// have already resized raw siblings the overlay does not track),
// subtree-rooted or offset owners, and a non-root state with no
// first-edit value -- the visible fallback on padStartByte,
// visibleFirstChild and zero total size decides. The root has no
// incoming child edit; C always queues it, so it is reached exactly
// when the edit ends at or after its padded start (its own early skip
// is handled by the root call sites), which is what the fallback gives
// for the root because visibleFirstChild is set on it.
func (s *overlayNodeState) editHitsPadding(edit InputEdit) bool {
	if edit.OldEndByte > s.startByte {
		return false
	}
	// hasFirstEdit is set only on kid states (overlayAssignFirstEditKids),
	// never on the root state, so this branch needs no root check.
	// Behaviour is the same as with the former !s.isRoot condition,
	// which could never be false here.
	if s.hasFirstEdit && s.syncedEdits == 0 {
		return s.firstReached
	}
	if s.padStartByte < edit.OldEndByte {
		return true
	}
	return s.padStartByte == edit.OldEndByte &&
		(s.visibleFirstChild || s.endByte == s.padStartByte)
}

// overlayRawEditOf converts an InputEdit to the overlayRawEdit C hands the
// root: C's Edit struct (C/subtree.c:16-20) in the root's coordinates.
func overlayRawEditOf(edit InputEdit) overlayRawEdit {
	return overlayRawEdit{
		start:  overlayRawLen{bytes: edit.StartByte, row: edit.StartPoint.Row, col: edit.StartPoint.Column},
		oldEnd: overlayRawLen{bytes: edit.OldEndByte, row: edit.OldEndPoint.Row, col: edit.OldEndPoint.Column},
		newEnd: overlayRawLen{bytes: edit.NewEndByte, row: edit.NewEndPoint.Row, col: edit.NewEndPoint.Column},
	}
}

// overlayRawEditReachesNode applies the early skip at C/subtree.c:716 to a
// raw node with the given total size (padding plus size) and lookahead:
// drop a no-op edit at exactly the node's end, or any edit starting past
// it. Passing it means C/subtree.c:777 marks the node.
func overlayRawEditReachesNode(totalBytes, lookahead uint32, cur overlayRawEdit) bool {
	endByte := totalBytes + lookahead
	if cur.start.bytes > endByte {
		return false
	}
	if cur.oldEnd.bytes == cur.start.bytes && cur.newEnd.bytes == cur.start.bytes && cur.start.bytes == endByte {
		return false
	}
	return true
}

// overlayRawChildInfo describes one raw child of a raw parent in the
// parent's padded-start coordinates, the space C's loop at
// C/subtree.c:781-830 works in. relevant matches the visible-children
// flattening (visible, or aliased); descend marks a hidden child whose
// visible descendants are visible kids of this parent.
type overlayRawChildInfo struct {
	handle    ccore.Handle
	left      overlayRawLen
	total     overlayRawLen
	lookahead uint32
	depends   bool
	relevant  bool
	descend   bool
}

func (o *treeOwner) overlayRawChildren(parent ccore.Handle) []overlayRawChildInfo {
	s := o.rd.S
	if s == nil || parent == 0 {
		return nil
	}
	list, count := s.ChildSlots(parent)
	if count == 0 {
		return nil
	}
	var seq []ccore.Symbol
	if o.rd.T != nil && o.rd.T.Base != nil {
		if prod := s.ProductionID(parent); prod != 0 && int(prod) < len(o.rd.T.Base.Alias) {
			seq = o.rd.T.Base.Alias[prod]
		}
	}
	infos := make([]overlayRawChildInfo, 0, count)
	left := overlayRawLen{}
	structural := uint32(0)
	for i := uint32(0); i < count; i++ {
		child := s.ChildHandle(list, count, i)
		var alias ccore.Symbol
		if !s.Extra(child) {
			if int(structural) < len(seq) {
				alias = seq[structural]
			}
			structural++
		}
		total := overlayRawLenAdd(overlayRawLenOf(s.Padding(child)), overlayRawLenOf(s.Size(child)))
		relevant := s.Visible(child) || alias != 0
		infos = append(infos, overlayRawChildInfo{
			handle:    child,
			left:      left,
			total:     total,
			lookahead: s.LookaheadBytes(child),
			depends:   s.DependsOnColumn(child),
			relevant:  relevant,
			descend:   !relevant && s.VisibleChildCount(child) > 0,
		})
		left = overlayRawLenAdd(left, total)
	}
	return infos
}

// overlayRawFrame is one raw level of C's ts_subtree_edit loop for a node
// whose kids are being assigned their first-edit values. In mark mode the
// level only enumerates visible targets to record them as not reached.
type overlayRawFrame struct {
	infos         []overlayRawChildInfo
	idx           int
	cur           overlayRawEdit
	padding       overlayRawLen
	depends       bool
	pureInsertion bool
	columnShifted bool
	mark          bool
}

// overlayRawEditFrame prepares the frame for the raw node handle receiving
// cur, applying the early skip at C/subtree.c:706-716 and the padding
// rewrite at C/subtree.c:720-729. It reports false when C drops the node,
// in which case its visible descendants are not reached.
func (o *treeOwner) overlayRawEditFrame(handle ccore.Handle, cur overlayRawEdit) (overlayRawFrame, bool) {
	s := o.rd.S
	if s == nil || handle == 0 {
		return overlayRawFrame{}, false
	}
	total := overlayRawLenAdd(overlayRawLenOf(s.Padding(handle)), overlayRawLenOf(s.Size(handle)))
	if !overlayRawEditReachesNode(total.bytes, s.LookaheadBytes(handle), cur) {
		return overlayRawFrame{}, false
	}
	padding := overlayRawLenOf(s.Padding(handle))
	if cur.oldEnd.bytes <= padding.bytes {
		padding = overlayRawLenAdd(cur.newEnd, overlayRawLenSub(padding, cur.oldEnd))
	} else if cur.start.bytes < padding.bytes {
		padding = cur.newEnd
	}
	return overlayRawFrame{
		infos:         o.overlayRawChildren(handle),
		cur:           cur,
		padding:       padding,
		depends:       s.DependsOnColumn(handle),
		pureInsertion: cur.oldEnd.bytes == cur.start.bytes,
		columnShifted: cur.newEnd.col != cur.oldEnd.col,
	}, true
}

// overlayAssignFirstEditKids records, for every visible kid of pState, the
// first edit (op 0) exactly as C's ts_subtree_edit (C/subtree.c:716-830)
// hands it to that kid, plus whether the descent reaches the kid. It runs
// C's loop once over pState's raw children (descending hidden children on
// a small explicit stack, in the same flattening order the visible kids
// are built in), so the cost is O(raw children) once per parent and
// nothing proportional to depth. It reports whether the decision is
// conclusive: false only while op 0 does not exist yet, or while a
// non-root parent has no first-edit value yet (first-edit data is never
// attached under a parent that has none, except the root, which gets
// op 0 as given). Owners that are subtree-rooted or carry an offset use
// no raw replay at all: their kids keep no first-edit value and
// editHitsPadding falls back to the visible rule. Kids of a parent C
// never reaches are recorded as not reached without running C's loop.
func (o *treeOwner) overlayAssignFirstEditKids(ov *treeEditOverlay, pVal ccore.Node, pState *overlayNodeState, kids []*overlayNodeState) bool {
	if ov == nil || len(ov.ops) == 0 {
		return false
	}
	if o.subtreeRooted || o.offset != nil {
		return true
	}
	op := ov.ops[0]
	if op.isOffset || !op.includePadding {
		return true
	}
	markAllNotReached := func() {
		for _, k := range kids {
			k.hasFirstEdit = true
			k.firstEdit = overlayRawEdit{}
			k.firstReached = false
		}
	}
	var cur overlayRawEdit
	if pState.isRoot {
		cur = overlayRawEditOf(op.edit)
	} else {
		if !pState.hasFirstEdit {
			return false
		}
		if !pState.firstReached {
			markAllNotReached()
			return true
		}
		cur = pState.firstEdit
	}
	frame, ok := o.overlayRawEditFrame(pVal.H, cur)
	if !ok {
		markAllNotReached()
		return true
	}
	nextKid := 0
	assign := func(info overlayRawChildInfo, ce overlayRawEdit, reached bool) {
		if nextKid >= len(kids) {
			return
		}
		if kids[nextKid].handle == info.handle {
			kids[nextKid].hasFirstEdit = true
			kids[nextKid].firstEdit = ce
			kids[nextKid].firstReached = reached
		}
		nextKid++
	}
	markFrame := func(handle ccore.Handle) overlayRawFrame {
		return overlayRawFrame{infos: o.overlayRawChildren(handle), mark: true}
	}
	stack := []overlayRawFrame{frame}
	for len(stack) > 0 {
		top := &stack[len(stack)-1]
		if top.idx >= len(top.infos) {
			stack = stack[:len(stack)-1]
			continue
		}
		info := top.infos[top.idx]
		if top.mark {
			top.idx++
			if info.relevant {
				assign(info, overlayRawEdit{}, false)
			} else if info.descend {
				stack = append(stack, markFrame(info.handle))
			}
			continue
		}
		rightBytes := info.left.bytes + info.total.bytes
		if rightBytes+info.lookahead < top.cur.start.bytes {
			// C/subtree.c:788: this child ends before the edit.
			top.idx++
			if info.relevant {
				assign(info, overlayRawEdit{}, false)
			} else if info.descend {
				stack = append(stack, markFrame(info.handle))
			}
			continue
		}
		if (info.left.bytes > top.cur.oldEnd.bytes || (info.left.bytes == top.cur.oldEnd.bytes && info.total.bytes > 0 && top.idx > 0)) &&
			(!top.depends || info.left.row > top.padding.row) &&
			(!info.depends || !top.columnShifted || info.left.row > top.cur.oldEnd.row) {
			// C/subtree.c:793-805: break out of this level's loop; this
			// and later raw siblings are not queued from this level.
			top.mark = true
			continue
		}
		top.idx++
		// C/subtree.c:807-812: transform into the child's space.
		ce := overlayRawEdit{
			start:  overlayRawLenSatSub(top.cur.start, info.left),
			oldEnd: overlayRawLenSatSub(top.cur.oldEnd, info.left),
			newEnd: overlayRawLenSatSub(top.cur.newEnd, info.left),
		}
		if rightBytes > top.cur.start.bytes || (rightBytes == top.cur.start.bytes && top.pureInsertion) {
			// C/subtree.c:820-821: later siblings get no inserted text.
			top.cur.newEnd = top.cur.start
		} else {
			// C/subtree.c:824-827: a child before the edit gets a no-op edit.
			ce.oldEnd = ce.start
			ce.newEnd = ce.start
		}
		if info.relevant {
			assign(info, ce, overlayRawEditReachesNode(info.total.bytes, info.lookahead, ce))
			continue
		}
		if info.descend {
			if hidden, reached := o.overlayRawEditFrame(info.handle, ce); reached {
				stack = append(stack, hidden)
			} else {
				stack = append(stack, markFrame(info.handle))
			}
			continue
		}
		// An invisible leaf queued by C has no visible target to record.
	}
	return true
}

func (s *overlayNodeState) shift(edit InputEdit, byteDelta, rowDelta int64) {
	if s.padStartByte >= edit.OldEndByte {
		s.padStartByte = addUint32Delta(s.padStartByte, byteDelta)
	} else if s.padStartByte > edit.StartByte {
		s.padStartByte = edit.NewEndByte
	}
	s.startByte = addUint32Delta(s.startByte, byteDelta)
	s.endByte = addUint32Delta(s.endByte, byteDelta)
	s.startPoint = shiftPointAfterEdit(s.startPoint, edit, rowDelta)
	s.endPoint = shiftPointAfterEdit(s.endPoint, edit, rowDelta)
}

func (s *overlayNodeState) applyOffset(offsetBytes uint32, offsetPoint Point) {
	s.padStartByte += offsetBytes
	s.startByte += offsetBytes
	s.endByte += offsetBytes
	sOrig := s.startPoint.Row
	s.startPoint.Row += offsetPoint.Row
	if sOrig == 0 {
		s.startPoint.Column += offsetPoint.Column
	}
	eOrig := s.endPoint.Row
	s.endPoint.Row += offsetPoint.Row
	if eOrig == 0 {
		s.endPoint.Column += offsetPoint.Column
	}
}

// treeEditOverlay lazily computes post-edit spans and HasChanges flags on top
// of a pinned pre-edit core tree when a core edit was refused, invalid,
// unrepresentable, or invoked via Node.Edit. Both previously held pointers and
// newly discovered siblings observe identical accumulated edits.
type treeEditOverlay struct {
	mu                  sync.RWMutex
	ops                 []overlayOp
	root                *overlayNodeState
	extendAtEndBoundary bool
	hasOffset           bool
}

// syntheticNode backs hand-built test nodes created outside the core parser.
type syntheticNode struct {
	children     []*Node
	fieldIDs     []FieldID
	cursorFields []FieldID
	fieldLookup  map[FieldID]*Node
	queryStops   []uint32
	startPoint   Point
	endPoint     Point
	startByte    uint32
	endByte      uint32
	parseState   StateID
	preGotoState StateID
	supertype    uint32
	symbol       Symbol
	productionID uint16
	flags        nodeFlags
	childIndex   int32
}

// treeOwner owns the backing store, occurrence interning cache, lifecycle state,
// and optional offset/overlay/synthetic backing for one published public tree.
// Held *Node and *TreeCursor values reference treeOwner, keeping its core tree
// cell reachable until all references drop or Tree.Release runs.
type treeOwner struct {
	ct      *ccore.Tree
	rd      ccore.NodeReader
	tables  *ccore.Tables
	binding *ccoreBinding
	lang    *Language
	root    *Node

	// Core reuse and edit tracking (previously on ccoreArenaState).
	edits       int
	curLen      int64
	budget      int64
	reusedNodes int
	reusedBytes uint64

	offset    *treeOffset
	overlay   *treeEditOverlay
	synthetic *syntheticNode

	// The nodes below root. mu guards making them and refreshing them; reading
	// one that exists and is up to date takes no lock. They live as long as the
	// tree, so they come from blocks: nodeBlock, kidBlock and slotBlock are what
	// is left of the current ones.
	mu        sync.Mutex
	nodeBlock []Node
	kidBlock  []nodeKids
	slotBlock []atomic.Pointer[Node]
	kidBlocks [][]nodeKids // every kid block, so that release can cut the links
	nodeEdits uint32       // edits after which the nodes below root were left stale
	nodeBytes uint64       // size of all blocks

	made              atomic.Int64
	released          atomic.Bool
	rootForceHasError atomic.Bool

	subtreeRooted bool
	broken        bool
	incremental   bool
	fromStream    bool
}

func (o *treeOwner) isLiveCore() bool {
	return o != nil && o.synthetic == nil && o.ct != nil && o.rd.S != nil && !o.released.Load()
}

func (o *treeOwner) canUseDirectCore() bool {
	return o.isLiveCore() && o.overlay == nil && o.offset == nil
}

func (o *treeOwner) hasEditOverlay() bool {
	return o != nil && o.overlay != nil
}

func (o *treeOwner) onlyRoot() bool {
	return o != nil && o.made.Load() <= 1
}

const (
	maxNodeBlock = 128 // nodes, or child lists, in one block
	maxSlotBlock = 512 // child slots in one block
)

// blockSize doubles the block with the number of nodes, so that reading one
// node of a tree does not pay for 128.
func (o *treeOwner) blockSize(limit int) int {
	size := 4
	for made := int(o.made.Load()); size < limit && size < made; {
		size *= 2
	}
	return size
}

// makeNodeLocked makes the child of parent that value describes.
func (o *treeOwner) makeNodeLocked(parent *Node, value ccore.Node) *Node {
	if len(o.nodeBlock) == 0 {
		o.nodeBlock = make([]Node, o.blockSize(maxNodeBlock))
		o.nodeBytes += uint64(len(o.nodeBlock)) * uint64(unsafe.Sizeof(Node{}))
	}
	n := &o.nodeBlock[0]
	o.nodeBlock = o.nodeBlock[1:]
	n.owner, n.parent, n.val, n.edits, n.ord = o, parent, value, o.nodeEdits, value.Ordinal
	return n
}

// kidsLocked returns parent's child slots, and makes them for the first child.
func (o *treeOwner) kidsLocked(parent *Node) *nodeKids {
	if k := parent.kids.Load(); k != nil {
		return k
	}
	o.refreshLocked(parent)
	count := int(o.rd.ChildCount(parent.val))
	if len(o.kidBlock) == 0 {
		o.kidBlock = make([]nodeKids, o.blockSize(maxNodeBlock))
		o.kidBlocks = append(o.kidBlocks, o.kidBlock)
		o.nodeBytes += uint64(len(o.kidBlock)) * uint64(unsafe.Sizeof(nodeKids{}))
	}
	k := &o.kidBlock[0]
	o.kidBlock = o.kidBlock[1:]
	if count > len(o.slotBlock) {
		size := max(o.blockSize(maxSlotBlock), count)
		o.slotBlock = make([]atomic.Pointer[Node], size)
		o.nodeBytes += uint64(size) * uint64(unsafe.Sizeof(o.slotBlock[0]))
	}
	k.slots = o.slotBlock[:count:count]
	o.slotBlock = o.slotBlock[count:]
	parent.kids.Store(k)
	return k
}

// internLocked returns the child of parent at c.Ordinal, and makes it from c if
// it does not exist.
func (o *treeOwner) internLocked(c ccore.Node, parent *Node) (n *Node, made bool) {
	k := o.kidsLocked(parent)
	if uint64(c.Ordinal) >= uint64(len(k.slots)) {
		return nil, false
	}
	slot := &k.slots[c.Ordinal]
	if n = slot.Load(); n != nil {
		return n, false
	}
	n = o.makeNodeLocked(parent, c)
	slot.Store(n)
	o.made.Add(1)
	return n, true
}

func (o *treeOwner) intern(c ccore.Node, parent *Node) *Node {
	if n := parent.kid(c.Ordinal); n != nil {
		return n
	}
	o.mu.Lock()
	n, made := o.internLocked(c, parent)
	o.mu.Unlock()
	if made {
		ccoreViewsMade.Add(1)
	}
	return n
}

func (o *treeOwner) internChildren(kids []ccore.Node, parent *Node) []*Node {
	out := make([]*Node, len(kids))
	missing := false
	for i := range kids {
		out[i] = parent.kid(kids[i].Ordinal)
		missing = missing || out[i] == nil
	}
	if !missing {
		return out
	}
	created := int64(0)
	o.mu.Lock()
	for i := range kids {
		if out[i] == nil {
			n, made := o.internLocked(kids[i], parent)
			out[i] = n
			if made {
				created++
			}
		}
	}
	o.mu.Unlock()
	ccoreViewsMade.Add(created)
	return out
}

// refresh brings n up to date after Tree.Edit.
func (o *treeOwner) refresh(n *Node) {
	o.mu.Lock()
	o.refreshLocked(n)
	o.mu.Unlock()
}

// refreshLocked brings n and its stale ancestors up to date. An edit keeps the
// shape of the tree, so each node keeps its parent and its ordinal; its record
// and its start can change. One pass over a parent's children refreshes all of
// them that exist, so reading a whole child list costs its length, not its square.
func (o *treeOwner) refreshLocked(n *Node) {
	if !o.isLiveCore() {
		return
	}
	var chainBuf [32]*Node
	chain := chainBuf[:0]
	for p := n; p != nil && p.edits != o.nodeEdits; p = p.parent {
		chain = append(chain, p)
	}
	refreshed := int64(0)
	var kidBuf [16]ccore.Node
	for i := len(chain) - 1; i >= 0; i-- {
		stale := chain[i]
		if stale.edits == o.nodeEdits {
			continue // the pass for a sibling's parent did it
		}
		if stale.parent == nil { // a copy that the caller made of the root
			stale.val = o.root.val
			atomic.StoreUint32(&stale.edits, o.nodeEdits)
			continue
		}
		now := o.rd.Children(stale.parent.val, kidBuf[:0])
		slots := stale.parent.kids.Load().slots
		for j := range slots {
			// Skip a kid that is up to date: another goroutine can be reading it.
			if kid := slots[j].Load(); kid != nil && kid.edits != o.nodeEdits {
				kid.val = now[j]
				atomic.StoreUint32(&kid.edits, o.nodeEdits)
				refreshed++
			}
		}
	}
	ccoreViewSparseMoved.Add(refreshed)
}

func (o *treeOwner) release() {
	if o == nil || o.synthetic != nil {
		return
	}
	if !o.released.CompareAndSwap(false, true) {
		return
	}
	o.releaseCore()
	o.mu.Lock()
	// A caller that still holds a node keeps its block and those of its ancestors.
	// Cut the way down, so that holding the root does not keep every node.
	for _, block := range o.kidBlocks {
		clear(block)
	}
	o.nodeBlock, o.kidBlock, o.slotBlock, o.kidBlocks = nil, nil, nil, nil
	o.overlay = nil
	o.root = nil
	o.mu.Unlock()
}

func (o *treeOwner) releaseCore() {
	if o == nil {
		return
	}
	if o.ct != nil {
		o.ct.Release()
		o.ct = nil
	}
	o.rd = ccore.NodeReader{}
}

func (o *treeOwner) valueByteRange(c ccore.Node) (uint32, uint32) {
	sb := c.Start.Bytes()
	eb := o.rd.EndByte(c)
	if o.offset != nil {
		sb = o.offset.applyByte(sb)
		eb = o.offset.applyByte(eb)
	}
	return sb, eb
}

func (o *treeOwner) valueStartPoint(c ccore.Node) Point {
	p := Point{Row: c.Start.Row(), Column: c.Start.Col()}
	if o.offset != nil {
		p = o.offset.applyPoint(p)
	}
	return p
}

func (o *treeOwner) valueEndPoint(c ccore.Node) Point {
	end := o.rd.End(c)
	p := Point{Row: end.Row(), Column: end.Col()}
	if o.offset != nil {
		p = o.offset.applyPoint(p)
	}
	return p
}

func (o *treeOwner) valueRange(c ccore.Node) Range {
	end := o.rd.End(c)
	sb, eb := c.Start.Bytes(), end.Bytes()
	sp := Point{Row: c.Start.Row(), Column: c.Start.Col()}
	ep := Point{Row: end.Row(), Column: end.Col()}
	if o.offset != nil {
		sb = o.offset.applyByte(sb)
		eb = o.offset.applyByte(eb)
		sp = o.offset.applyPoint(sp)
		ep = o.offset.applyPoint(ep)
	}
	return Range{StartByte: sb, EndByte: eb, StartPoint: sp, EndPoint: ep}
}

func (o *treeOwner) baseOverlayNodeState(c ccore.Node, isRoot bool) *overlayNodeState {
	rng := o.valueRange(c)
	hasErr := o.rd.HasError(c)
	if isRoot && o.rootForceHasError.Load() {
		hasErr = true
	}
	padBytes := o.rd.S.Padding(c.H).Bytes()
	padStart := uint32(0)
	if rng.StartByte >= padBytes {
		padStart = rng.StartByte - padBytes
	}
	return &overlayNodeState{
		padStartByte:      padStart,
		startByte:         rng.StartByte,
		endByte:           rng.EndByte,
		startPoint:        rng.StartPoint,
		endPoint:          rng.EndPoint,
		dirty:             o.rd.HasChanges(c),
		visibleFirstChild: isRoot,
		dependsOnCol:      o.rd.S.DependsOnColumn(c.H),
		hasError:          hasErr,
		isMissing:         o.rd.Missing(c),
		handle:            c.H,
		store:             o.rd.S,
		isRoot:            isRoot,
	}
}

func (o *treeOwner) ensureOverlay() *treeEditOverlay {
	if o.overlay != nil {
		return o.overlay
	}
	if !o.isLiveCore() || o.root == nil {
		return nil
	}
	ov := &treeEditOverlay{
		root:                o.baseOverlayNodeState(o.root.val, true),
		extendAtEndBoundary: true,
	}
	o.overlay = ov
	return ov
}

func (o *treeOwner) applyOverlayOp(op overlayOp) {
	ov := o.ensureOverlay()
	if ov == nil {
		return
	}
	ov.mu.Lock()
	if op.isOffset {
		ov.hasOffset = true
	}
	ov.ops = append(ov.ops, op)
	applyOverlayOpToRoot(ov.root, op, ov.extendAtEndBoundary)
	ov.mu.Unlock()
}

func (o *treeOwner) applyOverlayEdit(edit InputEdit) {
	o.applyOverlayOp(overlayOp{edit: edit, includePadding: true})
}

func (o *treeOwner) applyOverlayNodeEdit(edit InputEdit) {
	o.applyOverlayOp(overlayOp{edit: edit, includePadding: false})
}

func applyOverlayOpToRoot(st *overlayNodeState, op overlayOp, extendAtEndBoundary bool) {
	if op.isOffset {
		st.applyOffset(op.offsetBytes, op.offsetPoint)
		st.recordStep(overlayEditOffset)
		return
	}
	edit := op.edit
	if inputEditIsSingleByteReplacement(edit) {
		if st.endByte <= edit.StartByte {
			// C/subtree.c:716: at the root a real edit starting
			// exactly at end+lookahead still marks (see rootEditMarks).
			if st.rootEditMarks(edit) {
				st.dirty = true
				st.recordStep(overlayEditNoopMark)
				return
			}
			st.recordStep(overlayEditNone)
			return
		}
		if st.startByte >= edit.OldEndByte && !(op.includePadding && st.editHitsPadding(edit)) {
			st.recordStep(overlayEditNone)
			return
		}
		st.dirty = true
		st.recordStep(overlayEditRecurse)
		return
	}
	byteDelta := int64(edit.NewEndByte) - int64(edit.OldEndByte)
	rowDelta := int64(edit.NewEndPoint.Row) - int64(edit.OldEndPoint.Row)
	hasTailShift := byteDelta != 0 || edit.NewEndPoint != edit.OldEndPoint
	applyOverlayEditOverlap(st, edit, byteDelta, rowDelta, hasTailShift, extendAtEndBoundary, op.includePadding)
}

func applyOverlayEditOverlap(st *overlayNodeState, edit InputEdit, byteDelta, rowDelta int64, hasTailShift, extendAtEndBoundary, includePadding bool) {
	// C/subtree.c:707,732-735,817-828: only a pure insertion may resize
	// a node ending exactly at the edit start.
	isPureInsertion := edit.OldEndByte == edit.StartByte
	if st.isRoot && !st.rootEditMarks(edit) {
		st.recordStep(overlayEditNone)
		return
	}
	if st.endByte <= edit.StartByte && !(hasTailShift && extendAtEndBoundary && isPureInsertion && st.endByte == edit.StartByte) {
		// C/subtree.c:716,788,826-827: a node before the edit can
		// still be marked through lookahead without changing its span.
		// The root reaches here only when rootEditMarks passed above,
		// so it is always marked.
		marks := st.isRoot || st.noopEditMarks(edit)
		if marks {
			st.dirty = true
			st.recordStep(overlayEditNoopMark)
			return
		}
		st.recordStep(overlayEditNone)
		return
	}
	if st.startByte >= edit.OldEndByte {
		if includePadding && st.editHitsPadding(edit) {
			if hasTailShift {
				st.shift(edit, byteDelta, rowDelta)
			}
			st.dirty = true
			st.recordStep(overlayEditRecurse)
			return
		}
		if !hasTailShift {
			st.recordStep(overlayEditNone)
			return
		}
		st.shift(edit, byteDelta, rowDelta)
		st.recordStep(overlayEditShift)
		return
	}
	st.dirty = true
	if st.padStartByte > edit.StartByte {
		st.padStartByte = edit.NewEndByte
	}
	if st.startByte > edit.StartByte {
		st.startByte = edit.NewEndByte
		st.startPoint = edit.NewEndPoint
	}
	if st.endByte <= edit.OldEndByte {
		st.endByte = edit.NewEndByte
		st.endPoint = edit.NewEndPoint
	} else {
		st.endByte = addUint32Delta(st.endByte, byteDelta)
		st.endPoint = shiftPointAfterEdit(st.endPoint, edit, rowDelta)
	}
	st.recordStep(overlayEditRecurse)
}

func applyOverlayOpToChildren(pState *overlayNodeState, kids []*overlayNodeState, op overlayOp, step int, extendAtEndBoundary bool) {
	pAction := pState.actions[step]
	pStartRow := pState.postStartRow[step]
	switch pAction {
	case overlayEditNone:
		for _, c := range kids {
			c.recordStep(overlayEditNone)
		}
	case overlayEditOffset:
		for _, c := range kids {
			c.applyOffset(op.offsetBytes, op.offsetPoint)
			c.recordStep(overlayEditOffset)
		}
	case overlayEditShift:
		edit := op.edit
		byteDelta := int64(edit.NewEndByte) - int64(edit.OldEndByte)
		rowDelta := int64(edit.NewEndPoint.Row) - int64(edit.OldEndPoint.Row)
		for _, c := range kids {
			c.shift(edit, byteDelta, rowDelta)
			c.recordStep(overlayEditShift)
		}
	case overlayEditColumnMark:
		prevEndRow := pStartRow
		stopped := false
		for i, c := range kids {
			if !stopped && i > 0 && (!pState.dependsOnCol || prevEndRow > pStartRow) {
				stopped = true
			}
			if stopped {
				c.recordStep(overlayEditNone)
				continue
			}
			endRow := c.endPoint.Row
			c.dirty = true
			c.recordStep(overlayEditColumnMark)
			prevEndRow = endRow
		}
	case overlayEditShiftAndMark:
		edit := op.edit
		byteDelta := int64(edit.NewEndByte) - int64(edit.OldEndByte)
		rowDelta := int64(edit.NewEndPoint.Row) - int64(edit.OldEndPoint.Row)
		prevEndRow := pStartRow
		stopped := false
		for i, c := range kids {
			c.shift(edit, byteDelta, rowDelta)
			if !stopped && i > 0 && (!pState.dependsOnCol || prevEndRow > pStartRow) {
				stopped = true
			}
			if stopped {
				c.recordStep(overlayEditShift)
				continue
			}
			endRow := c.endPoint.Row
			c.dirty = true
			c.recordStep(overlayEditShiftAndMark)
			prevEndRow = endRow
		}
	case overlayEditNoopMark:
		for _, c := range kids {
			if c.noopEditMarks(op.edit) {
				c.dirty = true
				c.recordStep(overlayEditNoopMark)
			} else {
				c.recordStep(overlayEditNone)
			}
		}
	case overlayEditRecurse:
		edit := op.edit
		if inputEditIsSingleByteReplacement(edit) {
			rule := editColumnRule{
				parentDependsOnColumn: pState.dependsOnCol,
				columnShifted:         editShiftsTextAfterIt(edit),
				parentStartRow:        pStartRow,
				editOldEndRow:         edit.OldEndPoint.Row,
			}
			prevEndRow := pStartRow
			broke := false
			for _, c := range kids {
				if broke {
					c.recordStep(overlayEditNone)
					continue
				}
				childLeftRow := prevEndRow
				prevEndRow = c.endPoint.Row
				if c.endByte <= edit.StartByte {
					if c.noopEditMarks(edit) {
						c.dirty = true
						c.recordStep(overlayEditNoopMark)
						continue
					}
					c.recordStep(overlayEditNone)
					continue
				}
				if c.startByte >= edit.OldEndByte {
					if op.includePadding && c.editHitsPadding(edit) {
						c.dirty = true
						c.recordStep(overlayEditRecurse)
						continue
					}
					if op.includePadding && c.hasFirstEdit && c.syncedEdits == 0 {
						// The memoized first-edit value (including the column
						// clauses at C/subtree.c:793-805) says C breaks or
						// skips before this kid at some raw level, so the
						// visible column rule must not mark it through a
						// hidden sibling. The break is inside that raw
						// level's own loop (C/subtree.c:781), so later
						// visible siblings are judged on their own raw
						// paths, not stopped here.
						c.recordStep(overlayEditNone)
						continue
					}
					if !rule.active() || rule.breaksAt(c.dependsOnCol, childLeftRow) {
						broke = true
						c.recordStep(overlayEditNone)
						continue
					}
					c.dirty = true
					c.recordStep(overlayEditColumnMark)
					continue
				}
				c.dirty = true
				c.recordStep(overlayEditRecurse)
			}
			return
		}
		byteDelta := int64(edit.NewEndByte) - int64(edit.OldEndByte)
		rowDelta := int64(edit.NewEndPoint.Row) - int64(edit.OldEndPoint.Row)
		hasTailShift := byteDelta != 0 || edit.NewEndPoint != edit.OldEndPoint
		// C/subtree.c:707,732-735,817-828: only a pure insertion may
		// resize a child ending exactly at the edit start.
		isPureInsertion := edit.OldEndByte == edit.StartByte
		rule := editColumnRule{
			parentDependsOnColumn: pState.dependsOnCol,
			columnShifted:         hasTailShift,
			parentStartRow:        pStartRow,
			editOldEndRow:         edit.OldEndPoint.Row,
		}
		prevEndRow := pStartRow
		broke := false
		for _, c := range kids {
			if broke {
				c.recordStep(overlayEditNone)
				continue
			}
			childLeftRow := prevEndRow
			prevEndRow = c.endPoint.Row
			if c.endByte <= edit.StartByte && !(hasTailShift && extendAtEndBoundary && isPureInsertion && c.endByte == edit.StartByte) {
				if c.noopEditMarks(edit) {
					c.dirty = true
					c.recordStep(overlayEditNoopMark)
					continue
				}
				c.recordStep(overlayEditNone)
				continue
			}
			if c.startByte >= edit.OldEndByte {
				if op.includePadding && c.editHitsPadding(edit) {
					if hasTailShift {
						c.shift(edit, byteDelta, rowDelta)
					}
					c.dirty = true
					c.recordStep(overlayEditRecurse)
					continue
				}
				if op.includePadding && c.hasFirstEdit && c.syncedEdits == 0 {
					// The memoized first-edit value says C does not reach
					// this kid (see the single-byte branch above); shift
					// its range without marking it, and judge later
					// siblings on their own raw paths.
					if hasTailShift {
						c.shift(edit, byteDelta, rowDelta)
						c.recordStep(overlayEditShift)
					} else {
						c.recordStep(overlayEditNone)
					}
					continue
				}
				invalidate := rule.active() && !rule.breaksAt(c.dependsOnCol, childLeftRow)
				if !invalidate && !hasTailShift {
					broke = true
					c.recordStep(overlayEditNone)
					continue
				}
				if hasTailShift {
					c.shift(edit, byteDelta, rowDelta)
				}
				if invalidate {
					c.dirty = true
					if hasTailShift {
						c.recordStep(overlayEditShiftAndMark)
					} else {
						c.recordStep(overlayEditColumnMark)
					}
				} else {
					c.recordStep(overlayEditShift)
				}
				continue
			}
			applyOverlayEditOverlap(c, edit, byteDelta, rowDelta, hasTailShift, extendAtEndBoundary, op.includePadding)
		}
	}
}

// overlayState returns the synchronized overlay state for n, evaluating any
// unsynced ancestor levels iteratively top-down so deep trees never recurse.
func (o *treeOwner) overlayState(n *Node) *overlayNodeState {
	ov := o.overlay
	if ov == nil || n == nil {
		return nil
	}
	ov.mu.RLock()
	totalOps := len(ov.ops)
	if n == o.root {
		st := ov.root
		ov.mu.RUnlock()
		return st
	}
	var ordBuf [64]uint32
	ords := ordBuf[:0]
	cur := n
	reachedRoot := false
	for cur != nil {
		if cur == o.root {
			reachedRoot = true
			break
		}
		if cur.parent == nil {
			break
		}
		ords = append(ords, cur.ord)
		cur = cur.parent
	}
	if reachedRoot {
		st := ov.root
		found := true
		for i := len(ords) - 1; i >= 0; i-- {
			ord := int(ords[i])
			if !st.kidsBuilt || ord < 0 || ord >= len(st.kids) {
				found = false
				break
			}
			st = st.kids[ord]
		}
		if found && st.syncedEdits == totalOps {
			ov.mu.RUnlock()
			return st
		}
	}
	ov.mu.RUnlock()

	ov.mu.Lock()
	defer ov.mu.Unlock()
	return o.overlayStateLocked(ov, n)
}

func (o *treeOwner) overlayStateLocked(ov *treeEditOverlay, n *Node) *overlayNodeState {
	if n == o.root {
		return ov.root
	}
	var chainBuf [64]*Node
	chain := chainBuf[:0]
	cur := n
	for cur != nil && cur != o.root {
		chain = append(chain, cur)
		cur = cur.parent
	}
	if cur != o.root {
		return ov.root
	}
	var scratch [16]ccore.Node
	pState := ov.root
	for i := len(chain) - 1; i >= 0; i-- {
		target := chain[i]
		parent := target.parent
		if parent == nil {
			return ov.root
		}
		kids := o.overlayChildrenAtLocked(ov, *parent.core(), pState, scratch[:0])
		idx := int(target.ord)
		if idx < 0 || idx >= len(kids) {
			return pState
		}
		pState = kids[idx]
	}
	return pState
}

func (o *treeOwner) overlayChildrenAtLocked(ov *treeEditOverlay, pVal ccore.Node, pState *overlayNodeState, scratch []ccore.Node) []*overlayNodeState {
	totalOps := len(ov.ops)
	if !pState.kidsBuilt {
		rawKids := o.rd.Children(pVal, scratch[:0])
		kids := make([]*overlayNodeState, len(rawKids))
		for i := range rawKids {
			kids[i] = o.baseOverlayNodeState(rawKids[i], false)
			kids[i].visibleFirstChild = i == 0
		}
		pState.kids = kids
		pState.kidsBuilt = true
	}
	kids := pState.kids
	if len(kids) == 0 {
		return kids
	}
	// Record each kid's first-edit value before step 0 is applied to
	// them, so editHitsPadding can consult it during that sync. This is
	// also where kids built before op 0 existed get their values.
	if !pState.kidsFirstEditAssigned && kids[0].syncedEdits == 0 && totalOps > 0 {
		if o.overlayAssignFirstEditKids(ov, pVal, pState, kids) {
			pState.kidsFirstEditAssigned = true
		}
	}
	synced := kids[0].syncedEdits
	for step := synced; step < totalOps; step++ {
		applyOverlayOpToChildren(pState, kids, ov.ops[step], step, ov.extendAtEndBoundary)
	}
	return kids
}

func (o *treeOwner) overlayStateForStackLocked(ov *treeEditOverlay, stack []cursorFrame) *overlayNodeState {
	if len(stack) == 0 {
		return nil
	}
	pState := ov.root
	if rootNode := stack[0].exposed; rootNode != nil && rootNode != o.root {
		pState = o.overlayStateLocked(ov, rootNode)
	}
	if pState == nil || len(stack) == 1 {
		return pState
	}
	var scratch [16]ccore.Node
	for i := 1; i < len(stack); i++ {
		kids := o.overlayChildrenAtLocked(ov, stack[i-1].value, pState, scratch[:0])
		idx := int(stack[i].value.Ordinal)
		if idx < 0 || idx >= len(kids) {
			return nil
		}
		pState = kids[idx]
	}
	return pState
}

// overlayStateForStack returns the synchronized overlay state for the cursor's
// top frame without interning any public *Node headers.
func (o *treeOwner) overlayStateForStack(stack []cursorFrame) *overlayNodeState {
	ov := o.overlay
	if ov == nil || len(stack) == 0 {
		return nil
	}
	ov.mu.RLock()
	totalOps := len(ov.ops)
	if len(stack) == 1 && (stack[0].exposed == nil || stack[0].exposed == o.root) {
		st := ov.root
		ov.mu.RUnlock()
		return st
	}
	if stack[0].exposed == nil || stack[0].exposed == o.root {
		st := ov.root
		found := true
		for i := 1; i < len(stack); i++ {
			ord := int(stack[i].value.Ordinal)
			if !st.kidsBuilt || ord < 0 || ord >= len(st.kids) {
				found = false
				break
			}
			st = st.kids[ord]
		}
		if found && st.syncedEdits == totalOps {
			ov.mu.RUnlock()
			return st
		}
	}
	ov.mu.RUnlock()

	ov.mu.Lock()
	defer ov.mu.Unlock()
	return o.overlayStateForStackLocked(ov, stack)
}

// overlayChildrenForStack returns the synchronized overlay child states for the
// cursor's top frame without interning any public *Node headers, along with
// whether any offset op was applied to this overlay.
func (o *treeOwner) overlayChildrenForStack(stack []cursorFrame) ([]*overlayNodeState, bool) {
	ov := o.overlay
	if ov == nil || len(stack) == 0 {
		return nil, false
	}
	ov.mu.Lock()
	defer ov.mu.Unlock()
	pState := o.overlayStateForStackLocked(ov, stack)
	if pState == nil {
		return nil, ov.hasOffset
	}
	var scratch [16]ccore.Node
	return o.overlayChildrenAtLocked(ov, stack[len(stack)-1].value, pState, scratch[:0]), ov.hasOffset
}

func newSyntheticOwner(s *syntheticNode) *treeOwner {
	return &treeOwner{synthetic: s}
}

func (n *Node) supertypeMask() uint32 {
	if n == nil || n.owner == nil {
		return 0
	}
	if s := n.owner.synthetic; s != nil {
		return s.supertype
	}
	if !n.owner.isLiveCore() {
		return 0
	}
	return n.core().Mask
}

func (n *Node) hasSupertype(lang *Language, supertype Symbol) bool {
	bit := lang.supertypeBit(supertype)
	return bit != 0 && n.supertypeMask()&bit != 0
}

func (n *Node) isNamed() bool   { return n.IsNamed() }
func (n *Node) isExtra() bool   { return n.IsExtra() }
func (n *Node) isMissing() bool { return n.IsMissing() }
func (n *Node) hasError() bool  { return n.HasError() }
func (n *Node) dirty() bool     { return n.HasChanges() }

func (n *Node) setSyntheticFlag(flag nodeFlags, enabled bool) {
	if n == nil {
		return
	}
	if n.owner == nil {
		n.owner = newSyntheticOwner(&syntheticNode{childIndex: -1})
	}
	s := n.owner.synthetic
	if s == nil {
		return
	}
	if enabled {
		s.flags |= flag
	} else {
		s.flags &^= flag
	}
}

func (n *Node) setExtra(v bool)   { n.setSyntheticFlag(nodeFlagExtra, v) }
func (n *Node) setMissing(v bool) { n.setSyntheticFlag(nodeFlagMissing, v) }
func (n *Node) setHasError(v bool) {
	if n != nil && n.owner != nil && n.owner.synthetic == nil {
		if n == n.owner.root {
			n.owner.rootForceHasError.Store(v)
		}
		return
	}
	n.setSyntheticFlag(nodeFlagHasError, v)
}
func (n *Node) setDirty(v bool) { n.setSyntheticFlag(nodeFlagDirty, v) }

// nodeParentLink returns the parent of a hand-built node, and the node's index
// there if it is known. A node of a parsed tree has its index in ord.
func nodeParentLink(n *Node) (*Node, int, bool) {
	if n == nil || n.parent == nil {
		return nil, -1, false
	}
	if o := n.owner; o != nil && o.synthetic != nil && o.synthetic.childIndex >= 0 {
		return n.parent, int(o.synthetic.childIndex), true
	}
	return n.parent, -1, false
}

func nodeEditRoot(n *Node) *Node {
	if n == nil {
		return nil
	}
	if o := n.owner; o != nil && o.synthetic == nil && o.root != nil {
		return o.root
	}
	root := n
	for root.parent != nil {
		root = root.parent
	}
	return root
}

type materializeReason uint8

const (
	materializeForParentAPI materializeReason = iota
	materializeForQuery
	materializeForCursor
	materializeForEdit
)

type stackEntry struct {
	node *Node
}

func stackEntryNode(entry stackEntry) *Node       { return entry.node }
func stackEntryNodeIsNamed(entry stackEntry) bool { return entry.node.IsNamed() }
func nodeChildCountNoMaterialize(n *Node) int     { return n.ChildCount() }

func nodeChildAtForReason(n *Node, i int, _ materializeReason) *Node {
	return n.Child(i)
}

func nodeChildEntryAtNoMaterialize(n *Node, i int) (stackEntry, bool) {
	child := n.Child(i)
	if child == nil {
		return stackEntry{}, false
	}
	return stackEntry{node: child}, true
}

func nodeFieldIDAt(n *Node, i int) FieldID {
	if n == nil || n.owner == nil || i < 0 {
		return 0
	}
	o := n.owner
	if s := o.synthetic; s != nil {
		if i >= len(s.fieldIDs) {
			return 0
		}
		return s.fieldIDs[i]
	}
	if !o.isLiveCore() || n.core().H == 0 || uint64(i) >= 1<<32 {
		return 0
	}
	if cached := n.kid(uint32(i)); cached != nil {
		return FieldID(cached.core().Field)
	}
	k, ok := o.rd.Child(*n.core(), uint32(i))
	if !ok {
		return 0
	}
	return FieldID(k.Field)
}

// ParseStopReason reports why parsing terminated.
type ParseStopReason string

const (
	ParseStopNone               ParseStopReason = "none"
	ParseStopAccepted           ParseStopReason = "accepted"
	ParseStopAcceptedPrefix     ParseStopReason = "accepted_prefix"
	ParseStopNoStacksAlive      ParseStopReason = "no_stacks_alive"
	ParseStopTokenSourceEOF     ParseStopReason = "token_source_eof"
	ParseStopTimeout            ParseStopReason = "timeout"
	ParseStopCancelled          ParseStopReason = "cancelled"
	ParseStopIterationLimit     ParseStopReason = "iteration_limit"
	ParseStopStackDepthLimit    ParseStopReason = "stack_depth_limit"
	ParseStopNodeLimit          ParseStopReason = "node_limit"
	ParseStopMemoryBudget       ParseStopReason = "memory_budget"
	ParseStopReuseBudget        ParseStopReason = "reuse_budget"
	ParseStopInvariantViolation ParseStopReason = "invariant_violation"
)

// ParseRuntime captures parser-loop diagnostics for a completed tree.
type ParseRuntime struct {
	StopReason                   ParseStopReason
	RetryStopReason              ParseStopReason
	IncrementalOldTreeReuseRoute bool
	SourceLen                    uint32
	ExpectedEOFByte              uint32
	RootEndByte                  uint32
	Truncated                    bool
	TokenSourceEOFEarly          bool
	TokensConsumed               uint64
	LastTokenEndByte             uint32
	LastTokenSymbol              Symbol
	LastTokenWasEOF              bool
	IterationLimit               int
	NodeLimit                    int
	MemoryBudgetBytes            int64
	MemoryBudgetStopSource       string
	RuntimeHeapGrowthBytes       uint64
	RuntimeSysGrowthBytes        uint64
	Iterations                   int
	NodesAllocated               int
	ArenaBytesAllocated          int64
	MaxStacksSeen                int
	SingleStackTokens            uint64
	MultiStackTokens             uint64
	MultiStackIterations         int
}

var parseRuntimePool = sync.Pool{
	New: func() any {
		return &ParseRuntime{StopReason: ParseStopNone}
	},
}

var parseRuntimeNone = ParseRuntime{StopReason: ParseStopNone}

func acquireParseRuntime() *ParseRuntime {
	rt := parseRuntimePool.Get().(*ParseRuntime)
	*rt = ParseRuntime{StopReason: ParseStopNone}
	return rt
}

func releaseParseRuntime(rt *ParseRuntime) {
	if rt == nil || rt == &parseRuntimeNone {
		return
	}
	*rt = ParseRuntime{}
	parseRuntimePool.Put(rt)
}

// Summary returns the runtime counters as one line of space-separated
// key=value fields: truncated, stopReason, tokenEOFEarly, tokens, lastTokenEnd,
// expectedEOF, lastTokenSymbol, lastTokenEOF, iterations (used/limit), nodes
// (allocated/limit), arena (allocated bytes/memory budget) and maxStacks. When
// MemoryBudgetStopSource is set, it appends memoryBudgetStop={source=...
// heapGrowth=... sysGrowth=...}. An empty StopReason prints as ParseStopNone.
func (rt ParseRuntime) Summary() string {
	stopReason := rt.StopReason
	if stopReason == "" {
		stopReason = ParseStopNone
	}
	s := fmt.Sprintf(
		"truncated=%v stopReason=%s tokenEOFEarly=%v tokens=%d lastTokenEnd=%d expectedEOF=%d lastTokenSymbol=%d lastTokenEOF=%v iterations=%d/%d nodes=%d/%d arena=%d/%d maxStacks=%d",
		rt.Truncated, stopReason, rt.TokenSourceEOFEarly, rt.TokensConsumed,
		rt.LastTokenEndByte, rt.ExpectedEOFByte, rt.LastTokenSymbol, rt.LastTokenWasEOF,
		rt.Iterations, rt.IterationLimit, rt.NodesAllocated, rt.NodeLimit,
		rt.ArenaBytesAllocated, rt.MemoryBudgetBytes, rt.MaxStacksSeen,
	)
	if rt.MemoryBudgetStopSource != "" {
		s += fmt.Sprintf(
			" memoryBudgetStop={source=%s heapGrowth=%d sysGrowth=%d}",
			rt.MemoryBudgetStopSource,
			rt.RuntimeHeapGrowthBytes,
			rt.RuntimeSysGrowthBytes,
		)
	}
	return s
}

// Symbol returns the node's grammar symbol. Returns 0 for a nil node.
func (n *Node) Symbol() Symbol {
	if n == nil || n.owner == nil {
		return 0
	}
	if s := n.owner.synthetic; s != nil {
		return s.symbol
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return 0
	}
	return Symbol(o.rd.Symbol(*n.core()))
}

// ParseState returns the parser state associated with this node. Returns 0
// for a nil node.
func (n *Node) ParseState() StateID {
	if n == nil || n.owner == nil {
		return 0
	}
	if s := n.owner.synthetic; s != nil {
		return s.parseState
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 || o.tables == nil {
		return 0
	}
	st := o.rd.ParseState(*n.core())
	if StateID(st) == ccoreStateNone {
		return 0
	}
	return StateID(o.tables.NextState(st, o.rd.GrammarSymbol(*n.core())))
}

// PreGotoState returns the parse state recorded for this node. Returns 0 for
// a nil node or a fragile node without a state.
func (n *Node) PreGotoState() StateID {
	if n == nil || n.owner == nil {
		return 0
	}
	if s := n.owner.synthetic; s != nil {
		return s.preGotoState
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return 0
	}
	st := o.rd.ParseState(*n.core())
	if StateID(st) == ccoreStateNone {
		return 0
	}
	return StateID(st)
}

// IsNamed reports whether this is a named node. Returns false for a nil node.
func (n *Node) IsNamed() bool {
	if n == nil || n.owner == nil {
		return false
	}
	if s := n.owner.synthetic; s != nil {
		return s.flags&nodeFlagNamed != 0
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return false
	}
	return o.rd.Named(*n.core())
}

// IsExtra reports whether this node was marked as extra syntax.
func (n *Node) IsExtra() bool {
	if n == nil || n.owner == nil {
		return false
	}
	if s := n.owner.synthetic; s != nil {
		return s.flags&nodeFlagExtra != 0
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return false
	}
	return o.rd.Extra(*n.core())
}

// IsMissing reports whether this node was inserted by error recovery.
func (n *Node) IsMissing() bool {
	if n == nil || n.owner == nil {
		return false
	}
	if s := n.owner.synthetic; s != nil {
		return s.flags&nodeFlagMissing != 0
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return false
	}
	return o.rd.Missing(*n.core())
}

// IsError reports whether this node is an explicit error node.
func (n *Node) IsError() bool {
	return n != nil && n.Symbol() == errorSymbol
}

// HasError reports whether this node or any descendant contains a parse error.
func (n *Node) HasError() bool {
	if n == nil || n.owner == nil {
		return false
	}
	if s := n.owner.synthetic; s != nil {
		return s.flags&nodeFlagHasError != 0
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return false
	}
	if n == o.root && o.rootForceHasError.Load() {
		return true
	}
	return o.rd.HasError(*n.core())
}

// HasErrorOrMissing reports whether this node or a descendant contains an
// ERROR or MISSING node.
func (n *Node) HasErrorOrMissing() bool {
	if n == nil || n.owner == nil {
		return false
	}
	if n.HasError() || n.IsError() || n.IsMissing() {
		return true
	}
	o := n.owner
	if o.synthetic == nil {
		if !o.isLiveCore() || n.core().H == 0 {
			return false
		}
		var local [64]ccore.Node
		stack := append(local[:0], *n.core())
		var kidBuf [16]ccore.Node
		for len(stack) > 0 {
			last := len(stack) - 1
			cur := stack[last]
			stack = stack[:last]
			for _, child := range o.rd.Children(cur, kidBuf[:0]) {
				if o.rd.HasError(child) || o.rd.IsError(child) || o.rd.Missing(child) {
					return true
				}
				if o.rd.ChildCount(child) > 0 {
					stack = append(stack, child)
				}
			}
		}
		return false
	}
	var local [64]*Node
	stack := append(local[:0], n)
	for len(stack) > 0 {
		last := len(stack) - 1
		current := stack[last]
		stack = stack[:last]
		if current.owner == nil || current.owner.synthetic == nil {
			continue
		}
		for _, child := range current.owner.synthetic.children {
			if child == nil {
				continue
			}
			if child.HasError() || child.IsError() || child.IsMissing() {
				return true
			}
			stack = append(stack, child)
		}
	}
	return false
}

// HasChanges reports whether this node was marked dirty by Tree.Edit.
func (n *Node) HasChanges() bool {
	if n == nil || n.owner == nil {
		return false
	}
	if s := n.owner.synthetic; s != nil {
		return s.flags&nodeFlagDirty != 0
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return false
	}
	if o.overlay != nil {
		if st := o.overlayState(n); st != nil {
			return st.dirty
		}
	}
	return o.rd.HasChanges(*n.core())
}

// StartByte returns the byte offset where this node begins.
func (n *Node) StartByte() uint32 {
	if n == nil || n.owner == nil {
		return 0
	}
	if s := n.owner.synthetic; s != nil {
		return s.startByte
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return 0
	}
	if o.overlay != nil {
		if st := o.overlayState(n); st != nil {
			return st.startByte
		}
	}
	sb := n.core().Start.Bytes()
	if o.offset != nil {
		sb = o.offset.applyByte(sb)
	}
	return sb
}

// EndByte returns the byte offset where this node ends (exclusive).
func (n *Node) EndByte() uint32 {
	if n == nil || n.owner == nil {
		return 0
	}
	if s := n.owner.synthetic; s != nil {
		return s.endByte
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return 0
	}
	if o.overlay != nil {
		if st := o.overlayState(n); st != nil {
			return st.endByte
		}
	}
	eb := o.rd.EndByte(*n.core())
	if o.offset != nil {
		eb = o.offset.applyByte(eb)
	}
	return eb
}

// StartPoint returns the row/column position where this node begins.
func (n *Node) StartPoint() Point {
	if n == nil || n.owner == nil {
		return Point{}
	}
	if s := n.owner.synthetic; s != nil {
		return s.startPoint
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return Point{}
	}
	if o.overlay != nil {
		if st := o.overlayState(n); st != nil {
			return st.startPoint
		}
	}
	return o.valueStartPoint(*n.core())
}

// EndPoint returns the row/column position where this node ends.
func (n *Node) EndPoint() Point {
	if n == nil || n.owner == nil {
		return Point{}
	}
	if s := n.owner.synthetic; s != nil {
		return s.endPoint
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return Point{}
	}
	if o.overlay != nil {
		if st := o.overlayState(n); st != nil {
			return st.endPoint
		}
	}
	return o.valueEndPoint(*n.core())
}

// Range returns the full span of this node as a Range.
func (n *Node) Range() Range {
	if n == nil || n.owner == nil {
		return Range{}
	}
	if s := n.owner.synthetic; s != nil {
		return Range{
			StartByte:  s.startByte,
			EndByte:    s.endByte,
			StartPoint: s.startPoint,
			EndPoint:   s.endPoint,
		}
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return Range{}
	}
	if o.overlay != nil {
		if st := o.overlayState(n); st != nil {
			return Range{
				StartByte:  st.startByte,
				EndByte:    st.endByte,
				StartPoint: st.startPoint,
				EndPoint:   st.endPoint,
			}
		}
	}
	return o.valueRange(*n.core())
}

// Parent returns this node's parent, or nil if it is the root.
func (n *Node) Parent() *Node {
	if n == nil {
		return nil
	}
	return n.parent
}

// ChildCount returns the number of children (both named and anonymous).
func (n *Node) ChildCount() int {
	if n == nil || n.owner == nil {
		return 0
	}
	if s := n.owner.synthetic; s != nil {
		return len(s.children)
	}
	o := n.owner
	if !o.isLiveCore() || n.core().H == 0 {
		return 0
	}
	return int(o.rd.ChildCount(*n.core()))
}

// Child returns the i-th child, or nil if i is out of range.
func (n *Node) Child(i int) *Node {
	if n == nil || n.owner == nil || i < 0 {
		return nil
	}
	o := n.owner
	if s := o.synthetic; s != nil {
		if i >= len(s.children) {
			return nil
		}
		return s.children[i]
	}
	if !o.isLiveCore() || n.core().H == 0 || uint64(i) >= 1<<32 {
		return nil
	}
	if cached := n.kid(uint32(i)); cached != nil {
		return cached
	}
	k, ok := o.rd.Child(*n.core(), uint32(i))
	if !ok {
		return nil
	}
	return o.intern(k, n)
}

// NextSibling returns the next sibling node, or nil when this is the last child
// or has no parent.
func (n *Node) NextSibling() *Node {
	if n == nil || n.parent == nil {
		return nil
	}
	if o := n.owner; o != nil && o.synthetic == nil {
		return n.parent.Child(int(n.ord) + 1)
	}
	parent, index, ok := nodeParentLink(n)
	if parent == nil {
		return nil
	}
	childCount := parent.ChildCount()
	if ok && index >= 0 && index < childCount && parent.Child(index) == n {
		if index+1 < childCount {
			return parent.Child(index + 1)
		}
		return nil
	}
	for i := 0; i < childCount; i++ {
		if parent.Child(i) != n {
			continue
		}
		if i+1 < childCount {
			return parent.Child(i + 1)
		}
		return nil
	}
	return nil
}

// PrevSibling returns the previous sibling node, or nil when this is the first
// child or has no parent.
func (n *Node) PrevSibling() *Node {
	if n == nil || n.parent == nil {
		return nil
	}
	if o := n.owner; o != nil && o.synthetic == nil {
		if n.ord == 0 {
			return nil
		}
		return n.parent.Child(int(n.ord) - 1)
	}
	parent, index, ok := nodeParentLink(n)
	if parent == nil {
		return nil
	}
	childCount := parent.ChildCount()
	if ok && index >= 0 && index < childCount && parent.Child(index) == n {
		if index > 0 {
			return parent.Child(index - 1)
		}
		return nil
	}
	for i := 0; i < childCount; i++ {
		if parent.Child(i) != n {
			continue
		}
		if i > 0 {
			return parent.Child(i - 1)
		}
		return nil
	}
	return nil
}

// NamedChildCount returns the number of named children.
func (n *Node) NamedChildCount() int {
	if n == nil || n.owner == nil {
		return 0
	}
	o := n.owner
	if s := o.synthetic; s != nil {
		count := 0
		for _, child := range s.children {
			if child != nil && child.IsNamed() {
				count++
			}
		}
		return count
	}
	if !o.isLiveCore() || n.core().H == 0 {
		return 0
	}
	return int(o.rd.NamedChildCount(*n.core()))
}

// NamedChild returns the i-th named child (skipping anonymous children),
// or nil if i is out of range.
func (n *Node) NamedChild(i int) *Node {
	if n == nil || n.owner == nil || i < 0 {
		return nil
	}
	o := n.owner
	if s := o.synthetic; s != nil {
		count := 0
		for _, child := range s.children {
			if child == nil || !child.IsNamed() {
				continue
			}
			if count == i {
				return child
			}
			count++
		}
		return nil
	}
	if !o.isLiveCore() || n.core().H == 0 || uint64(i) >= 1<<32 {
		return nil
	}
	k, found, quirk := o.rd.NamedChildChecked(*n.core(), uint32(i))
	if !quirk {
		if !found {
			return nil
		}
		return o.intern(k, n)
	}
	// When an anonymous visible child holds named descendants, C's numbering can
	// step below it; the public API selects named direct visible children in order.
	var scratch [16]ccore.Node
	named := 0
	for _, kid := range o.rd.Children(*n.core(), scratch[:0]) {
		if o.rd.Named(kid) {
			if named == i {
				return o.intern(kid, n)
			}
			named++
		}
	}
	return nil
}

// ChildByFieldName returns the first child assigned to the given field name,
// or nil if no child has that field.
func (n *Node) ChildByFieldName(name string, lang *Language) *Node {
	if n == nil || n.owner == nil {
		return nil
	}
	fid, ok := lang.FieldByName(name)
	if !ok || fid == 0 {
		return nil
	}
	o := n.owner
	if s := o.synthetic; s != nil {
		if s.fieldLookup != nil {
			if target, present := s.fieldLookup[fid]; present {
				return target
			}
		}
		for i := 0; i < len(s.children) && i < len(s.fieldIDs); i++ {
			if s.fieldIDs[i] == fid {
				return s.children[i]
			}
		}
		return nil
	}
	if !o.isLiveCore() || n.core().H == 0 {
		return nil
	}
	path, found := o.rd.FieldPath(*n.core(), uint16(fid))
	if !found {
		return nil
	}
	cur := n
	for _, idx := range path {
		if cur = cur.Child(int(idx)); cur == nil {
			return nil
		}
	}
	return cur
}

// FieldNameForChild returns the field name assigned to the i-th child,
// or an empty string when no field is assigned.
func (n *Node) FieldNameForChild(i int, lang *Language) string {
	if n == nil || lang == nil || i < 0 || i >= n.ChildCount() {
		return ""
	}
	fid := nodeFieldIDAt(n, i)
	if fid == 0 || int(fid) >= len(lang.fieldNames()) {
		return ""
	}
	return lang.fieldNames()[fid]
}

// Children returns a slice of all children.
func (n *Node) Children() []*Node {
	if n == nil || n.owner == nil {
		return nil
	}
	o := n.owner
	if s := o.synthetic; s != nil {
		return s.children
	}
	if !o.isLiveCore() || n.core().H == 0 {
		return nil
	}
	var scratch [16]ccore.Node
	kids := o.rd.Children(*n.core(), scratch[:0])
	if len(kids) == 0 {
		return nil
	}
	return o.internChildren(kids, n)
}

// SExpr returns a tree-sitter-style S-expression for this node.
func (n *Node) SExpr(lang *Language) string {
	if n == nil || lang == nil {
		return ""
	}
	if !n.IsNamed() && !n.IsError() {
		return ""
	}
	var b strings.Builder
	b.Grow(sexprGrowHint(n.StartByte(), n.EndByte()))
	if o := n.owner; o != nil && o.synthetic == nil && o.isLiveCore() && n.core().H != 0 {
		sexprWriteCore(o, *n.core(), lang, &b)
		return b.String()
	}
	sexprWriteSynthetic(n, lang, &b)
	return b.String()
}

const sexprGrowCap = 1 << 20 // 1 MiB

func sexprGrowHint(startByte, endByte uint32) int {
	if endByte < startByte {
		return 32
	}
	span := uint64(endByte - startByte)
	hint := span*5 + 32
	if hint > sexprGrowCap {
		return sexprGrowCap
	}
	return int(hint)
}

func symbolTypeName(sym Symbol, lang *Language) string {
	if lang == nil {
		return ""
	}
	if sym == errorSymbol {
		return "ERROR"
	}
	if int(sym) < len(lang.symbolNames()) {
		return unescapePunctuationSymbolName(lang.symbolNames()[sym])
	}
	return ""
}

func sexprWriteCore(o *treeOwner, root ccore.Node, lang *Language, b *strings.Builder) {
	type frame struct {
		node  ccore.Node
		close bool
		space bool
	}
	var stackBuf [64]frame
	stack := append(stackBuf[:0], frame{node: root})
	var kidBuf [16]ccore.Node
	for len(stack) > 0 {
		last := len(stack) - 1
		f := stack[last]
		stack = stack[:last]
		if f.close {
			b.WriteByte(')')
			continue
		}
		if f.space {
			b.WriteByte(' ')
		}
		b.WriteByte('(')
		b.WriteString(symbolTypeName(Symbol(o.rd.Symbol(f.node)), lang))
		stack = append(stack, frame{close: true})
		if o.rd.ChildCount(f.node) == 0 {
			continue
		}
		kids := o.rd.Children(f.node, kidBuf[:0])
		for i := len(kids) - 1; i >= 0; i-- {
			k := kids[i]
			if !o.rd.Named(k) && Symbol(o.rd.Symbol(k)) != errorSymbol {
				continue
			}
			stack = append(stack, frame{node: k, space: true})
		}
	}
}

func sexprWriteSynthetic(n *Node, lang *Language, b *strings.Builder) {
	type frame struct {
		node  *Node
		close bool
		space bool
	}
	var stackBuf [64]frame
	stack := append(stackBuf[:0], frame{node: n})
	for len(stack) > 0 {
		last := len(stack) - 1
		f := stack[last]
		stack = stack[:last]
		if f.close {
			b.WriteByte(')')
			continue
		}
		if f.node == nil || (!f.node.IsNamed() && !f.node.IsError()) {
			continue
		}
		if f.space {
			b.WriteByte(' ')
		}
		b.WriteByte('(')
		b.WriteString(f.node.Type(lang))
		stack = append(stack, frame{close: true})
		count := f.node.ChildCount()
		for i := count - 1; i >= 0; i-- {
			child := f.node.Child(i)
			if child == nil || (!child.IsNamed() && !child.IsError()) {
				continue
			}
			stack = append(stack, frame{node: child, space: true})
		}
	}
}

// Text returns the source text covered by this node.
func (n *Node) Text(source []byte) string {
	if n == nil {
		return ""
	}
	startByte, endByte := n.StartByte(), n.EndByte()
	if endByte < startByte || uint64(endByte) > uint64(len(source)) {
		return ""
	}
	return string(source[int(startByte):int(endByte)])
}

// Type returns the node's type name from the language.
func (n *Node) Type(lang *Language) string {
	if n == nil || lang == nil {
		return ""
	}
	return symbolTypeName(n.Symbol(), lang)
}

func unescapePunctuationSymbolName(name string) string {
	if !strings.Contains(name, `\?`) {
		return name
	}
	return strings.ReplaceAll(name, `\?`, `?`)
}

func pointLessThan(a, b Point) bool {
	if a.Row != b.Row {
		return a.Row < b.Row
	}
	return a.Column < b.Column
}

func pointLessOrEqual(a, b Point) bool {
	if a.Row != b.Row {
		return a.Row < b.Row
	}
	return a.Column <= b.Column
}

func (n *Node) containsByteRange(startByte, endByte uint32) bool {
	return startByte >= n.StartByte() && endByte <= n.EndByte()
}

func (n *Node) descendantForByteRange(startByte, endByte uint32, namedOnly bool) *Node {
	if n == nil || endByte < startByte {
		return nil
	}
	if o := n.owner; o != nil && o.synthetic == nil && o.overlay == nil && o.isLiveCore() && n.core().H != 0 {
		return descendantForByteRangeCore(o, n, startByte, endByte, namedOnly)
	}
	node := n
	lastRelevant := n
	for {
		descended := false
		childCount := node.ChildCount()
		for i := 0; i < childCount; i++ {
			child := node.Child(i)
			if child == nil {
				continue
			}
			childStart := child.StartByte()
			childEnd := child.EndByte()
			if childEnd < endByte {
				continue
			}
			if childStart == childEnd {
				if childEnd < startByte {
					continue
				}
			} else if childEnd <= startByte {
				continue
			}
			if childStart > startByte {
				break
			}
			node = child
			if !namedOnly || child.IsNamed() {
				lastRelevant = child
			}
			descended = true
			break
		}
		if !descended {
			break
		}
	}
	return lastRelevant
}

func descendantForByteRangeCore(o *treeOwner, start *Node, startByte, endByte uint32, namedOnly bool) *Node {
	curVal := *start.core()
	var ordBuf [64]uint32
	path := ordBuf[:0]
	lastRelevantLen := 0
	var kidBuf [16]ccore.Node
	for {
		descended := false
		kids := o.rd.Children(curVal, kidBuf[:0])
		for i := range kids {
			k := kids[i]
			childStart, childEnd := o.valueByteRange(k)
			if childEnd < endByte {
				continue
			}
			if childStart == childEnd {
				if childEnd < startByte {
					continue
				}
			} else if childEnd <= startByte {
				continue
			}
			if childStart > startByte {
				break
			}
			path = append(path, k.Ordinal)
			curVal = k
			if !namedOnly || o.rd.Named(k) {
				lastRelevantLen = len(path)
			}
			descended = true
			break
		}
		if !descended {
			break
		}
	}
	cur := start
	for _, ord := range path[:lastRelevantLen] {
		next := cur.Child(int(ord))
		if next == nil {
			return cur
		}
		cur = next
	}
	return cur
}

func (n *Node) descendantForByteRangeContained(startByte, endByte uint32, namedOnly bool) *Node {
	if n == nil || endByte < startByte || !n.containsByteRange(startByte, endByte) {
		return nil
	}
	if o := n.owner; o != nil && o.synthetic == nil && o.overlay == nil && o.isLiveCore() && n.core().H != 0 {
		return descendantForByteRangeContainedCore(o, n, startByte, endByte, namedOnly)
	}
	var deepest *Node
	if !namedOnly || n.IsNamed() {
		deepest = n
	}
	childCount := n.ChildCount()
	for i := 0; i < childCount; i++ {
		child := n.Child(i)
		if child == nil || !child.containsByteRange(startByte, endByte) {
			continue
		}
		if d := child.descendantForByteRangeContained(startByte, endByte, namedOnly); d != nil {
			deepest = d
		}
	}
	return deepest
}

func descendantForByteRangeContainedCore(o *treeOwner, start *Node, startByte, endByte uint32, namedOnly bool) *Node {
	var bestPath []uint32
	bestValid := false
	if !namedOnly || o.rd.Named(*start.core()) {
		bestValid = true
	}
	type frame struct {
		kids []ccore.Node
		idx  int
	}
	var curPathBuf [64]uint32
	curPath := curPathBuf[:0]
	stack := make([]frame, 0, 16)
	rootKids := o.rd.Children(*start.core(), nil)
	if len(rootKids) > 0 {
		stack = append(stack, frame{kids: rootKids, idx: 0})
	}
	for len(stack) > 0 {
		top := &stack[len(stack)-1]
		if top.idx >= len(top.kids) {
			stack = stack[:len(stack)-1]
			if len(curPath) > 0 {
				curPath = curPath[:len(curPath)-1]
			}
			continue
		}
		k := top.kids[top.idx]
		top.idx++
		sb, eb := o.valueByteRange(k)
		if startByte < sb || endByte > eb {
			continue
		}
		curPath = append(curPath, k.Ordinal)
		if !namedOnly || o.rd.Named(k) {
			bestPath = append(bestPath[:0], curPath...)
			bestValid = true
		}
		if o.rd.ChildCount(k) > 0 {
			stack = append(stack, frame{kids: o.rd.Children(k, nil), idx: 0})
		} else {
			curPath = curPath[:len(curPath)-1]
		}
	}
	if !bestValid {
		return nil
	}
	cur := start
	for _, ord := range bestPath {
		next := cur.Child(int(ord))
		if next == nil {
			return cur
		}
		cur = next
	}
	return cur
}

func (n *Node) descendantForPointRange(startPoint, endPoint Point, namedOnly bool) *Node {
	if n == nil || pointLessThan(endPoint, startPoint) {
		return nil
	}
	if o := n.owner; o != nil && o.synthetic == nil && o.overlay == nil && o.isLiveCore() && n.core().H != 0 {
		return descendantForPointRangeCore(o, n, startPoint, endPoint, namedOnly)
	}
	node := n
	lastRelevant := n
	for {
		descended := false
		childCount := node.ChildCount()
		for i := 0; i < childCount; i++ {
			child := node.Child(i)
			if child == nil {
				continue
			}
			childStart := child.StartPoint()
			childEnd := child.EndPoint()
			if pointLessThan(childEnd, endPoint) {
				continue
			}
			if childStart == childEnd {
				if pointLessThan(childEnd, startPoint) {
					continue
				}
			} else if pointLessOrEqual(childEnd, startPoint) {
				continue
			}
			if pointGreaterThan(childStart, startPoint) {
				break
			}
			node = child
			if !namedOnly || child.IsNamed() {
				lastRelevant = child
			}
			descended = true
			break
		}
		if !descended {
			break
		}
	}
	return lastRelevant
}

func descendantForPointRangeCore(o *treeOwner, start *Node, startPoint, endPoint Point, namedOnly bool) *Node {
	curVal := *start.core()
	var ordBuf [64]uint32
	path := ordBuf[:0]
	lastRelevantLen := 0
	var kidBuf [16]ccore.Node
	for {
		descended := false
		kids := o.rd.Children(curVal, kidBuf[:0])
		for i := range kids {
			k := kids[i]
			childStart := o.valueStartPoint(k)
			childEnd := o.valueEndPoint(k)
			if pointLessThan(childEnd, endPoint) {
				continue
			}
			if childStart == childEnd {
				if pointLessThan(childEnd, startPoint) {
					continue
				}
			} else if pointLessOrEqual(childEnd, startPoint) {
				continue
			}
			if pointGreaterThan(childStart, startPoint) {
				break
			}
			path = append(path, k.Ordinal)
			curVal = k
			if !namedOnly || o.rd.Named(k) {
				lastRelevantLen = len(path)
			}
			descended = true
			break
		}
		if !descended {
			break
		}
	}
	cur := start
	for _, ord := range path[:lastRelevantLen] {
		next := cur.Child(int(ord))
		if next == nil {
			return cur
		}
		cur = next
	}
	return cur
}

// DescendantForByteRange returns the smallest descendant covering [startByte, endByte].
func (n *Node) DescendantForByteRange(startByte, endByte uint32) *Node {
	return n.descendantForByteRange(startByte, endByte, false)
}

// NodeAtByte returns the smallest descendant that contains byteOffset.
func (n *Node) NodeAtByte(byteOffset uint32) *Node {
	if n == nil {
		return nil
	}
	sb, eb := n.StartByte(), n.EndByte()
	if byteOffset < sb || byteOffset > eb {
		return nil
	}
	endByte := byteOffset
	if byteOffset < eb {
		endByte = byteOffset + 1
	}
	return n.descendantForByteRangeContained(byteOffset, endByte, false)
}

// NamedDescendantForByteRange returns the smallest named descendant covering [startByte, endByte].
func (n *Node) NamedDescendantForByteRange(startByte, endByte uint32) *Node {
	return n.descendantForByteRange(startByte, endByte, true)
}

// NamedNodeAtByte returns the smallest named descendant that contains byteOffset.
func (n *Node) NamedNodeAtByte(byteOffset uint32) *Node {
	if n == nil {
		return nil
	}
	sb, eb := n.StartByte(), n.EndByte()
	if byteOffset < sb || byteOffset > eb {
		return nil
	}
	endByte := byteOffset
	if byteOffset < eb {
		endByte = byteOffset + 1
	}
	return n.descendantForByteRangeContained(byteOffset, endByte, true)
}

// DescendantForPointRange returns the smallest descendant covering [startPoint, endPoint].
func (n *Node) DescendantForPointRange(startPoint, endPoint Point) *Node {
	return n.descendantForPointRange(startPoint, endPoint, false)
}

// NamedDescendantForPointRange returns the smallest named descendant covering [startPoint, endPoint].
func (n *Node) NamedDescendantForPointRange(startPoint, endPoint Point) *Node {
	return n.descendantForPointRange(startPoint, endPoint, true)
}

func newSyntheticLeafNode(sym Symbol, named bool, startByte, endByte uint32, startPoint, endPoint Point) *Node {
	s := &syntheticNode{
		symbol:     sym,
		startByte:  startByte,
		endByte:    endByte,
		startPoint: startPoint,
		endPoint:   endPoint,
		childIndex: -1,
	}
	if named {
		s.flags |= nodeFlagNamed
	}
	if sym == errorSymbol {
		s.flags |= nodeFlagHasError
	}
	return &Node{owner: newSyntheticOwner(s)}
}

func newSyntheticParentNode(sym Symbol, named bool, children []*Node, fieldIDs []FieldID, productionID uint16) *Node {
	if len(children) > 0 {
		hasNil := false
		for _, c := range children {
			if c == nil {
				hasNil = true
				break
			}
		}
		if hasNil {
			filtered := make([]*Node, 0, len(children))
			var filteredFields []FieldID
			if len(fieldIDs) > 0 {
				filteredFields = make([]FieldID, 0, len(fieldIDs))
			}
			for i, c := range children {
				if c == nil {
					continue
				}
				filtered = append(filtered, c)
				if i < len(fieldIDs) {
					filteredFields = append(filteredFields, fieldIDs[i])
				}
			}
			children = filtered
			fieldIDs = filteredFields
		}
	}
	s := &syntheticNode{
		symbol:       sym,
		productionID: productionID,
		children:     children,
		fieldIDs:     fieldIDs,
		childIndex:   -1,
	}
	if named {
		s.flags |= nodeFlagNamed
	}
	if sym == errorSymbol {
		s.flags |= nodeFlagHasError
	}
	n := &Node{owner: newSyntheticOwner(s)}
	if len(children) > 0 {
		s.startByte = children[0].StartByte()
		s.startPoint = children[0].StartPoint()
		s.endByte = children[len(children)-1].EndByte()
		s.endPoint = children[len(children)-1].EndPoint()
		for i, c := range children {
			c.parent = n
			c.ord = uint32(i)
			if c.owner != nil && c.owner.synthetic != nil {
				c.owner.synthetic.childIndex = int32(i)
			}
			if c.HasError() || c.IsError() {
				s.flags |= nodeFlagHasError
			}
			if cs := c.StartByte(); cs < s.startByte {
				s.startByte = cs
				s.startPoint = c.StartPoint()
			}
			if ce := c.EndByte(); ce > s.endByte {
				s.endByte = ce
				s.endPoint = c.EndPoint()
			}
		}
	}
	return n
}

// Tree holds a complete syntax tree along with its source text and language.
// Tree is safe for concurrent reads after construction. Edit and Release are
// not safe for concurrent use.
type Tree struct {
	root           *Node
	owner          *treeOwner
	language       *Language
	parseRuntime   *ParseRuntime
	utf16Map       *utf16SourceMap
	source         []byte
	edits          []InputEdit
	includedRanges []Range
	// extraHandles counts logical handles from unchanged incremental
	// results sharing this tree; accessed atomically (see
	// retainUnchangedIncrementalResult). Saturation is 65535.
	extraHandles   uint32
	sourceEncoding InputEncoding
	released       bool
}

const maxRetainedTreeEditCap = 8
const maxTreeExtraHandles = 65535

func markPublishedRootError(root *Node) {
	if root == nil || !root.IsError() {
		return
	}
	if o := root.owner; o != nil {
		if o.synthetic != nil {
			if o.synthetic.flags&nodeFlagHasError == 0 {
				o.synthetic.flags |= nodeFlagHasError
			}
		} else if root == o.root && !o.rootForceHasError.Load() && (!o.isLiveCore() || !o.rd.HasError(*root.core())) {
			o.rootForceHasError.Store(true)
		}
	}
}

// NewTree creates a new Tree.
//
// Deprecated: NewTree wraps a hand-built pointer tree. Parse source with a Parser to get a Tree instead.
func NewTree(root *Node, source []byte, lang *Language) *Tree {
	markPublishedRootError(root)
	return &Tree{
		root:           root,
		source:         source,
		sourceEncoding: InputEncodingUTF8,
		language:       lang,
		parseRuntime:   acquireParseRuntime(),
	}
}

func reusableTreeEditScratch(edits []InputEdit) []InputEdit {
	if cap(edits) == 0 || cap(edits) > maxRetainedTreeEditCap {
		return nil
	}
	return edits[:0]
}

// Release releases core storage owned by this tree.
// After Release, the tree should be treated as invalid and not reused.
func (t *Tree) Release() {
	if t == nil || t.released {
		return
	}
	// Drop one logical handle at a time without racing concurrent
	// retains; a saturated count is never decremented.
	for {
		handles := atomic.LoadUint32(&t.extraHandles)
		if handles == 0 {
			break
		}
		if handles >= maxTreeExtraHandles {
			return
		}
		if atomic.CompareAndSwapUint32(&t.extraHandles, handles, handles-1) {
			return
		}
	}
	t.released = true
	edits := reusableTreeEditScratch(t.edits)
	if t.owner != nil {
		t.owner.release()
		t.owner = nil
	}
	t.root = nil
	t.source = nil
	t.sourceEncoding = InputEncodingUTF8
	// Drop only this tree's pointer: the map's current-document state
	// belongs to other trees sharing the map and must not be cleared.
	t.utf16Map = nil
	t.language = nil
	t.edits = edits
	if rt := t.parseRuntime; rt != nil {
		t.parseRuntime = nil
		releaseParseRuntime(rt)
	}
	t.includedRanges = nil
}

func (t *Tree) retainUnchangedIncrementalResult() *Tree {
	if t == nil {
		return t
	}
	// Concurrent unchanged results retain the same tree; CAS so no
	// increment is lost, stopping at saturation. Release is not called
	// concurrently with retain (see the Tree contract).
	for !t.released {
		handles := atomic.LoadUint32(&t.extraHandles)
		if handles >= maxTreeExtraHandles {
			break
		}
		if atomic.CompareAndSwapUint32(&t.extraHandles, handles, handles+1) {
			break
		}
	}
	return t
}

// RootNode returns the tree's root node. Returns nil for a nil tree.
func (t *Tree) RootNode() *Node {
	if t == nil {
		return nil
	}
	return t.root
}

// RootNodeWithOffset returns a copy of the root node with all spans shifted by
// the provided byte and point offsets.
func (t *Tree) RootNodeWithOffset(offsetBytes uint32, offsetExtent Point) *Node {
	if t == nil || t.root == nil {
		return nil
	}
	if offsetBytes == 0 && offsetExtent == (Point{}) {
		return t.root
	}
	return cloneNodeWithOffset(t.root, offsetBytes, offsetExtent)
}

func cloneNodeWithOffset(root *Node, offsetBytes uint32, offsetExtent Point) *Node {
	if root == nil {
		return nil
	}
	o := root.owner
	if o != nil && o.synthetic == nil {
		if !o.isLiveCore() || root.core().H == 0 {
			return nil
		}
		if o.overlay != nil && root != o.root {
			// Borrowed subtree from an overlay-edited tree: snapshot effective
			// spans before applying the offset so ancestor column-dependent
			// changes remain exact.
			return cloneSyntheticSubtree(snapshotNodeToSynthetic(root), &treeOffset{byteDelta: offsetBytes, point: offsetExtent})
		}
		cpCT := o.ct.Copy()
		if cpCT == nil {
			return nil
		}
		rd := ccore.NewNodeReader(cpCT.Reader(), o.rd.T)
		subtreeRooted := o.subtreeRooted || root != o.root
		newOwner := &treeOwner{
			ct:            cpCT,
			rd:            rd,
			tables:        o.tables,
			binding:       o.binding,
			lang:          o.lang,
			curLen:        o.curLen,
			budget:        o.budget,
			subtreeRooted: subtreeRooted,
			broken:        true,
		}
		if root == o.root && o.rootForceHasError.Load() {
			newOwner.rootForceHasError.Store(true)
		}
		rootVal := *root.core()
		if !subtreeRooted {
			rootVal = rd.RootNode(cpCT.Root())
		} else {
			rootVal.Ordinal = 0
		}
		newRoot := &Node{
			owner: newOwner,
			val:   rootVal,
		}
		newOwner.root = newRoot
		newOwner.made.Store(1)
		if o.overlay != nil {
			// Preserve existing pre-overlay offset and replay all overlay ops, then
			// append the new offset op so arbitrary edit/offset sequences stay exact.
			newOwner.offset = o.offset
			o.overlay.mu.RLock()
			ops := append([]overlayOp(nil), o.overlay.ops...)
			o.overlay.mu.RUnlock()
			ov := newOwner.ensureOverlay()
			ov.hasOffset = true
			ov.ops = make([]overlayOp, 0, len(ops)+1)
			for _, op := range ops {
				ov.ops = append(ov.ops, op)
				applyOverlayOpToRoot(ov.root, op, ov.extendAtEndBoundary)
			}
			offOp := overlayOp{isOffset: true, offsetBytes: offsetBytes, offsetPoint: offsetExtent}
			ov.ops = append(ov.ops, offOp)
			applyOverlayOpToRoot(ov.root, offOp, ov.extendAtEndBoundary)
		} else {
			newOwner.offset = &treeOffset{
				byteDelta: offsetBytes,
				point:     offsetExtent,
				prev:      o.offset,
			}
		}
		markPublishedRootError(newRoot)
		ccoreViewConversions[ccoreViewConvOffsetRoot].Add(1)
		return newRoot
	}
	return cloneSyntheticSubtree(root, &treeOffset{byteDelta: offsetBytes, point: offsetExtent})
}

func cloneSyntheticSubtree(root *Node, off *treeOffset) *Node {
	if root == nil {
		return nil
	}
	var oldToNew map[*Node]*Node
	type lookupPair struct {
		src map[FieldID]*Node
		dst *syntheticNode
	}
	var pendingLookups []lookupPair
	cloneOne := func(src *Node) *Node {
		s := &syntheticNode{childIndex: -1}
		if src.owner != nil && src.owner.synthetic != nil {
			*s = *src.owner.synthetic
			s.children = nil
			s.fieldLookup = nil
			if len(src.owner.synthetic.fieldIDs) > 0 {
				s.fieldIDs = append([]FieldID(nil), src.owner.synthetic.fieldIDs...)
			}
			if len(src.owner.synthetic.cursorFields) > 0 {
				s.cursorFields = append([]FieldID(nil), src.owner.synthetic.cursorFields...)
			}
			if len(src.owner.synthetic.queryStops) > 0 {
				s.queryStops = append([]uint32(nil), src.owner.synthetic.queryStops...)
			}
			if len(src.owner.synthetic.fieldLookup) > 0 {
				pendingLookups = append(pendingLookups, lookupPair{src: src.owner.synthetic.fieldLookup, dst: s})
			}
			s.childIndex = -1
		}
		if off != nil {
			s.startByte = off.applyByte(s.startByte)
			s.endByte = off.applyByte(s.endByte)
			s.startPoint = off.applyPoint(s.startPoint)
			s.endPoint = off.applyPoint(s.endPoint)
			s.flags |= nodeFlagHasOffset
		}
		nw := &Node{owner: newSyntheticOwner(s)}
		if len(pendingLookups) > 0 || (src.owner != nil && src.owner.synthetic != nil && len(src.owner.synthetic.fieldLookup) > 0) {
			if oldToNew == nil {
				oldToNew = make(map[*Node]*Node, 16)
			}
			oldToNew[src] = nw
		}
		return nw
	}
	type pair struct{ old, nw *Node }
	newRoot := cloneOne(root)
	stack := []pair{{old: root, nw: newRoot}}
	for len(stack) > 0 {
		last := len(stack) - 1
		p := stack[last]
		stack = stack[:last]
		if oldToNew != nil {
			oldToNew[p.old] = p.nw
		}
		var oldKids []*Node
		if p.old.owner != nil && p.old.owner.synthetic != nil {
			oldKids = p.old.owner.synthetic.children
		}
		if len(oldKids) == 0 {
			continue
		}
		kids := make([]*Node, len(oldKids))
		p.nw.owner.synthetic.children = kids
		for i, oc := range oldKids {
			if oc == nil {
				continue
			}
			nc := cloneOne(oc)
			nc.parent = p.nw
			nc.ord = uint32(i)
			nc.owner.synthetic.childIndex = int32(i)
			kids[i] = nc
			stack = append(stack, pair{old: oc, nw: nc})
		}
	}
	if len(pendingLookups) > 0 {
		// Ensure every node is mapped even if pendingLookups became non-empty mid-walk.
		if len(oldToNew) == 0 {
			oldToNew = make(map[*Node]*Node, 16)
		}
		if _, ok := oldToNew[root]; !ok {
			remapStack := []pair{{old: root, nw: newRoot}}
			for len(remapStack) > 0 {
				last := len(remapStack) - 1
				p := remapStack[last]
				remapStack = remapStack[:last]
				oldToNew[p.old] = p.nw
				if p.old.owner != nil && p.old.owner.synthetic != nil && p.nw.owner != nil && p.nw.owner.synthetic != nil {
					okids := p.old.owner.synthetic.children
					nkids := p.nw.owner.synthetic.children
					for i := 0; i < len(okids) && i < len(nkids); i++ {
						if okids[i] != nil && nkids[i] != nil {
							remapStack = append(remapStack, pair{old: okids[i], nw: nkids[i]})
						}
					}
				}
			}
		}
		for _, lp := range pendingLookups {
			m := make(map[FieldID]*Node, len(lp.src))
			for fid, target := range lp.src {
				if target == nil {
					m[fid] = nil
				} else if mapped, ok := oldToNew[target]; ok {
					m[fid] = mapped
				}
			}
			lp.dst.fieldLookup = m
		}
	}
	return newRoot
}

// Source returns the original source text. Returns nil for a nil tree.
func (t *Tree) Source() []byte {
	if t == nil {
		return nil
	}
	return t.source
}

// SourceEncoding returns the encoding used by the caller that produced this tree.
func (t *Tree) SourceEncoding() InputEncoding {
	if t == nil {
		return InputEncodingUTF8
	}
	return t.sourceEncoding
}

// SourceUTF16 returns the original UTF-16 source for trees produced by ParseUTF16.
func (t *Tree) SourceUTF16() []uint16 {
	if t == nil || t.sourceEncoding != InputEncodingUTF16 || t.utf16Map == nil {
		return nil
	}
	return t.utf16Map.source
}

// UTF16OffsetForByte converts a parser UTF-8 byte offset to a UTF-16 code-unit offset.
func (t *Tree) UTF16OffsetForByte(offset uint32) (uint32, bool) {
	sourceMap := t.utf16CurrentMap()
	if sourceMap == nil {
		return 0, false
	}
	return sourceMap.byteToUTF16Unit(offset)
}

// UTF8ByteForUTF16Offset converts a UTF-16 code-unit offset to a UTF-8 byte offset.
func (t *Tree) UTF8ByteForUTF16Offset(offset uint32) (uint32, bool) {
	sourceMap := t.utf16CurrentMap()
	if sourceMap == nil {
		return 0, false
	}
	return sourceMap.utf16UnitToByte(offset)
}

// UTF16PointForByte converts a parser UTF-8 byte offset to a UTF-16 point.
func (t *Tree) UTF16PointForByte(offset uint32) (Point, bool) {
	sourceMap := t.utf16CurrentMap()
	if sourceMap == nil {
		return Point{}, false
	}
	return sourceMap.pointForByte(offset)
}

// UTF16RangeForNode returns a node range in UTF-16 code-unit coordinates.
func (t *Tree) UTF16RangeForNode(n *Node) (UTF16Range, bool) {
	sourceMap := t.utf16CurrentMap()
	if sourceMap == nil {
		return UTF16Range{}, false
	}
	return sourceMap.rangeForNode(n)
}

// UTF16RangeForByteRange converts a canonical UTF-8 byte range into UTF-16 code-unit coordinates.
func (t *Tree) UTF16RangeForByteRange(startByte, endByte uint32) (UTF16Range, bool) {
	sourceMap := t.utf16CurrentMap()
	if sourceMap == nil {
		return UTF16Range{}, false
	}
	return sourceMap.rangeForByteRange(startByte, endByte)
}

// UTF16RangeForRange converts a canonical UTF-8 Range into UTF-16 code-unit coordinates.
func (t *Tree) UTF16RangeForRange(r Range) (UTF16Range, bool) {
	return t.UTF16RangeForByteRange(r.StartByte, r.EndByte)
}

func (t *Tree) descendantForUTF16Range(startCodeUnit, endCodeUnit uint32, namedOnly bool) *Node {
	if t == nil || t.root == nil || endCodeUnit < startCodeUnit {
		return nil
	}
	sourceMap := t.utf16CurrentMap()
	if sourceMap == nil {
		return nil
	}
	startByte, ok := sourceMap.utf16UnitToByte(startCodeUnit)
	if !ok {
		return nil
	}
	endByte, ok := sourceMap.utf16UnitToByte(endCodeUnit)
	if !ok {
		return nil
	}
	return t.root.descendantForByteRange(startByte, endByte, namedOnly)
}

// DescendantForUTF16Range returns the smallest descendant covering the UTF-16 range.
func (t *Tree) DescendantForUTF16Range(startCodeUnit, endCodeUnit uint32) *Node {
	return t.descendantForUTF16Range(startCodeUnit, endCodeUnit, false)
}

// NamedDescendantForUTF16Range returns the smallest named descendant covering the UTF-16 range.
func (t *Tree) NamedDescendantForUTF16Range(startCodeUnit, endCodeUnit uint32) *Node {
	return t.descendantForUTF16Range(startCodeUnit, endCodeUnit, true)
}

// UTF16SourceForNode returns the original UTF-16 code units covered by n.
// It slices only a flat source stored on the current-document map: a
// layered map published by EditUTF16 retains no flat source (only its
// base and inserted segment), so it fails closed instead of slicing
// the pre-edit source with post-edit coordinates.
func (t *Tree) UTF16SourceForNode(n *Node) ([]uint16, bool) {
	sourceMap := t.utf16CurrentMap()
	if sourceMap == nil || t.sourceEncoding != InputEncodingUTF16 || sourceMap.isLayered() {
		return nil, false
	}
	rng, ok := sourceMap.rangeForNode(n)
	if !ok || rng.EndCodeUnit < rng.StartCodeUnit {
		return nil, false
	}
	source := sourceMap.source
	if uint64(rng.EndCodeUnit) > uint64(len(source)) {
		return nil, false
	}
	return source[int(rng.StartCodeUnit):int(rng.EndCodeUnit)], true
}

// Language returns the language used to parse this tree.
func (t *Tree) Language() *Language {
	if t == nil {
		return nil
	}
	return t.language
}

// WriteDOT writes a DOT graph representation of this tree to w.
func (t *Tree) WriteDOT(w io.Writer, lang *Language) error {
	if w == nil {
		return fmt.Errorf("tree: nil writer")
	}
	if t == nil || t.root == nil {
		_, err := io.WriteString(w, "digraph gotreesitter {\n}\n")
		return err
	}

	type dotItem struct {
		node *Node
		id   int
	}

	if _, err := io.WriteString(w, "digraph gotreesitter {\n"); err != nil {
		return err
	}

	nextID := 1
	stack := []dotItem{{node: t.root, id: 0}}
	for len(stack) > 0 {
		last := len(stack) - 1
		item := stack[last]
		stack = stack[:last]
		n := item.node
		if n == nil {
			continue
		}

		label := fmt.Sprintf("%s [%d,%d)", n.Type(lang), n.StartByte(), n.EndByte())
		if _, err := fmt.Fprintf(w, "  n%d [label=%q];\n", item.id, label); err != nil {
			return err
		}

		childCount := n.ChildCount()
		for i := 0; i < childCount; i++ {
			child := n.Child(i)
			if child == nil {
				continue
			}
			childID := nextID
			nextID++
			if _, err := fmt.Fprintf(w, "  n%d -> n%d;\n", item.id, childID); err != nil {
				return err
			}
			stack = append(stack, dotItem{node: child, id: childID})
		}
	}

	_, err := io.WriteString(w, "}\n")
	return err
}

// DOT returns a DOT graph representation of this tree.
func (t *Tree) DOT(lang *Language) string {
	var b strings.Builder
	_ = t.WriteDOT(&b, lang)
	return b.String()
}

// Copy returns an independent copy of this tree.
func (t *Tree) Copy() *Tree {
	if t == nil {
		return nil
	}
	var out *Tree
	if t.owner != nil && t.owner.synthetic == nil {
		out = t.owner.copyForTree(t)
	} else if t.root != nil && t.root.owner != nil && t.root.owner.synthetic == nil {
		// Borrowed wrapper created via NewTree(parsedNode, source, lang).
		// Copy from the root's core owner so the copy is independent and owns its cell.
		out = t.root.owner.copyForBorrowedTree(t)
	} else {
		out = &Tree{
			source:         t.source,
			sourceEncoding: t.sourceEncoding,
			utf16Map:       t.utf16Map,
			language:       t.language,
			parseRuntime:   acquireParseRuntime(),
		}
		*out.parseRuntime = *t.rawParseRuntime()
		out.setIncludedRanges(t.includedRanges)
		if len(t.edits) > 0 {
			out.edits = make([]InputEdit, len(t.edits))
			copy(out.edits, t.edits)
		}
		if t.root != nil {
			out.root = cloneSyntheticSubtree(t.root, nil)
		}
	}
	if out != nil && t.utf16Map != nil {
		// Give the copy its own UTF-16 holder through every copy route
		// (core, borrowed and synthetic) at this common exit: the shallow
		// clone snapshots current/currentStale while sharing the read-only
		// coordinate slices, so later edits on either tree stay independent.
		holder := *t.utf16Map
		holder.currentPrivate = true
		out.utf16Map = &holder
	}
	return out
}

// ParseStopReason reports why parsing terminated.
func (t *Tree) ParseStopReason() ParseStopReason {
	if t == nil {
		return ParseStopNone
	}
	return t.rawParseStopReason()
}

// RetryStopReason reports whether a timeout or cancellation cut retry work short.
func (t *Tree) RetryStopReason() ParseStopReason {
	if t == nil || t.parseRuntime == nil || t.parseRuntime.RetryStopReason == "" {
		return ParseStopNone
	}
	return t.parseRuntime.RetryStopReason
}

// NodeAtByte returns the smallest root descendant that contains byteOffset.
func (t *Tree) NodeAtByte(byteOffset uint32) *Node {
	if t == nil {
		return nil
	}
	return t.RootNode().NodeAtByte(byteOffset)
}

// NamedNodeAtByte returns the smallest named root descendant that contains byteOffset.
func (t *Tree) NamedNodeAtByte(byteOffset uint32) *Node {
	if t == nil {
		return nil
	}
	return t.RootNode().NamedNodeAtByte(byteOffset)
}

// ParseStoppedEarly reports whether parsing hit an early-stop condition.
func (t *Tree) ParseStoppedEarly() bool {
	if t == nil {
		return false
	}
	return t.rawParseStoppedEarly()
}

func (t *Tree) rawParseStopReason() ParseStopReason {
	if t == nil || t.parseRuntime == nil || t.parseRuntime.StopReason == "" {
		return ParseStopNone
	}
	return t.parseRuntime.StopReason
}

func (t *Tree) rawParseStoppedEarly() bool {
	switch t.rawParseStopReason() {
	case ParseStopAcceptedPrefix, ParseStopIterationLimit, ParseStopStackDepthLimit, ParseStopNodeLimit, ParseStopMemoryBudget, ParseStopReuseBudget, ParseStopTokenSourceEOF, ParseStopTimeout, ParseStopCancelled, ParseStopInvariantViolation:
		return true
	default:
		return false
	}
}

// ParseRuntime returns parser-loop diagnostics captured when this tree was built.
func (t *Tree) ParseRuntime() ParseRuntime {
	if t == nil {
		return ParseRuntime{StopReason: ParseStopNone, RetryStopReason: ParseStopNone}
	}
	out := *t.rawParseRuntime()
	if out.StopReason == "" {
		out.StopReason = ParseStopNone
	}
	if out.RetryStopReason == "" {
		out.RetryStopReason = ParseStopNone
	}
	return out
}

func (t *Tree) rawParseRuntime() *ParseRuntime {
	if t == nil {
		return nil
	}
	if t.parseRuntime == nil {
		return &parseRuntimeNone
	}
	return t.parseRuntime
}

func (t *Tree) ensureParseRuntime() *ParseRuntime {
	if t == nil {
		return nil
	}
	if t.parseRuntime == nil {
		t.parseRuntime = acquireParseRuntime()
	}
	return t.parseRuntime
}

func (t *Tree) setParseRuntime(rt ParseRuntime) {
	if t == nil {
		return
	}
	if rt.StopReason == "" {
		rt.StopReason = ParseStopNone
	}
	*t.ensureParseRuntime() = rt
}

func (t *Tree) setIncludedRanges(ranges []Range) {
	if t == nil {
		return
	}
	if len(ranges) == 0 {
		t.includedRanges = nil
		return
	}
	t.includedRanges = append(t.includedRanges[:0], ranges...)
}

func (t *Tree) setParseStopReason(reason ParseStopReason) {
	if t == nil || reason == "" {
		return
	}
	rt := *t.rawParseRuntime()
	rt.StopReason = reason
	t.setParseRuntime(rt)
}

// InputEdit describes a single edit to the source text.
type InputEdit struct {
	StartByte   uint32
	OldEndByte  uint32
	NewEndByte  uint32
	StartPoint  Point
	OldEndPoint Point
	NewEndPoint Point
}

// utf16CurrentMap returns the map for the current document, or nil when the tree has none or it is stale.
func (t *Tree) utf16CurrentMap() *utf16SourceMap {
	if t == nil || t.utf16Map == nil || t.utf16Map.currentStale {
		return nil
	}
	return t.utf16EditSourceMap()
}

// utf16EditSourceMap returns the map for the current (post-edit)
// document: the map published by the latest EditUTF16, or the
// original-source map before any such edit.
func (t *Tree) utf16EditSourceMap() *utf16SourceMap {
	if t == nil || t.utf16Map == nil {
		return nil
	}
	if t.utf16Map.current != nil {
		return t.utf16Map.current
	}
	return t.utf16Map
}

// privatizeUTF16Map clones the holder before a mutation when other
// trees may share this tree's map, so updating current/currentStale
// affects only this tree.
func (t *Tree) privatizeUTF16Map() {
	if t == nil || t.utf16Map == nil || t.utf16Map.currentPrivate {
		return
	}
	holder := *t.utf16Map
	holder.currentPrivate = true
	t.utf16Map = &holder
}

// InputEditForUTF16 converts a UTF-16 code-unit edit into the parser's internal
// UTF-8 byte-coordinate edit.
func (t *Tree) InputEditForUTF16(edit UTF16Edit, newSource []uint16) (InputEdit, bool) {
	if t == nil || t.utf16Map == nil || t.utf16Map.currentStale {
		return InputEdit{}, false
	}
	if edit.OldEndCodeUnit < edit.StartCodeUnit || edit.NewEndCodeUnit < edit.StartCodeUnit {
		return InputEdit{}, false
	}
	if !utf16Boundary(newSource, edit.StartCodeUnit) || !utf16Boundary(newSource, edit.NewEndCodeUnit) {
		return InputEdit{}, false
	}
	sourceMap := t.utf16EditSourceMap()
	startByte, ok := sourceMap.utf16UnitToByte(edit.StartCodeUnit)
	if !ok {
		return InputEdit{}, false
	}
	oldEndByte, ok := sourceMap.utf16UnitToByte(edit.OldEndCodeUnit)
	if !ok {
		return InputEdit{}, false
	}
	replacementByteLen, replacementPoint, ok := measureUTF16AsUTF8(newSource[edit.StartCodeUnit:edit.NewEndCodeUnit])
	if !ok {
		return InputEdit{}, false
	}
	if uint64(startByte)+uint64(replacementByteLen) > math.MaxUint32 {
		return InputEdit{}, false
	}
	newEndByte := startByte + replacementByteLen
	startPoint, ok := sourceMap.pointForUTF8Byte(startByte)
	if !ok {
		return InputEdit{}, false
	}
	oldEndPoint, ok := sourceMap.pointForUTF8Byte(oldEndByte)
	if !ok {
		return InputEdit{}, false
	}
	newEndPoint, ok := addPointDeltaChecked(startPoint, replacementPoint)
	if !ok {
		return InputEdit{}, false
	}
	return InputEdit{
		StartByte:   startByte,
		OldEndByte:  oldEndByte,
		NewEndByte:  newEndByte,
		StartPoint:  startPoint,
		OldEndPoint: oldEndPoint,
		NewEndPoint: newEndPoint,
	}, true
}

// EditUTF16 records a UTF-16 code-unit edit on a UTF-16 tree.
func (t *Tree) EditUTF16(edit UTF16Edit, newSource []uint16) bool {
	inputEdit, ok := t.InputEditForUTF16(edit, newSource)
	if !ok {
		return false
	}
	// Bound recursion through earlier edits. A flat map retains its
	// source, so give it an owned snapshot of the caller's buffer.
	base := t.utf16EditSourceMap()
	var nextMap *utf16SourceMap
	var err error
	if base.depth >= maxUTF16MapDepth {
		_, nextMap, err = encodeUTF16ToUTF8WithMapChecked(append([]uint16(nil), newSource...))
	} else {
		nextMap, err = layeredUTF16SourceMap(base, edit, inputEdit, newSource[edit.StartCodeUnit:edit.NewEndCodeUnit])
	}
	if err != nil {
		return false
	}
	t.Edit(inputEdit)
	// Edit marks the UTF-16 map stale; publish the map for newSource
	// only after the edit is recorded, so a failed conversion above
	// leaves every tree field and edit record unchanged.
	t.utf16Map.current = nextMap
	t.utf16Map.currentStale = false
	return true
}

// Edit adjusts this node's byte/point span for a source edit.
// Unlike Tree.Edit, Node.Edit ignores trivial no-op edits and does not append
// to Tree.Edits(), while dropping core incremental reuse on core-backed trees.
func (n *Node) Edit(edit InputEdit) {
	if n == nil || inputEditIsNoop(edit) {
		return
	}
	if n.owner == nil {
		n.owner = newSyntheticOwner(&syntheticNode{childIndex: -1})
	}
	o := n.owner
	if o.synthetic == nil {
		if !o.isLiveCore() {
			return
		}
		if o.overlay == nil {
			ccoreViewConversions[ccoreViewConvNodeEdit].Add(1)
		}
		o.broken = true
		o.applyOverlayNodeEdit(edit)
		return
	}
	if root := nodeEditRoot(n); root != nil {
		editSyntheticNode(root, edit)
	}
}

func inputEditIsNoop(edit InputEdit) bool {
	return edit.StartByte == edit.OldEndByte &&
		edit.OldEndByte == edit.NewEndByte &&
		edit.StartPoint == edit.OldEndPoint &&
		edit.OldEndPoint == edit.NewEndPoint
}

func subtractPointDelta(a, b Point) Point {
	if a.Row > b.Row {
		return Point{Row: a.Row - b.Row, Column: a.Column}
	}
	column := uint32(0)
	if a.Column >= b.Column {
		column = a.Column - b.Column
	}
	return Point{Column: column}
}

func (t *Tree) editIncludedRanges(edit InputEdit) {
	if t == nil {
		return
	}
	for i := range t.includedRanges {
		range_ := &t.includedRanges[i]
		if range_.EndByte >= edit.OldEndByte {
			if range_.EndByte != ^uint32(0) {
				range_.EndByte = edit.NewEndByte + (range_.EndByte - edit.OldEndByte)
				range_.EndPoint = addPointDelta(edit.NewEndPoint,
					subtractPointDelta(range_.EndPoint, edit.OldEndPoint))
				if range_.EndByte < edit.NewEndByte {
					range_.EndByte = ^uint32(0)
					range_.EndPoint = Point{Row: ^uint32(0), Column: ^uint32(0)}
				}
			}
		} else if range_.EndByte > edit.StartByte {
			range_.EndByte = edit.StartByte
			range_.EndPoint = edit.StartPoint
		}
		if range_.StartByte >= edit.OldEndByte {
			range_.StartByte = edit.NewEndByte + (range_.StartByte - edit.OldEndByte)
			range_.StartPoint = addPointDelta(edit.NewEndPoint,
				subtractPointDelta(range_.StartPoint, edit.OldEndPoint))
			if range_.StartByte < edit.NewEndByte {
				range_.StartByte = ^uint32(0)
				range_.StartPoint = Point{Row: ^uint32(0), Column: ^uint32(0)}
			}
		} else if range_.StartByte > edit.StartByte {
			range_.StartByte = edit.StartByte
			range_.StartPoint = edit.StartPoint
		}
	}
}

func inputEditIsSingleByteReplacement(edit InputEdit) bool {
	return edit.NewEndByte == edit.OldEndByte &&
		edit.OldEndByte > edit.StartByte &&
		edit.OldEndByte-edit.StartByte == 1 &&
		edit.NewEndPoint == edit.OldEndPoint
}

// Edit records an edit on this tree. Call this before ParseIncremental to
// inform the parser which regions changed.
func (t *Tree) Edit(edit InputEdit) {
	if t == nil {
		return
	}
	if t.utf16Map != nil {
		// A raw byte edit is not reflected in the UTF-16 coordinate
		// map; reject later UTF-16 conversions until EditUTF16 (which
		// publishes a fresh map after calling Edit) or a new parse
		// supplies current coordinates.
		t.privatizeUTF16Map()
		t.utf16Map.currentStale = true
		t.utf16Map.current = nil
	}
	if o := t.owner; o != nil && o.synthetic == nil {
		if o.isLiveCore() {
			if o.overlay == nil && !o.broken && o.offset == nil {
				onlyRoot := o.onlyRoot()
				if (onlyRoot || !ccoreTestSparseOff.Load()) && t.ccoreEdit(edit) {
					if onlyRoot {
						ccoreViewRootEdits.Add(1)
					} else {
						// The nodes below the root are refreshed when they are read.
						o.nodeEdits++
						ccoreViewSparseEdits.Add(1)
					}
					o.refreshRoot()
					t.edits = append(t.edits, edit)
					t.editIncludedRanges(edit)
					return
				}
				// The core refused the edit. Its tree is as it was, so apply the
				// edit on top of it through the public overlay.
				if !onlyRoot {
					ccoreViewConversions[ccoreViewConvEditWithViews].Add(1)
				}
			}
			o.broken = true
			o.applyOverlayEdit(edit)
		}
		t.edits = append(t.edits, edit)
		t.editIncludedRanges(edit)
		return
	}
	t.edits = append(t.edits, edit)
	t.editIncludedRanges(edit)
	if t.root == nil {
		return
	}
	if o := t.root.owner; o != nil && o.synthetic == nil {
		// Borrowed core-backed root wrapped in NewTree: keep base store pinned
		// and apply observable edits through the public overlay.
		if o.isLiveCore() {
			if o.overlay == nil {
				ccoreViewConversions[ccoreViewConvEditWithViews].Add(1)
			}
			o.broken = true
			o.applyOverlayEdit(edit)
		}
		return
	}
	editSyntheticNode(t.root, edit)
}

// Edits returns the pending edits recorded on this tree.
func (t *Tree) Edits() []InputEdit {
	if t == nil {
		return nil
	}
	return t.edits
}

// ChangedRanges converts this tree's recorded edits into changed source ranges.
func (t *Tree) ChangedRanges() []Range {
	if t == nil || len(t.edits) == 0 {
		return nil
	}
	ranges := make([]Range, 0, len(t.edits))
	for _, e := range t.edits {
		for i := range ranges {
			shiftChangedRangeForEdit(&ranges[i], e)
		}
		ranges = append(ranges, Range{
			StartByte:  e.StartByte,
			EndByte:    e.NewEndByte,
			StartPoint: e.StartPoint,
			EndPoint:   e.NewEndPoint,
		})
	}
	return coalesceRanges(ranges)
}

func shiftChangedRangeForEdit(r *Range, edit InputEdit) {
	if edit.StartByte >= r.EndByte {
		return
	}
	byteDelta := int64(edit.NewEndByte) - int64(edit.OldEndByte)
	rowDelta := int64(edit.NewEndPoint.Row) - int64(edit.OldEndPoint.Row)
	if edit.OldEndByte <= r.StartByte {
		r.StartByte = addUint32Delta(r.StartByte, byteDelta)
		r.StartPoint = shiftPointAfterEdit(r.StartPoint, edit, rowDelta)
		r.EndByte = addUint32Delta(r.EndByte, byteDelta)
		r.EndPoint = shiftPointAfterEdit(r.EndPoint, edit, rowDelta)
		return
	}
	if edit.StartByte < r.StartByte {
		r.StartByte = edit.StartByte
		r.StartPoint = edit.StartPoint
	}
	if edit.OldEndByte >= r.EndByte {
		r.EndByte = edit.NewEndByte
		r.EndPoint = edit.NewEndPoint
	} else {
		r.EndByte = addUint32Delta(r.EndByte, byteDelta)
		r.EndPoint = shiftPointAfterEdit(r.EndPoint, edit, rowDelta)
	}
}

func rangesOverlapOrTouch(a, b Range) bool {
	return !(a.EndByte < b.StartByte || b.EndByte < a.StartByte)
}

func coalesceRanges(in []Range) []Range {
	if len(in) <= 1 {
		return in
	}
	sort.Slice(in, func(i, j int) bool {
		if in[i].StartByte != in[j].StartByte {
			return in[i].StartByte < in[j].StartByte
		}
		return in[i].EndByte < in[j].EndByte
	})
	out := make([]Range, 0, len(in))
	current := in[0]
	for i := 1; i < len(in); i++ {
		r := in[i]
		if rangesOverlapOrTouch(current, r) {
			if r.StartByte < current.StartByte {
				current.StartByte = r.StartByte
				current.StartPoint = r.StartPoint
			}
			if r.EndByte > current.EndByte {
				current.EndByte = r.EndByte
				current.EndPoint = r.EndPoint
			}
			continue
		}
		out = append(out, current)
		current = r
	}
	out = append(out, current)
	return out
}

func editSyntheticNode(n *Node, edit InputEdit) {
	if n == nil || n.owner == nil || n.owner.synthetic == nil {
		return
	}
	if inputEditIsSingleByteReplacement(edit) {
		editSyntheticSingleByteReplacement(n, edit)
		return
	}
	byteDelta := int64(edit.NewEndByte) - int64(edit.OldEndByte)
	rowDelta := int64(edit.NewEndPoint.Row) - int64(edit.OldEndPoint.Row)
	hasTailShift := byteDelta != 0 || edit.NewEndPoint != edit.OldEndPoint
	var shiftScratch []*Node
	editSyntheticWithDelta(n, edit, byteDelta, rowDelta, hasTailShift, &shiftScratch)
}

func addUint32Delta(value uint32, delta int64) uint32 {
	next := int64(value) + delta
	if next < 0 {
		return 0
	}
	if next > int64(^uint32(0)) {
		return ^uint32(0)
	}
	return uint32(next)
}

type editColumnRule struct {
	parentDependsOnColumn bool
	columnShifted         bool
	parentStartRow        uint32
	editOldEndRow         uint32
}

func (r editColumnRule) active() bool {
	return r.parentDependsOnColumn || r.columnShifted
}

func (r editColumnRule) breaksAt(childDependsOnColumn bool, childLeftRow uint32) bool {
	if r.parentDependsOnColumn && childLeftRow <= r.parentStartRow {
		return false
	}
	if childDependsOnColumn && r.columnShifted && childLeftRow <= r.editOldEndRow {
		return false
	}
	return true
}

func editShiftsTextAfterIt(edit InputEdit) bool {
	return edit.NewEndByte != edit.OldEndByte || edit.NewEndPoint != edit.OldEndPoint
}

func markSyntheticColumnDependentSubtreeChanged(n *Node) {
	if n == nil || n.owner == nil || n.owner.synthetic == nil {
		return
	}
	s := n.owner.synthetic
	s.flags |= nodeFlagDirty
	if len(s.children) == 0 {
		return
	}
	parentDependsOnColumn := s.flags&nodeFlagDependsOnColumn != 0
	prevEndRow := s.startPoint.Row
	for i, c := range s.children {
		if c == nil || c.owner == nil || c.owner.synthetic == nil {
			continue
		}
		if i > 0 && (!parentDependsOnColumn || prevEndRow > s.startPoint.Row) {
			break
		}
		endRow := c.owner.synthetic.endPoint.Row
		markSyntheticColumnDependentSubtreeChanged(c)
		prevEndRow = endRow
	}
}

func editSyntheticSingleByteReplacement(n *Node, edit InputEdit) {
	s := n.owner.synthetic
	if s.endByte <= edit.StartByte || s.startByte >= edit.OldEndByte {
		return
	}
	s.flags |= nodeFlagDirty
	rule := editColumnRule{
		parentDependsOnColumn: s.flags&nodeFlagDependsOnColumn != 0,
		columnShifted:         editShiftsTextAfterIt(edit),
		parentStartRow:        s.startPoint.Row,
		editOldEndRow:         edit.OldEndPoint.Row,
	}
	prevEndRow := s.startPoint.Row
	for _, child := range s.children {
		if child == nil || child.owner == nil || child.owner.synthetic == nil {
			continue
		}
		cs := child.owner.synthetic
		childLeftRow := prevEndRow
		prevEndRow = cs.endPoint.Row
		if cs.endByte <= edit.StartByte {
			continue
		}
		if cs.startByte >= edit.OldEndByte {
			if !rule.active() || rule.breaksAt(cs.flags&nodeFlagDependsOnColumn != 0, childLeftRow) {
				break
			}
			markSyntheticColumnDependentSubtreeChanged(child)
			continue
		}
		editSyntheticSingleByteReplacement(child, edit)
	}
}

func editSyntheticWithDelta(n *Node, edit InputEdit, byteDelta, rowDelta int64, hasTailShift bool, shiftScratch *[]*Node) {
	s := n.owner.synthetic
	if s.endByte < edit.StartByte && s.flags&(nodeFlagHasError|nodeFlagMissing) == 0 {
		return
	}
	extendAtEnd := s.flags&nodeFlagExtendAtEndBoundary != 0
	if s.endByte <= edit.StartByte && !(hasTailShift && s.endByte == edit.StartByte && extendAtEnd) {
		return
	}
	if s.startByte >= edit.OldEndByte {
		if !hasTailShift {
			return
		}
		s.startByte = addUint32Delta(s.startByte, byteDelta)
		s.endByte = addUint32Delta(s.endByte, byteDelta)
		s.startPoint = shiftPointAfterEdit(s.startPoint, edit, rowDelta)
		s.endPoint = shiftPointAfterEdit(s.endPoint, edit, rowDelta)
		shiftSyntheticSubtreeAfterEdit(s.children, edit, byteDelta, rowDelta, shiftScratch)
		return
	}

	s.flags |= nodeFlagDirty
	if s.startByte > edit.StartByte {
		s.startByte = edit.NewEndByte
		s.startPoint = edit.NewEndPoint
	}
	if s.endByte <= edit.OldEndByte {
		s.endByte = edit.NewEndByte
		s.endPoint = edit.NewEndPoint
	} else {
		s.endByte = addUint32Delta(s.endByte, byteDelta)
		s.endPoint = shiftPointAfterEdit(s.endPoint, edit, rowDelta)
	}

	rule := editColumnRule{
		parentDependsOnColumn: s.flags&nodeFlagDependsOnColumn != 0,
		columnShifted:         hasTailShift,
		parentStartRow:        s.startPoint.Row,
		editOldEndRow:         edit.OldEndPoint.Row,
	}
	prevEndRow := s.startPoint.Row
	for _, c := range s.children {
		if c == nil || c.owner == nil || c.owner.synthetic == nil {
			continue
		}
		cs := c.owner.synthetic
		childLeftRow := prevEndRow
		prevEndRow = cs.endPoint.Row
		cExtend := cs.flags&nodeFlagExtendAtEndBoundary != 0
		if cs.endByte <= edit.StartByte && !(hasTailShift && cs.endByte == edit.StartByte && cExtend) {
			continue
		}
		if cs.startByte >= edit.OldEndByte {
			invalidate := rule.active() && !rule.breaksAt(cs.flags&nodeFlagDependsOnColumn != 0, childLeftRow)
			if !invalidate && !hasTailShift {
				break
			}
			if hasTailShift {
				var roots [1]*Node
				roots[0] = c
				shiftSyntheticSubtreeAfterEdit(roots[:], edit, byteDelta, rowDelta, shiftScratch)
			}
			if invalidate {
				markSyntheticColumnDependentSubtreeChanged(c)
			}
			continue
		}
		editSyntheticWithDelta(c, edit, byteDelta, rowDelta, hasTailShift, shiftScratch)
	}
}

func shiftSyntheticSubtreeAfterEdit(roots []*Node, edit InputEdit, byteDelta, rowDelta int64, shiftScratch *[]*Node) {
	if len(roots) == 0 {
		return
	}
	var stack []*Node
	if shiftScratch != nil {
		stack = (*shiftScratch)[:0]
	}
	stack = append(stack, roots...)
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if n == nil || n.owner == nil || n.owner.synthetic == nil {
			continue
		}
		s := n.owner.synthetic
		s.startByte = addUint32Delta(s.startByte, byteDelta)
		s.endByte = addUint32Delta(s.endByte, byteDelta)
		s.startPoint = shiftPointAfterEdit(s.startPoint, edit, rowDelta)
		s.endPoint = shiftPointAfterEdit(s.endPoint, edit, rowDelta)
		stack = append(stack, s.children...)
	}
	if shiftScratch != nil {
		*shiftScratch = stack[:0]
	}
}

func shiftPointAfterEdit(p Point, edit InputEdit, rowDelta int64) Point {
	if p.Row < edit.OldEndPoint.Row {
		return p
	}
	if p.Row > edit.OldEndPoint.Row {
		p.Row = addUint32Delta(p.Row, rowDelta)
		return p
	}
	p.Row = addUint32Delta(p.Row, rowDelta)
	columnDelta := uint32(0)
	if p.Column >= edit.OldEndPoint.Column {
		columnDelta = p.Column - edit.OldEndPoint.Column
	}
	p.Column = addUint32Delta(edit.NewEndPoint.Column, int64(columnDelta))
	return p
}

// coreDiffNode identifies one core record in one tree for the
// header-free structural diff below: owner supplies the reader, val is
// the core node value. No public Node is interned for these.
type coreDiffNode struct {
	owner *treeOwner
	val   ccore.Node
}

func coreDiffRoot(t *Tree) (coreDiffNode, bool) {
	if t == nil || t.owner == nil {
		return coreDiffNode{}, false
	}
	o := t.owner
	if !o.canUseDirectCore() || o.broken {
		return coreDiffNode{}, false
	}
	root := o.root
	if root == nil {
		root = t.root
	}
	if root == nil || root.owner != o || root.core().H == 0 {
		return coreDiffNode{}, false
	}
	return coreDiffNode{owner: o, val: *root.core()}, true
}

func (n coreDiffNode) range_() Range { return n.owner.valueRange(n.val) }

// coreDiffVisitHook, when non-nil, is called by (*coreDiffChildren).read
// with the number of visible children read. It is nil in production (one
// predictable branch) and installed only by tests in this package that
// measure core-diff sibling visits; such tests must not run in parallel
// with other tests that diff.
var coreDiffVisitHook func(n int)

// coreDiffChildren reuses the two visible child lists across parent pairs.
// Stack entries copy node values, so later reads can overwrite the buffers.
type coreDiffChildren struct {
	left, right []ccore.Node
}

func (c *coreDiffChildren) read(a, b coreDiffNode) bool {
	c.left = a.owner.rd.Children(a.val, c.left[:0])
	c.right = b.owner.rd.Children(b.val, c.right[:0])
	if coreDiffVisitHook != nil {
		coreDiffVisitHook(len(c.left) + len(c.right))
	}
	return uint32(len(c.left)) == a.childCount() && uint32(len(c.right)) == b.childCount()
}

// coreDiffNodePair is one old/new node pair on a structurally-equal work stack.
type coreDiffNodePair struct{ a, b coreDiffNode }

// coreDiffLevel holds the reusable buffers for one call depth: the child
// lists being scanned and the work stack consuming them.
type coreDiffLevel struct {
	children coreDiffChildren
	stack    []coreDiffNodePair
}

// coreDiffScratch carries reusable buffers down one coreDiffChangedRanges
// call, indexed by call depth, so a nested comparison never overwrites the
// child lists its caller is still scanning and compared siblings allocate
// no fresh buffers.
type coreDiffScratch struct {
	levels []coreDiffLevel
}

func (s *coreDiffScratch) levelAt(depth int) *coreDiffLevel {
	for len(s.levels) <= depth {
		s.levels = append(s.levels, coreDiffLevel{})
	}
	return &s.levels[depth]
}

func (n coreDiffNode) childCount() uint32 { return n.owner.rd.ChildCount(n.val) }

// coreDiffChangedRanges runs the structural pair rules of diffNodes,
// diffChildLists and nodesStructurallyEqual directly on core records,
// so comparing two unedited core trees interns no public Node. It
// declines (ok=false) for synthetic, overlay, offset or otherwise
// non-direct trees, whose public spans the core values do not describe.
func coreDiffChangedRanges(oldTree, newTree *Tree) ([]Range, bool) {
	if oldTree == newTree {
		return nil, true
	}
	oldRoot, ok := coreDiffRoot(oldTree)
	if !ok {
		return nil, false
	}
	newRoot, ok := coreDiffRoot(newTree)
	if !ok {
		return nil, false
	}
	var ranges []Range
	var scratch coreDiffScratch
	diffCoreNodes(oldRoot, newRoot, &ranges, &scratch, 0)
	return coalesceRanges(ranges), true
}

func addChangedRangeCore(oldNode, newNode coreDiffNode, ranges *[]Range) {
	oldRange := oldNode.range_()
	newRange := newNode.range_()
	startByte := min(oldRange.StartByte, newRange.StartByte)
	endByte := max(oldRange.EndByte, newRange.EndByte)
	startPoint := oldRange.StartPoint
	endPoint := newRange.EndPoint
	if newRange.StartByte < oldRange.StartByte {
		startPoint = newRange.StartPoint
	}
	if oldRange.EndByte > newRange.EndByte {
		endPoint = oldRange.EndPoint
	}
	*ranges = append(*ranges, Range{
		StartByte:  startByte,
		EndByte:    endByte,
		StartPoint: startPoint,
		EndPoint:   endPoint,
	})
}

func diffCoreNodes(oldNode, newNode coreDiffNode, ranges *[]Range, scratch *coreDiffScratch, depth int) {
	type nodePair struct{ oldNode, newNode coreDiffNode }
	stack := []nodePair{{oldNode, newNode}}
	for len(stack) > 0 {
		pair := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		oldNode, newNode := pair.oldNode, pair.newNode
		if oldNode.owner == newNode.owner && oldNode.val == newNode.val {
			continue
		}
		if oldNode.owner.rd.Symbol(oldNode.val) != newNode.owner.rd.Symbol(newNode.val) {
			addChangedRangeCore(oldNode, newNode, ranges)
			continue
		}
		oldCount := oldNode.childCount()
		if oldCount != newNode.childCount() {
			diffCoreChildLists(oldNode, newNode, ranges, scratch, depth+1)
			continue
		}
		if oldCount == 0 {
			oldRange := oldNode.range_()
			newRange := newNode.range_()
			if oldRange.StartByte != newRange.StartByte || oldRange.EndByte != newRange.EndByte ||
				oldNode.owner.rd.HasChanges(oldNode.val) || newNode.owner.rd.HasChanges(newNode.val) {
				addChangedRangeCore(oldNode, newNode, ranges)
			}
			continue
		}
		children := &scratch.levelAt(depth).children
		if !children.read(oldNode, newNode) {
			addChangedRangeCore(oldNode, newNode, ranges)
			continue
		}
		for i := len(children.left) - 1; i >= 0; i-- {
			stack = append(stack, nodePair{
				coreDiffNode{oldNode.owner, children.left[i]},
				coreDiffNode{newNode.owner, children.right[i]},
			})
		}
	}
}

func diffCoreChildLists(oldNode, newNode coreDiffNode, ranges *[]Range, scratch *coreDiffScratch, depth int) {
	children := &scratch.levelAt(depth).children
	if !children.read(oldNode, newNode) {
		addChangedRangeCore(oldNode, newNode, ranges)
		return
	}
	// The child lists are copied into locals: the nested equalities may
	// grow the scratch levels, and they must not disturb this scan.
	left, right := children.left, children.right
	oldCount, newCount := len(left), len(right)
	limit := min(oldCount, newCount)
	structurallyEqualAt := func(oldIdx, newIdx int) bool {
		return nodesCoreStructurallyEqual(
			coreDiffNode{oldNode.owner, left[oldIdx]},
			coreDiffNode{newNode.owner, right[newIdx]},
			scratch, depth+1,
		)
	}
	prefix := 0
	for prefix < limit && structurallyEqualAt(prefix, prefix) {
		prefix++
	}
	suffix := 0
	for suffix < limit-prefix && structurallyEqualAt(oldCount-1-suffix, newCount-1-suffix) {
		suffix++
	}
	if prefix == 0 && suffix == 0 {
		addChangedRangeCore(oldNode, newNode, ranges)
		return
	}
	var span *Range
	widen := func(n coreDiffNode) {
		r := n.range_()
		if span == nil {
			span = &r
			return
		}
		if r.StartByte < span.StartByte {
			span.StartByte, span.StartPoint = r.StartByte, r.StartPoint
		}
		if r.EndByte > span.EndByte {
			span.EndByte, span.EndPoint = r.EndByte, r.EndPoint
		}
	}
	for _, child := range left[prefix : oldCount-suffix] {
		widen(coreDiffNode{oldNode.owner, child})
	}
	for _, child := range right[prefix : newCount-suffix] {
		widen(coreDiffNode{newNode.owner, child})
	}
	if span != nil {
		*ranges = append(*ranges, *span)
	}
}

func nodesCoreShallowlyEqual(a, b coreDiffNode) bool {
	if a.owner.rd.Symbol(a.val) != b.owner.rd.Symbol(b.val) {
		return false
	}
	ar := a.range_()
	br := b.range_()
	return ar.StartByte == br.StartByte && ar.EndByte == br.EndByte &&
		a.childCount() == b.childCount()
}

func nodesCoreStructurallyEqual(a, b coreDiffNode, scratch *coreDiffScratch, depth int) bool {
	level := scratch.levelAt(depth)
	children := &level.children
	stack := append(level.stack[:0], coreDiffNodePair{a, b})
	for len(stack) > 0 {
		pair := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if pair.a.owner == pair.b.owner && pair.a.val == pair.b.val {
			continue
		}
		if !nodesCoreShallowlyEqual(pair.a, pair.b) {
			level.stack = stack[:0]
			return false
		}
		count := pair.a.childCount()
		if count == 0 {
			if pair.a.owner.rd.HasChanges(pair.a.val) || pair.b.owner.rd.HasChanges(pair.b.val) {
				level.stack = stack[:0]
				return false
			}
			continue
		}
		if !children.read(pair.a, pair.b) {
			level.stack = stack[:0]
			return false
		}
		for i := len(children.left) - 1; i >= 0; i-- {
			stack = append(stack, coreDiffNodePair{
				coreDiffNode{pair.a.owner, children.left[i]},
				coreDiffNode{pair.b.owner, children.right[i]},
			})
		}
	}
	level.stack = stack[:0]
	return true
}

// DiffChangedRanges compares two syntax trees and returns the minimal
// ranges where syntactic structure differs. When the old tree carries
// recorded edits, the core route is used: it ports
// ts_tree_get_changed_ranges (C/tree.c:114), whose iterator_compare
// (C/get_changed_ranges.c:348) may skip equal-size, unmarked subtrees.
// That skip is only sound under the C contract for that function --
// the old tree was edited with every edit the new source contains and
// the new tree parsed from it (or from that source). Two independently
// parsed trees share no such edit history: with no edits recorded on
// the old tree, clear HasChanges flags prove nothing about the new
// tree's descendants, so the structural comparison below walks them.
func DiffChangedRanges(oldTree, newTree *Tree) []Range {
	if oldTree == nil || newTree == nil {
		return nil
	}
	if len(oldTree.edits) != 0 {
		if ranges, ok := ccoreDiffChangedRanges(oldTree, newTree); ok {
			return ranges
		}
	}
	if ranges, ok := coreDiffChangedRanges(oldTree, newTree); ok {
		return ranges
	}
	oldRoot := oldTree.RootNode()
	newRoot := newTree.RootNode()
	if oldRoot == nil || newRoot == nil {
		return nil
	}
	var ranges []Range
	diffNodes(oldRoot, newRoot, &ranges)
	return coalesceRanges(ranges)
}

func diffNodes(oldNode, newNode *Node, ranges *[]Range) {
	// Walk pairs iteratively in a single pass. Independent clean trees
	// share no history, so a shallow match (or two clear HasChanges
	// flags) never proves a subtree unchanged: nonleaves always descend
	// to their children, and only identical pointers short-circuit.
	// Cf. C/get_changed_ranges.c:471-484, which descends by history.
	type nodePair struct{ oldNode, newNode *Node }
	stack := []nodePair{{oldNode, newNode}}
	for len(stack) > 0 {
		pair := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		oldNode, newNode := pair.oldNode, pair.newNode
		if oldNode == newNode {
			continue
		}
		if oldNode == nil || newNode == nil {
			addChangedRange(oldNode, newNode, ranges)
			continue
		}
		if oldNode.Symbol() != newNode.Symbol() {
			addChangedRange(oldNode, newNode, ranges)
			continue
		}
		if oldNode.ChildCount() != newNode.ChildCount() {
			diffChildLists(oldNode, newNode, ranges)
			continue
		}
		if oldNode.ChildCount() == 0 {
			if oldNode.StartByte() != newNode.StartByte() || oldNode.EndByte() != newNode.EndByte() ||
				oldNode.HasChanges() || newNode.HasChanges() {
				addChangedRange(oldNode, newNode, ranges)
			}
			continue
		}
		for i := oldNode.ChildCount() - 1; i >= 0; i-- {
			stack = append(stack, nodePair{oldNode.Child(i), newNode.Child(i)})
		}
	}
}

func diffChildLists(oldNode, newNode *Node, ranges *[]Range) {
	oldCount, newCount := oldNode.ChildCount(), newNode.ChildCount()
	limit := min(oldCount, newCount)
	prefix := 0
	for prefix < limit && nodesStructurallyEqual(oldNode.Child(prefix), newNode.Child(prefix)) {
		prefix++
	}
	suffix := 0
	for suffix < limit-prefix && nodesStructurallyEqual(oldNode.Child(oldCount-1-suffix), newNode.Child(newCount-1-suffix)) {
		suffix++
	}
	if prefix == 0 && suffix == 0 {
		addChangedRange(oldNode, newNode, ranges)
		return
	}
	var span *Range
	widen := func(n *Node) {
		r := Range{StartByte: n.StartByte(), EndByte: n.EndByte(), StartPoint: n.StartPoint(), EndPoint: n.EndPoint()}
		if span == nil {
			span = &r
			return
		}
		if r.StartByte < span.StartByte {
			span.StartByte, span.StartPoint = r.StartByte, r.StartPoint
		}
		if r.EndByte > span.EndByte {
			span.EndByte, span.EndPoint = r.EndByte, r.EndPoint
		}
	}
	for i := prefix; i < oldCount-suffix; i++ {
		widen(oldNode.Child(i))
	}
	for i := prefix; i < newCount-suffix; i++ {
		widen(newNode.Child(i))
	}
	if span != nil {
		*ranges = append(*ranges, *span)
	}
}

func nodesShallowlyEqual(a, b *Node) bool {
	return a.Symbol() == b.Symbol() &&
		a.StartByte() == b.StartByte() && a.EndByte() == b.EndByte() &&
		a.ChildCount() == b.ChildCount()
}

// nodesStructurallyEqual reports genuine subtree equality for use in
// diffChildLists trimming: identical pointers match immediately,
// matching leaves must also be clean on both sides, and matching
// nonleaves must have structurally equal children. Two clear
// HasChanges flags on nonleaves alone never prove equality.
func nodesStructurallyEqual(a, b *Node) bool {
	type nodePair struct{ a, b *Node }
	stack := []nodePair{{a, b}}
	for len(stack) > 0 {
		pair := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if pair.a == pair.b {
			continue
		}
		if pair.a == nil || pair.b == nil {
			return false
		}
		if !nodesShallowlyEqual(pair.a, pair.b) {
			return false
		}
		if pair.a.ChildCount() == 0 {
			if pair.a.HasChanges() || pair.b.HasChanges() {
				return false
			}
			continue
		}
		for i := pair.a.ChildCount() - 1; i >= 0; i-- {
			stack = append(stack, nodePair{pair.a.Child(i), pair.b.Child(i)})
		}
	}
	return true
}

func addChangedRange(oldNode, newNode *Node, ranges *[]Range) {
	startByte := min(oldNode.StartByte(), newNode.StartByte())
	endByte := max(oldNode.EndByte(), newNode.EndByte())
	startPoint := oldNode.StartPoint()
	endPoint := newNode.EndPoint()
	if newNode.StartByte() < oldNode.StartByte() {
		startPoint = newNode.StartPoint()
	}
	if oldNode.EndByte() > newNode.EndByte() {
		endPoint = oldNode.EndPoint()
	}
	*ranges = append(*ranges, Range{
		StartByte:  startByte,
		EndByte:    endByte,
		StartPoint: startPoint,
		EndPoint:   endPoint,
	})
}

const ccorePublishBaseBytes = int64(unsafe.Sizeof(treeOwner{})) + int64(unsafe.Sizeof(Node{})) + int64(unsafe.Sizeof(Tree{}))
