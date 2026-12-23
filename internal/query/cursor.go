package query

import (
	"math"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

const captureListNone uint32 = math.MaxUint32 // CAPTURE_LIST_NONE (C/query.c:357)

var pointMax = Point{Row: math.MaxUint32, Column: math.MaxUint32}

// everything is the range of a cursor that no caller restricted.
var everything = NodeRange{EndPoint: pointMax, EndByte: math.MaxUint32}

func pointLT(a, b Point) bool {
	return a.Row < b.Row || (a.Row == b.Row && a.Column < b.Column)
}

func pointLTE(a, b Point) bool {
	return a.Row < b.Row || (a.Row == b.Row && a.Column <= b.Column)
}

func pointGT(a, b Point) bool {
	return a.Row > b.Row || (a.Row == b.Row && a.Column > b.Column)
}

func pointGTE(a, b Point) bool {
	return a.Row > b.Row || (a.Row == b.Row && a.Column >= b.Column)
}

// rangeIntersects is C range_intersects (C/query.c:4004-4018).
func rangeIntersects(a, b *NodeRange) bool {
	isEmpty := a.StartByte == a.EndByte
	return (a.EndByte > b.StartByte || (isEmpty && a.EndByte == b.StartByte)) &&
		(pointGT(a.EndPoint, b.StartPoint) || (isEmpty && a.EndPoint == b.StartPoint)) &&
		a.StartByte < b.EndByte &&
		pointLT(a.StartPoint, b.EndPoint)
}

// rangeWithin is C range_within (C/query.c:4020-4027).
func rangeWithin(a, b *NodeRange) bool {
	return a.StartByte >= b.StartByte &&
		pointGTE(a.StartPoint, b.StartPoint) &&
		a.EndByte <= b.EndByte &&
		pointLTE(a.EndPoint, b.EndPoint)
}

// GenericCapture is one captured node of type N (C TSQueryCapture). It holds the
// bytes too, which order the captures.
type GenericCapture[N comparable] struct {
	Node               N
	StartByte, EndByte uint32
	Index              uint16
}

// GenericMatch is one finished or streaming match returned by GenericCursor
// (C TSQueryMatch). Captures aliases cursor-owned storage and remains valid
// until the next NextMatch, NextCapture, RemoveMatch, or Exec call on the same
// cursor.
type GenericMatch[N comparable] struct {
	ID           uint32
	PatternIndex uint16
	Captures     []GenericCapture[N]
	// StateSerial has no C counterpart; it identifies the state the match
	// was read from (copies of a state share the match id;
	// C/query.c:3925-3948), 0 when the match had no state with a capture list.
	StateSerial uint64
}

// NodeCapture is one captured node of a tree of the core (C TSQueryCapture).
type NodeCapture = GenericCapture[NodeRef]

// NodeMatch is one finished or streaming match returned by Cursor
// (C TSQueryMatch).
type NodeMatch = GenericMatch[NodeRef]

// queryState is C QueryState (C/query.c:206-219).
// consumedCaptureCount is deliberately uint32 rather than C's 12-bit
// bitfield (C/query.c:213): Go capture lists grow dynamically, so a uint16
// counter would wrap at 65536 captures. Field order keeps the 28-byte size.
type queryState struct {
	id                        uint32
	captureListID             uint32
	heapInsertOrder           uint32
	consumedCaptureCount      uint32
	startDepth                uint16
	stepIndex                 uint16
	patternIndex              uint16
	seekingImmediateMatch     bool
	hasInProgressAlternatives bool
	dead                      bool
	needsParent               bool
	skippedQuantifier         bool
}

/******************
 * CaptureListPool (C/query.c:446-514)
 ******************/

type captureListSlot struct {
	active bool
	serial uint64
}

type captureListPool[N comparable] struct {
	lists               [][]GenericCapture[N]
	slots               []captureListSlot
	maxCaptureListCount uint32
	freeIDStack         []uint32
	// nextSerial has no C counterpart: a serial identifies
	// one acquisition of a list, so it identifies the state that owns
	// the list.
	nextSerial uint64
}

func newCaptureListPool[N comparable]() captureListPool[N] {
	return captureListPool[N]{
		maxCaptureListCount: math.MaxUint32,
	}
}

// reset is C capture_list_pool_reset (C/query.c:455-462).
func (p *captureListPool[N]) reset() {
	p.freeIDStack = p.freeIDStack[:0]
	for i := range p.lists {
		clear(p.lists[i])
		p.lists[i] = p.lists[i][:0]
		p.slots[i].active = false
		p.freeIDStack = append(p.freeIDStack, uint32(i))
	}
}

// trim resets pooled capture lists and releases oversized pool arrays or
// per-list capture buffers so a single large execution does not keep peak
// memory resident across subsequent small calls.
//
// When clearEntries is false (used by (*Cursor).ClearTree, where N is NodeRef and
// holds no pointer), retained slices are resliced to length 0 without zeroing their
// backing arrays, so that the byte ranges and indices of a returned Match.Captures
// remain readable until the next NextMatch, NextCapture, RemoveMatch, or Exec call on
// the cursor.
func (p *captureListPool[N]) trim(maxLists, maxListCap int, clearEntries bool) {
	if cap(p.lists) > maxLists || cap(p.slots) > maxLists || cap(p.freeIDStack) > maxLists {
		p.lists = nil
		p.slots = nil
		p.freeIDStack = nil
		return
	}
	p.freeIDStack = p.freeIDStack[:0]
	for i := range p.lists {
		if cap(p.lists[i]) > maxListCap {
			p.lists[i] = nil
		} else {
			if clearEntries {
				clear(p.lists[i])
			}
			p.lists[i] = p.lists[i][:0]
		}
		p.slots[i].active = false
		p.freeIDStack = append(p.freeIDStack, uint32(i))
	}
}

// get is C capture_list_pool_get (C/query.c:472-475).
func (p *captureListPool[N]) get(id uint32) []GenericCapture[N] {
	if uint64(id) >= uint64(len(p.lists)) {
		return nil
	}
	return p.lists[id]
}

// serial has no C counterpart; it returns the serial stamped when the
// list was acquired, or 0 for captureListNone or an out-of-range id.
func (p *captureListPool[N]) serial(id uint32) uint64 {
	if id == captureListNone || uint64(id) >= uint64(len(p.slots)) {
		return 0
	}
	return p.slots[id].serial
}

// isEmpty is C capture_list_pool_is_empty (C/query.c:482-486).
func (p *captureListPool[N]) isEmpty() bool {
	return len(p.freeIDStack) == 0 && uint32(len(p.lists)) >= p.maxCaptureListCount
}

// acquire is C capture_list_pool_acquire (C/query.c:488-506).
func (p *captureListPool[N]) acquire() uint32 {
	if n := len(p.freeIDStack); n > 0 {
		id := p.freeIDStack[n-1]
		p.freeIDStack = p.freeIDStack[:n-1]
		p.lists[id] = p.lists[id][:0]
		p.nextSerial++
		p.slots[id] = captureListSlot{active: true, serial: p.nextSerial}
		return id
	}
	i := uint32(len(p.lists))
	if i >= p.maxCaptureListCount {
		return captureListNone
	}
	p.lists = append(p.lists, make([]GenericCapture[N], 0, 4))
	p.nextSerial++
	p.slots = append(p.slots, captureListSlot{active: true, serial: p.nextSerial})
	return i
}

// release is C capture_list_pool_release (C/query.c:508-514).
// Note: we leave p.lists[id]'s slice contents intact until a future acquire
// or reset clears it, so a returned match's Captures remains valid until the
// next cursor call, matching C's pointer lifetime without copying.
func (p *captureListPool[N]) release(id uint32) {
	if uint64(id) >= uint64(len(p.lists)) {
		return
	}
	if !p.slots[id].active {
		return
	}
	p.slots[id].active = false
	p.freeIDStack = append(p.freeIDStack, id)
}

/***************
 * QueryCursor (C/query.c:329-352, 516-648, 3426-4880)
 ***************/

// GenericCursor executes compiled Queries over any TreeCursor[N]
// (C TSQueryCursor, C/query.c:329-352). Reuse a GenericCursor across calls to
// avoid heap allocations during traversal.
type GenericCursor[N comparable, TC TreeCursor[N]] struct {
	query                  *Query
	treeCursor             TC
	states                 []queryState
	finishedStates         []queryState
	finishedStatesHeapSize uint32
	pool                   captureListPool[N]
	depth                  uint32
	maxStartDepth          uint32
	includedRange          NodeRange
	containingRange        NodeRange
	nextStateID            uint32
	nextFinishedStateID    uint32
	armPredFilter          func(armPredID uint16, captures []GenericCapture[N]) bool
	workBudget             uint64
	workUsed               uint64
	attemptWorkBudget      uint64
	patternAttemptWork     []uint64
	patternLiveStates      []uint32
	onVisibleNode          bool
	ascending              bool
	halted                 bool
	didExceedMatchLimit    bool

	// The fields below have no C counterpart. They say what a node cannot change, so
	// that the loop does not work it out again.

	node      NodeView   // the node that treeCursor is on
	status    NodeStatus // of node, when hasStatus is set
	hasStatus bool
	// ranged is set when a range can leave a node out. The loop then compares the
	// ranges of every node, as C always does.
	ranged                 bool
	nodeRange, parentRange NodeRange
	// unsettled is set when the states changed since settleStates last left them as
	// they were.
	unsettled bool
	// deepest is a depth that no state waits below: leaving a node at that depth, or
	// deeper, cannot end a state.
	deepest uint32
	// captured counts the captures since the tree cursor last forgot the nodes that no
	// state holds, and forgetAt is the count at which it does so again.
	captured, forgetAt int
	live               [][]GenericCapture[N] // scratch of forget

	// here holds the matches of one node that the current node completes, in the order of
	// their patterns; those before nextHere are done. They have no state, and no record of
	// the node: a caller reads them while the cursor is still on it. So a match that needs
	// a state for another reason takes one from keepHere.
	here     []nodeMatch
	nextHere int
	hereCaps [maxStepCaptureCount]GenericCapture[N] // the captures of the match that was returned last
	// descending is set when the cursor is still to go down, because it returned matches
	// of the current node.
	descending bool
	// sharing is set while the states of a pattern stand for its twins too.
	sharing bool
}

// nodeMatch is a match that is complete once its first step has matched a node.
type nodeMatch struct{ patternIndex, stepIndex uint16 }

// cursorMinCapturesToForget is how many captures a cursor makes before it looks for
// nodes that no state holds any more.
const cursorMinCapturesToForget = 256

// NewGenericCursor is C ts_query_cursor_new (C/query.c:3426-3453).
func NewGenericCursor[N comparable, TC TreeCursor[N]]() *GenericCursor[N, TC] {
	c := &GenericCursor[N, TC]{}
	c.initDefaults()
	return c
}

func (c *GenericCursor[N, TC]) initDefaults() {
	c.states = make([]queryState, 0, 8)
	c.finishedStates = make([]queryState, 0, 8)
	c.pool = newCaptureListPool[N]()
	c.includedRange = everything
	c.containingRange = everything
	c.maxStartDepth = math.MaxUint32
}

// Cursor executes compiled Queries directly over ccore.NodeReader value nodes
// (C TSQueryCursor, C/query.c:329-352). Reuse a Cursor across calls to avoid
// heap allocations during traversal.
type Cursor struct {
	GenericCursor[NodeRef, *ccoreTreeCursor]
	tc ccoreTreeCursor
}

// NewCursor is C ts_query_cursor_new (C/query.c:3426-3453).
func NewCursor() *Cursor {
	c := &Cursor{}
	c.initDefaults()
	return c
}

// Exec prepares the cursor to execute q on node read via reader
// (C ts_query_cursor_exec, C/query.c:3481-3528).
func (c *Cursor) Exec(q *Query, reader ccore.NodeReader, node ccore.Node) {
	var lang *Language
	if q != nil {
		lang = q.language
	}
	c.tc.reset(reader, lang, node)
	c.GenericCursor.Exec(q, &c.tc, node.Null())
}

const (
	// Keep retention cutoffs on par with coreFactWalk (~256-416 KiB) so normal
	// files (e.g. a 500-function Go source) reuse scratch with zero churn while
	// oversized large-file bursts are dropped on ClearTree.
	cursorMaxRetainedKept           = 4096 // 224 KiB of ccore.Kept (56 B each)
	cursorMaxRetainedLevels         = 256  // 32 KiB of tree levels
	cursorMaxRetainedStates         = 256  // ~6 KiB per state slice
	cursorMaxRetainedCaptureLists   = 64
	cursorMaxRetainedCaptureListCap = 64
	cursorMaxRetainedPatterns       = 256
)

// ClearTree releases references to the last executed query and tree reader
// while retaining normal-sized internal slice capacities for reuse across
// executions and dropping oversized buffers from large-file runs.
func (c *Cursor) ClearTree() {
	if c == nil {
		return
	}
	c.query = nil
	c.armPredFilter = nil
	c.workBudget = 0
	c.workUsed = 0
	c.attemptWorkBudget = 0
	if cap(c.patternAttemptWork) > cursorMaxRetainedPatterns {
		c.patternAttemptWork = nil
	} else {
		c.patternAttemptWork = c.patternAttemptWork[:0]
	}
	if cap(c.patternLiveStates) > cursorMaxRetainedPatterns {
		c.patternLiveStates = nil
	} else {
		c.patternLiveStates = c.patternLiveStates[:0]
	}
	if cap(c.states) > cursorMaxRetainedStates {
		c.states = nil
	} else {
		c.states = c.states[:0]
	}
	if cap(c.finishedStates) > cursorMaxRetainedStates {
		c.finishedStates = nil
	} else {
		c.finishedStates = c.finishedStates[:0]
	}
	c.finishedStatesHeapSize = 0
	c.here, c.nextHere = c.here[:0], 0
	if cap(c.here) > cursorMaxRetainedPatterns {
		c.here = nil
	}
	c.didExceedMatchLimit = false
	c.halted = false
	c.maxStartDepth = math.MaxUint32
	c.includedRange = everything
	c.containingRange = everything
	c.pool.maxCaptureListCount = math.MaxUint32
	c.pool.trim(cursorMaxRetainedCaptureLists, cursorMaxRetainedCaptureListCap, false)
	c.live = nil
	c.ranged = false
	c.tc.walk.Clear(cursorMaxRetainedLevels, cursorMaxRetainedKept)
	c.tc.back.Clear(cursorMaxRetainedLevels, cursorMaxRetainedKept)
	c.tc.reader, c.tc.lang, c.tc.public, c.tc.rootMask, c.tc.backOn = ccore.NodeReader{}, nil, nil, 0, false
}

// Kept returns the node that a capture stands for. The pointer is good until the next
// call that a NodeRef does not outlive.
func (c *Cursor) Kept(n NodeRef) *ccore.Kept {
	if n == Here {
		c.captured++
		n = c.tc.Capture()
	}
	return c.tc.walk.Kept(uint32(n))
}

// Walk returns the walk that the cursor makes. It is on the node Here.
func (c *Cursor) Walk() *ccore.Walk { return &c.tc.walk }

// At returns a walk that is on a captured node, which has the nodes above it. The caller
// must not move it. It is good until the next call of At, or one that a NodeRef does not
// outlive.
func (c *Cursor) At(n NodeRef) *ccore.Walk {
	if n == Here {
		return &c.tc.walk
	}
	if !c.tc.backOn {
		c.tc.back.Reset(c.tc.reader, c.tc.walk.Kept(0).Node)
		c.tc.backOn = true
	}
	c.tc.back.Goto(c.tc.walk.Kept(uint32(n)).Node.Index)
	return &c.tc.back
}

// DidExceedMatchLimit is C ts_query_cursor_did_exceed_match_limit (C/query.c:3463).
func (c *GenericCursor[N, TC]) DidExceedMatchLimit() bool { return c.didExceedMatchLimit }

// MatchLimit is C ts_query_cursor_match_limit (C/query.c:3467).
func (c *GenericCursor[N, TC]) MatchLimit() uint32 { return c.pool.maxCaptureListCount }

// SetMatchLimit is C ts_query_cursor_set_match_limit (C/query.c:3471).
func (c *GenericCursor[N, TC]) SetMatchLimit(limit uint32) {
	c.keepHere(math.MaxUint32) // in C, the matches that are complete have their lists by now
	c.pool.maxCaptureListCount = limit
	if !c.canShare() {
		c.splitStates()
	}
}

// SetWorkBudget bounds active matching work (pattern starts, active-state
// steps, state splits, and dedup comparisons) across a cursor run without
// charging empty-state traversal of unrelated nodes. A limit of 0 means
// unlimited. On exhaustion the cursor halts and DidExceedMatchLimit reports true.
func (c *GenericCursor[N, TC]) SetWorkBudget(limit uint64) { c.workBudget = limit }

// SetAttemptWorkBudget bounds combinatorial branching work (state splits and
// same-pattern dedup comparisons) per pattern attempt; each pattern's counter
// resets independently whenever no live states remain for that pattern, so
// ordinary non-branching queries (even multiple independent patterns) on
// arbitrarily large trees never truncate. A limit of 0 disables the bound.
func (c *GenericCursor[N, TC]) SetAttemptWorkBudget(limit uint64) {
	c.attemptWorkBudget = limit
	c.initPatternAttemptBuffers()
}

func (c *GenericCursor[N, TC]) initPatternAttemptBuffers() {
	if c.attemptWorkBudget > 0 && c.query != nil && len(c.query.patterns) > 0 {
		n := len(c.query.patterns)
		if cap(c.patternAttemptWork) < n {
			c.patternAttemptWork = make([]uint64, n)
			c.patternLiveStates = make([]uint32, n)
		} else {
			c.patternAttemptWork = c.patternAttemptWork[:n]
			c.patternLiveStates = c.patternLiveStates[:n]
			clear(c.patternAttemptWork)
			clear(c.patternLiveStates)
		}
		for i := range c.states {
			if pi := int(c.states[i].patternIndex); pi < n {
				c.patternLiveStates[pi]++
			}
		}
		return
	}
	c.patternAttemptWork = c.patternAttemptWork[:0]
	c.patternLiveStates = c.patternLiveStates[:0]
}

func (c *GenericCursor[N, TC]) onPatternStateAdded(patIdx uint16) {
	if c.attemptWorkBudget == 0 || int(patIdx) >= len(c.patternLiveStates) {
		return
	}
	c.patternLiveStates[patIdx]++
}

func (c *GenericCursor[N, TC]) onPatternStateRemoved(patIdx uint16) {
	if c.attemptWorkBudget == 0 || int(patIdx) >= len(c.patternLiveStates) {
		return
	}
	if c.patternLiveStates[patIdx] > 0 {
		c.patternLiveStates[patIdx]--
		if c.patternLiveStates[patIdx] == 0 {
			c.patternAttemptWork[patIdx] = 0
		}
	}
}

func (c *GenericCursor[N, TC]) chargeWork(units uint64) bool {
	if c.workBudget > 0 {
		c.workUsed += units
		if c.workUsed > c.workBudget {
			c.didExceedMatchLimit = true
			c.halted = true
			return false
		}
	}
	return true
}

func (c *GenericCursor[N, TC]) chargeAttemptWork(patIdx uint16, units uint64) bool {
	if c.attemptWorkBudget > 0 && int(patIdx) < len(c.patternAttemptWork) {
		c.patternAttemptWork[patIdx] += units
		if c.patternAttemptWork[patIdx] > c.attemptWorkBudget {
			c.didExceedMatchLimit = true
			c.halted = true
			return false
		}
	}
	return true
}

// SetMaxStartDepth is C ts_query_cursor_set_max_start_depth (C/query.c:4874).
func (c *GenericCursor[N, TC]) SetMaxStartDepth(maxStartDepth uint32) {
	c.maxStartDepth = maxStartDepth
}

// SetArmPredicateFilter installs an optional callback evaluated when a lowered
// alternation arm with arm-local predicates finishes, before competing states
// can merge. Reset to nil on every Exec call.
func (c *GenericCursor[N, TC]) SetArmPredicateFilter(fn func(armPredID uint16, captures []GenericCapture[N]) bool) {
	c.armPredFilter = fn
}

// SetByteRange is C ts_query_cursor_set_byte_range (C/query.c:3545-3559).
func (c *GenericCursor[N, TC]) SetByteRange(startByte, endByte uint32) bool {
	if endByte == 0 {
		endByte = math.MaxUint32
	}
	return c.SetByteRangeExact(startByte, endByte)
}

// SetByteRangeExact sets the half-open byte range without treating endByte == 0
// as unbounded (needed for exact empty UTF-16 ranges at byte 0).
func (c *GenericCursor[N, TC]) SetByteRangeExact(startByte, endByte uint32) bool {
	if startByte > endByte {
		return false
	}
	c.includedRange.StartByte = startByte
	c.includedRange.EndByte = endByte
	c.updateRanged()
	return true
}

// SetPointRange is C ts_query_cursor_set_point_range (C/query.c:3561-3575).
func (c *GenericCursor[N, TC]) SetPointRange(startPoint, endPoint Point) bool {
	if endPoint.Row == 0 && endPoint.Column == 0 {
		endPoint = pointMax
	}
	return c.SetPointRangeExact(startPoint, endPoint)
}

// SetPointRangeExact sets the half-open point range without treating
// endPoint == {0,0} as unbounded.
func (c *GenericCursor[N, TC]) SetPointRangeExact(startPoint, endPoint Point) bool {
	if pointGT(startPoint, endPoint) {
		return false
	}
	c.includedRange.StartPoint = startPoint
	c.includedRange.EndPoint = endPoint
	c.updateRanged()
	return true
}

// SetContainingByteRange is C ts_query_cursor_set_containing_byte_range (C/query.c:3577-3591).
func (c *GenericCursor[N, TC]) SetContainingByteRange(startByte, endByte uint32) bool {
	if endByte == 0 {
		endByte = math.MaxUint32
	}
	if startByte > endByte {
		return false
	}
	c.containingRange.StartByte = startByte
	c.containingRange.EndByte = endByte
	c.updateRanged()
	return true
}

// SetContainingPointRange is C ts_query_cursor_set_containing_point_range (C/query.c:3593-3607).
func (c *GenericCursor[N, TC]) SetContainingPointRange(startPoint, endPoint Point) bool {
	if endPoint.Row == 0 && endPoint.Column == 0 {
		endPoint = pointMax
	}
	if pointGT(startPoint, endPoint) {
		return false
	}
	c.containingRange.StartPoint = startPoint
	c.containingRange.EndPoint = endPoint
	c.updateRanged()
	return true
}

// updateRanged keeps ranged when a node of the running query set it (see checkRanges).
func (c *GenericCursor[N, TC]) updateRanged() {
	c.ranged = c.ranged || c.includedRange != everything || c.containingRange != everything
}

// Exec prepares the cursor to execute q over tc, which must already be
// positioned at the start node (C ts_query_cursor_exec, C/query.c:3481-3528).
// Set empty=true when the start node is null.
func (c *GenericCursor[N, TC]) Exec(q *Query, tc TC, empty bool) {
	c.states = c.states[:0]
	c.finishedStates = c.finishedStates[:0]
	c.finishedStatesHeapSize = 0
	c.treeCursor = tc
	c.pool.reset()
	c.onVisibleNode = true
	c.nextStateID = 0
	c.nextFinishedStateID = 0
	c.depth = 0
	c.ascending = false
	c.halted = q == nil || empty
	c.query = q
	c.didExceedMatchLimit = false
	c.workUsed = 0
	c.initPatternAttemptBuffers()
	c.armPredFilter = nil
	c.hasStatus = false
	c.ranged = false
	c.updateRanged()
	c.unsettled, c.deepest = true, 0
	c.here, c.nextHere, c.descending = c.here[:0], 0, false
	clear(c.hereCaps[:])
	c.captured, c.forgetAt = 0, cursorMinCapturesToForget
	c.node = NodeView{}
	c.sharing = c.canShare()
	if !c.halted {
		tc.Start(&c.node)
	}
}

/********************
 * FinishedStateHeap (C/query.c:527-648)
 ********************/

// finishedStatePrecedes is C finished_state_precedes (C/query.c:535-549).
func (c *GenericCursor[N, TC]) finishedStatePrecedes(a, b *queryState) bool {
	aCaps := c.pool.get(a.captureListID)
	bCaps := c.pool.get(b.captureListID)
	if uint64(a.consumedCaptureCount) >= uint64(len(aCaps)) {
		return false
	}
	if uint64(b.consumedCaptureCount) >= uint64(len(bCaps)) {
		return true
	}
	aByte := aCaps[a.consumedCaptureCount].StartByte
	bByte := bCaps[b.consumedCaptureCount].StartByte
	if aByte != bByte {
		return aByte < bByte
	}
	if a.patternIndex != b.patternIndex {
		return a.patternIndex < b.patternIndex
	}
	return a.heapInsertOrder < b.heapInsertOrder
}

// finishedStateSiftDown is C finished_state_sift_down (C/query.c:551-579).
func (c *GenericCursor[N, TC]) finishedStateSiftDown(index uint32) {
	size := uint32(len(c.finishedStates))
	for {
		smallest := index
		left := 2*index + 1
		right := 2*index + 2
		if left < size && c.finishedStatePrecedes(&c.finishedStates[left], &c.finishedStates[smallest]) {
			smallest = left
		}
		if right < size && c.finishedStatePrecedes(&c.finishedStates[right], &c.finishedStates[smallest]) {
			smallest = right
		}
		if smallest == index {
			break
		}
		c.finishedStates[index], c.finishedStates[smallest] = c.finishedStates[smallest], c.finishedStates[index]
		index = smallest
	}
}

// finishedStateSiftUp is C finished_state_sift_up (C/query.c:581-599).
func (c *GenericCursor[N, TC]) finishedStateSiftUp(index uint32) {
	for index > 0 {
		parent := (index - 1) / 2
		if c.finishedStatePrecedes(&c.finishedStates[index], &c.finishedStates[parent]) {
			c.finishedStates[index], c.finishedStates[parent] = c.finishedStates[parent], c.finishedStates[index]
			index = parent
		} else {
			break
		}
	}
}

// finishedStatePop is C finished_state_pop (C/query.c:601-605).
func (c *GenericCursor[N, TC]) finishedStatePop() {
	n := len(c.finishedStates)
	if n > 1 {
		c.finishedStates[0] = c.finishedStates[n-1]
	}
	c.finishedStates = c.finishedStates[:n-1]
	if len(c.finishedStates) > 0 {
		c.finishedStateSiftDown(0)
	}
}

// finishedStateErase is C finished_state_erase (C/query.c:608-629).
func (c *GenericCursor[N, TC]) finishedStateErase(index uint32) {
	last := uint32(len(c.finishedStates) - 1)
	if index == last {
		c.finishedStates = c.finishedStates[:last]
		return
	}
	c.finishedStates[index] = c.finishedStates[last]
	c.finishedStates = c.finishedStates[:last]
	if index > 0 && c.finishedStatePrecedes(&c.finishedStates[index], &c.finishedStates[(index-1)/2]) {
		c.finishedStateSiftUp(index)
	} else {
		c.finishedStateSiftDown(index)
	}
}

// pushFinishedState is C ts_query_cursor__push_finished_state (C/query.c:631-637).
func (c *GenericCursor[N, TC]) pushFinishedState(state queryState) {
	state.heapInsertOrder = c.nextFinishedStateID
	c.nextFinishedStateID++
	c.finishedStates = append(c.finishedStates, state)
}

// heapifyFinishedStates is C ts_query_cursor__heapify_finished_states (C/query.c:639-648).
func (c *GenericCursor[N, TC]) heapifyFinishedStates() {
	for int(c.finishedStatesHeapSize) < len(c.finishedStates) {
		c.finishedStateSiftUp(c.finishedStatesHeapSize)
		c.finishedStatesHeapSize++
	}
}

/*******************
 * Cursor internals (C/query.c:3611-4650)
 *******************/

// firstInProgressCapture is C ts_query_cursor__first_in_progress_capture
// (C/query.c:3611-3667).
func (c *GenericCursor[N, TC]) firstInProgressCapture(wantDefinite bool) (stateIdx, byteOffset, patternIdx uint32, isDefinite, found bool) {
	stateIdx = math.MaxUint32
	byteOffset = math.MaxUint32
	patternIdx = math.MaxUint32
	for i := 0; i < len(c.states); i++ {
		state := &c.states[i]
		if state.dead {
			continue
		}
		captures := c.pool.get(state.captureListID)
		if uint64(state.consumedCaptureCount) >= uint64(len(captures)) {
			continue
		}
		capture := &captures[state.consumedCaptureCount]
		if c.precedesRange(capture) {
			state.consumedCaptureCount++
			i--
			continue
		}
		nodeStartByte := capture.StartByte
		if !found || nodeStartByte < byteOffset ||
			(nodeStartByte == byteOffset && uint32(state.patternIndex) < patternIdx) {
			guaranteed := c.query.rootGuaranteed(state.patternIndex, state.stepIndex)
			if wantDefinite {
				isDefinite = guaranteed && !c.query.steps[state.stepIndex].isImmediate
			} else if guaranteed {
				continue
			}
			found = true
			stateIdx = uint32(i)
			byteOffset = nodeStartByte
			patternIdx = uint32(state.patternIndex)
		}
	}
	return stateIdx, byteOffset, patternIdx, isDefinite, found
}

// precedesRange reports whether a capture ends before the included range, and
// followsRange whether it starts after it (C/query.c:3631 and 4775). Without a range
// the point of a node says no more than its byte: see ccore.View.Odd.
func (c *GenericCursor[N, TC]) precedesRange(capture *GenericCapture[N]) bool {
	return capture.EndByte <= c.includedRange.StartByte ||
		c.ranged && pointLTE(c.treeCursor.NodeEndPoint(capture.Node), c.includedRange.StartPoint)
}

func (c *GenericCursor[N, TC]) followsRange(capture *GenericCapture[N]) bool {
	return capture.StartByte >= c.includedRange.EndByte ||
		c.ranged && pointGTE(c.treeCursor.NodeStartPoint(capture.Node), c.includedRange.EndPoint)
}

// sameNode reports whether two captures are of the same node.
func (c *GenericCursor[N, TC]) sameNode(left, right *GenericCapture[N]) bool {
	return left.Node == right.Node ||
		left.StartByte == right.StartByte && left.EndByte == right.EndByte && c.treeCursor.SameNode(left.Node, right.Node)
}

// compareNodes is C ts_query_cursor__compare_nodes (C/query.c:3670-3682) for two
// captures that are not of the same node.
func compareNodes[N comparable](left, right *GenericCapture[N]) int {
	switch {
	case left.StartByte != right.StartByte:
		if left.StartByte < right.StartByte {
			return -1
		}
		return 1
	case left.EndByte != right.EndByte:
		if left.EndByte > right.EndByte {
			return -1
		}
		return 1
	}
	return 0
}

// compareCaptures is C ts_query_cursor__compare_captures (C/query.c:3685-3740).
func (c *GenericCursor[N, TC]) compareCaptures(leftState, rightState *queryState) (leftContainsRight, rightContainsLeft bool) {
	leftCaps := c.pool.get(leftState.captureListID)
	rightCaps := c.pool.get(rightState.captureListID)
	leftContainsRight = true
	rightContainsLeft = true
	i, j := 0, 0
	for {
		if i < len(leftCaps) {
			if j < len(rightCaps) {
				left, right := &leftCaps[i], &rightCaps[j]
				order := 0
				same := c.sameNode(left, right)
				if !same {
					order = compareNodes(left, right)
				}
				if same && left.Index == right.Index {
					i++
					j++
				} else {
					switch order {
					case -1:
						rightContainsLeft = false
						i++
					case 1:
						leftContainsRight = false
						j++
					default:
						rightContainsLeft = false
						leftContainsRight = false
						i++
						j++
					}
				}
			} else {
				rightContainsLeft = false
				break
			}
		} else {
			if j < len(rightCaps) {
				leftContainsRight = false
			}
			break
		}
	}
	return leftContainsRight, rightContainsLeft
}

// statePrecedes is C ts_query_cursor__state_precedes (C/query.c:3746-3760).
func (c *GenericCursor[N, TC]) statePrecedes(a, b *queryState) bool {
	if a.startDepth != b.startDepth {
		return a.startDepth < b.startDepth
	}
	if a.patternIndex != b.patternIndex {
		return a.patternIndex < b.patternIndex
	}
	aCaps := c.pool.get(a.captureListID)
	bCaps := c.pool.get(b.captureListID)
	if (len(aCaps) == 0) != (len(bCaps) == 0) {
		return len(aCaps) == 0
	}
	if len(aCaps) == 0 {
		return false
	}
	return aCaps[0].StartByte < bCaps[0].StartByte
}

// sortStatesByCapture is C ts_query_cursor__sort_states_by_capture
// (C/query.c:3764-3780). It reports whether it moved a state.
func (c *GenericCursor[N, TC]) sortStatesByCapture() (moved bool) {
	states := c.states
	for i := 1; i < len(states); i++ {
		if !c.statePrecedes(&states[i], &states[i-1]) {
			continue
		}
		moved = true
		key := states[i]
		j := i
		for {
			states[j] = states[j-1]
			j--
			if j == 0 || !c.statePrecedes(&key, &states[j-1]) {
				break
			}
		}
		states[j] = key
	}
	return moved
}

// addState is C ts_query_cursor__add_state (C/query.c:3782-3843).
func (c *GenericCursor[N, TC]) addState(pattern *patternEntry) {
	if !c.chargeWork(1) {
		return
	}
	step := &c.query.steps[pattern.stepIndex]
	startDepth := c.depth - uint32(step.depth)

	index := len(c.states)
	for index > 0 {
		prev := &c.states[index-1]
		if uint32(prev.startDepth) < startDepth {
			break
		}
		if uint32(prev.startDepth) == startDepth {
			if prev.patternIndex == pattern.patternIndex && prev.stepIndex == pattern.stepIndex {
				return
			}
			if prev.patternIndex <= pattern.patternIndex {
				break
			}
		}
		index--
	}

	c.states = append(c.states, queryState{})
	copy(c.states[index+1:], c.states[index:])
	c.states[index] = queryState{
		id:                    math.MaxUint32,
		captureListID:         captureListNone,
		heapInsertOrder:       math.MaxUint32,
		stepIndex:             pattern.stepIndex,
		patternIndex:          pattern.patternIndex,
		startDepth:            uint16(startDepth),
		consumedCaptureCount:  0,
		seekingImmediateMatch: true,
		needsParent:           step.depth == 1,
	}
	c.unsettled = true
	c.onPatternStateAdded(pattern.patternIndex)
}

// prepareToCapture is C ts_query_cursor__prepare_to_capture (C/query.c:3848-3893).
func (c *GenericCursor[N, TC]) prepareToCapture(state *queryState, stateIndexToPreserve uint32) (uint32, bool) {
	if state.captureListID == captureListNone {
		state.captureListID = c.pool.acquire()
		if state.captureListID == captureListNone {
			c.didExceedMatchLimit = true
			stateIdx, _, _, _, found := c.firstInProgressCapture(false)
			if found && stateIdx != stateIndexToPreserve {
				other := &c.states[stateIdx]
				state.captureListID = other.captureListID
				other.captureListID = captureListNone
				other.dead = true
				c.pool.nextSerial++
				c.pool.slots[state.captureListID].serial = c.pool.nextSerial
				c.pool.lists[state.captureListID] = c.pool.lists[state.captureListID][:0]
				return state.captureListID, true
			}
			return captureListNone, false
		}
	}
	return state.captureListID, true
}

// captureNode is C ts_query_cursor__capture (C/query.c:3895-3920). It sets the Index
// of capture.
func (c *GenericCursor[N, TC]) captureNode(stateIdx int, step *queryStep, capture GenericCapture[N]) {
	c.captured++
	c.captureNodeWithMaxCaptures(stateIdx, step, capture, math.MaxUint32)
}

// captureListWouldOverflow reports whether appending one step's captures
// (at most maxStepCaptureCount) to a list of length entries could exceed
// maxCaptures.
func captureListWouldOverflow(length, maxCaptures uint64) bool {
	return length+uint64(maxStepCaptureCount) > maxCaptures
}

// captureNodeWithMaxCaptures is captureNode with an explicit capture-list
// length bound. Production passes math.MaxUint32 (via captureNode); tests
// pass a small bound so the overflow path runs without a multi-billion-entry
// list.
func (c *GenericCursor[N, TC]) captureNodeWithMaxCaptures(stateIdx int, step *queryStep, capture GenericCapture[N], maxCaptures uint64) {
	state := &c.states[stateIdx]
	if state.dead {
		return
	}
	listID, ok := c.prepareToCapture(state, math.MaxUint32)
	if !ok {
		c.states[stateIdx].dead = true
		return
	}
	list := c.pool.lists[listID]
	if captureListWouldOverflow(uint64(len(list)), maxCaptures) {
		c.didExceedMatchLimit = true
		c.pool.release(listID)
		state.captureListID = captureListNone
		c.states[stateIdx].dead = true
		return
	}
	for j := 0; j < maxStepCaptureCount; j++ {
		capID := step.captureIDs[j]
		if capID == NoStep {
			break
		}
		capture.Index = capID
		list = append(list, capture)
	}
	c.pool.lists[listID] = list
}

// copyState is C ts_query_cursor__copy_state (C/query.c:3925-3948).
// It inserts the duplicate immediately after stateIdx and returns true if
// copying succeeded (false when the capture list pool is exhausted).
func (c *GenericCursor[N, TC]) copyState(stateIdx int) bool {
	state := c.states[stateIdx]
	if !c.chargeWork(1) || !c.chargeAttemptWork(state.patternIndex, 1) {
		return false
	}
	copied := state
	copied.captureListID = captureListNone

	if state.captureListID != captureListNone {
		oldCaps := c.pool.get(state.captureListID)
		if uint64(len(oldCaps)) > uint64(math.MaxUint32) {
			c.didExceedMatchLimit = true
			return false
		}
		newListID, ok := c.prepareToCapture(&copied, uint32(stateIdx))
		if !ok {
			return false
		}
		c.pool.lists[newListID] = append(c.pool.lists[newListID], oldCaps...)
	}

	c.states = append(c.states, queryState{})
	copy(c.states[stateIdx+2:], c.states[stateIdx+1:])
	c.states[stateIdx+1] = copied
	c.unsettled = true
	c.onPatternStateAdded(state.patternIndex)
	return true
}

func (c *GenericCursor[N, TC]) eraseState(idx int) {
	c.unsettled = true
	c.onPatternStateRemoved(c.states[idx].patternIndex)
	copy(c.states[idx:], c.states[idx+1:])
	c.states = c.states[:len(c.states)-1]
}

// shouldDescend is C ts_query_cursor__should_descend (C/query.c:3950-4002).
func (c *GenericCursor[N, TC]) shouldDescend(nodeIntersectsRange bool) bool {
	if nodeIntersectsRange && c.depth < c.maxStartDepth {
		return true
	}
	if nodeIntersectsRange && c.depth == c.maxStartDepth && c.query.hasSkippedWildcardRoot {
		return true
	}
	for i := range c.states {
		state := &c.states[i]
		nextStep := &c.query.steps[state.stepIndex]
		if nextStep.depth != DoneDepth && uint32(state.startDepth)+uint32(nextStep.depth) > c.depth {
			return true
		}
	}
	if c.depth >= c.maxStartDepth {
		return false
	}
	if !c.onVisibleNode {
		// C ts_subtree_is_repetition (C/subtree.h:315-319): of the hidden nodes with
		// children, those without a name are repetitions.
		if !c.node.Named {
			return c.query.repeatsRootless(uint16(c.node.Symbol))
		}
		return true
	}
	return false
}

// advance is C ts_query_cursor__advance (C/query.c:4033-4650). The caller must have taken
// the matches in here.
func (c *GenericCursor[N, TC]) advance(stopOnDefiniteStep bool) (didMatch bool) {
	if c.descending {
		c.descending = false
		c.descend()
	}
	for !didMatch && !c.halted && c.chargeWork(uint64(len(c.states))) {
		if c.ascending {
			didMatch = c.leaveNode()
		} else {
			didMatch = c.enterNode(stopOnDefiniteStep)
		}
	}
	if c.halted {
		for _, state := range c.states {
			c.onPatternStateRemoved(state.patternIndex)
			c.pool.release(state.captureListID)
		}
		c.states = c.states[:0]
	}
	return didMatch
}

// leaveNode goes on from a node whose descendants are done, to its next sibling or
// its parent (C/query.c:4068-4143).
func (c *GenericCursor[N, TC]) leaveNode() (didMatch bool) {
	if c.onVisibleNode && len(c.states) != 0 && (c.depth == 0 || c.deepest > c.depth) {
		didMatch = c.leaveStates()
	}
	switch c.treeCursor.Next(&c.node, c.through()) {
	case TreeStepVisible:
		if !c.onVisibleNode {
			c.depth++
			c.onVisibleNode = true
		}
		c.ascending = false
	case TreeStepHidden:
		if c.onVisibleNode {
			c.depth--
			c.onVisibleNode = false
		}
		c.ascending = false
	case TreeStepParent:
		c.depth-- // from a hidden node too, as in C
	default:
		c.halted = true
	}
	return didMatch
}

// waitDepth returns the depth of the nodes that a state waits for, or for a state
// that is done the depth at which it started. Leaving a node above that depth ends
// the state.
func (c *GenericCursor[N, TC]) waitDepth(state *queryState) uint32 {
	if depth := c.query.steps[state.stepIndex].depth; depth != DoneDepth {
		return uint32(state.startDepth) + uint32(depth)
	}
	return uint32(state.startDepth)
}

// leaveStates finishes the states that are done and started below the node that the
// cursor leaves, and drops the states that wait for a node below it
// (C/query.c:4070-4112).
func (c *GenericCursor[N, TC]) leaveStates() (didMatch bool) {
	kept := 0
	c.deepest = 0
	for i := range c.states {
		state := &c.states[i]
		wait := c.waitDepth(state)
		done := c.query.steps[state.stepIndex].depth == DoneDepth
		if wait > c.depth || done && c.depth == 0 {
			if done {
				c.pushFinishedState(*state)
				didMatch = true
			} else {
				c.pool.release(state.captureListID)
			}
			c.onPatternStateRemoved(state.patternIndex)
			c.unsettled = true
			continue
		}
		c.deepest = max(c.deepest, wait)
		c.states[kept] = *state
		kept++
	}
	c.states = c.states[:kept]
	return didMatch
}

// enterNode matches the patterns with the node that the tree cursor arrived at. Then
// it goes to the first child, if a match can need that (C/query.c:4146-4648).
func (c *GenericCursor[N, TC]) enterNode(stopOnDefiniteStep bool) (didMatch bool) {
	if c.captured >= c.forgetAt {
		c.forget()
	}
	c.ranged = c.ranged || c.node.Odd
	// Without a range, a node is inside of everything.
	parentIntersects, intersects, intersectsContaining, within := true, true, true, true
	if c.ranged {
		if c.treeCursor.Ranges(&c.nodeRange, &c.parentRange) {
			parentIntersects = rangeIntersects(&c.parentRange, &c.includedRange)
		}
		intersects = parentIntersects && rangeIntersects(&c.nodeRange, &c.includedRange)
		intersectsContaining = rangeIntersects(&c.nodeRange, &c.containingRange)
		within = rangeWithin(&c.nodeRange, &c.containingRange)
	}
	if within && c.onVisibleNode {
		c.hasStatus = false
		c.here, c.nextHere = c.here[:0], 0
		c.startStates(parentIntersects, intersects)
		if len(c.states) != 0 && !c.halted {
			didMatch = c.advanceStates(stopOnDefiniteStep)
			if !c.halted {
				didMatch = c.settleStates() || didMatch
			}
		}
		if c.halted {
			c.here = c.here[:0] // like a state that did not finish
			return didMatch
		}
		didMatch = didMatch || len(c.here) != 0
	}
	switch {
	case !c.node.Children || !intersectsContaining || !c.shouldDescend(intersects):
		c.ascending = true
	case didMatch:
		c.descending = true
	default:
		c.descend()
	}
	return didMatch
}

// descend goes to the first child of the current node.
func (c *GenericCursor[N, TC]) descend() {
	switch c.treeCursor.Down(&c.node, c.through()) {
	case TreeStepVisible:
		c.depth++
		c.onVisibleNode = true
	case TreeStepHidden:
		c.onVisibleNode = false
	default:
		c.ascending = true
	}
}

// through reports whether the tree cursor may go on from a hidden node to the first visible
// one below it. That is all enterNode does with a hidden node, unless a range, a start depth
// or a work budget must be checked there too.
func (c *GenericCursor[N, TC]) through() bool {
	return !c.ranged && c.maxStartDepth == math.MaxUint32 && c.workBudget == 0
}

// nodeStatus returns the status of the current node. Most nodes need none, because no
// step that could match them asks for a field or for what follows.
func (c *GenericCursor[N, TC]) nodeStatus() *NodeStatus {
	if !c.hasStatus {
		c.treeCursor.Status(&c.status, c.query.hasSupertypeStep)
		c.hasStatus = true
	}
	return &c.status
}

// startStates starts a match of each pattern whose first step matches the current
// node (C/query.c:4206-4253).
func (c *GenericCursor[N, TC]) startStates(parentIntersects, intersects bool) {
	q := c.query
	symbol := uint16(c.node.Symbol)
	if symbol != symError {
		for i := range q.patternMap[:q.wildcardRootPatternCount] {
			pattern := &q.patternMap[i]
			step := &q.steps[pattern.stepIndex]
			if c.canStart(pattern, step, parentIntersects, intersects) &&
				(step.supertypeSymbol == 0 || len(c.nodeStatus().Supertypes) != 0) && !c.startMatch(pattern, step) {
				return
			}
		}
	}
	if symbol == SymNeverMatch {
		return
	}
	patterns := q.patternsFor(symbol)
	for i := range patterns {
		pattern := &patterns[i]
		step := &q.steps[pattern.stepIndex]
		if c.canStart(pattern, step, parentIntersects, intersects) && !c.startMatch(pattern, step) {
			return
		}
	}
}

// startMatch starts a match of pattern at the current node, for which canStart is true.
// It reports whether the work budget allows more.
func (c *GenericCursor[N, TC]) startMatch(pattern *patternEntry, step *queryStep) bool {
	// A limit counts the capture lists of all matches. So under one, all need a state.
	if pattern.start <= startTwin || c.pool.maxCaptureListCount != math.MaxUint32 {
		if pattern.start != startTwin || !c.sharing {
			c.addState(pattern)
		}
		return !c.halted
	}
	if !c.chargeWork(1) {
		return false
	}
	if pattern.start == matchNode {
		if matches, _ := c.testStep(&freshState, step); !matches {
			return true
		}
	}
	i := len(c.here)
	c.here = append(c.here, nodeMatch{})
	for ; i > 0 && c.here[i-1].patternIndex > pattern.patternIndex; i-- { // a wildcard came first
		c.here[i] = c.here[i-1]
	}
	c.here[i] = nodeMatch{pattern.patternIndex, pattern.stepIndex}
	return true
}

// freshState is what testStep reads of a state that starts at the current node.
var freshState = queryState{seekingImmediateMatch: true}

// keepHere gives a finished state to each match in here whose pattern comes before limit.
func (c *GenericCursor[N, TC]) keepHere(limit uint32) {
	for ; c.nextHere < len(c.here) && uint32(c.here[c.nextHere].patternIndex) < limit; c.nextHere++ {
		match := c.here[c.nextHere]
		list := captureListNone
		if step := &c.query.steps[match.stepIndex]; step.captureIDs[0] != NoStep {
			c.captured++
			list = c.pool.acquire()
			c.pool.lists[list] = c.appendHere(c.pool.lists[list], step, c.treeCursor.Capture())
		}
		c.pushFinishedState(queryState{id: math.MaxUint32, captureListID: list, stepIndex: match.stepIndex, patternIndex: match.patternIndex, startDepth: uint16(c.depth)})
	}
}

// appendHere appends the captures that a step makes of the current node.
func (c *GenericCursor[N, TC]) appendHere(dst []GenericCapture[N], step *queryStep, node N) []GenericCapture[N] {
	for _, id := range step.captureIDs {
		if id == NoStep {
			break
		}
		dst = append(dst, GenericCapture[N]{Node: node, StartByte: c.node.StartByte, EndByte: c.node.EndByte, Index: id})
	}
	return dst
}

// canStart reports whether a match of pattern may start at the current node, which
// step matches in all but its field.
func (c *GenericCursor[N, TC]) canStart(pattern *patternEntry, step *queryStep, parentIntersects, intersects bool) bool {
	if pattern.isRooted {
		if !intersects {
			return false
		}
	} else if !parentIntersects || c.treeCursor.ParentIsError() {
		return false
	}
	return c.depth-uint32(step.depth) <= c.maxStartDepth &&
		(step.field == 0 || step.field == c.nodeStatus().FieldID)
}

// testStep reports whether step matches the current node, and whether a later sibling
// can match it for the same state (C/query.c:4275-4325).
func (c *GenericCursor[N, TC]) testStep(state *queryState, step *queryStep) (matches, laterCanMatch bool) {
	symbol := uint16(c.node.Symbol)
	switch {
	case step.isMissing && !c.node.Missing:
	case step.symbol != wildcardSymbol:
		matches = symbol == step.symbol && symbol != SymNeverMatch
	case step.isMissing:
		matches = true
	default:
		matches = symbol != symError && (c.node.Named || !step.isNamed)
	}
	laterCanMatch = !state.seekingImmediateMatch && (!step.isImmediate || !c.node.Named || state.skippedQuantifier)
	if !matches && !laterCanMatch {
		return false, false
	}

	if laterCanMatch || step.isLastChild || step.supertypeSymbol != 0 || step.field != 0 {
		status := c.nodeStatus()
		laterCanMatch = laterCanMatch && status.HasLaterSiblings
		if step.isLastChild && status.HasLaterNamedSiblings {
			matches = false
		}
		if step.supertypeSymbol != 0 && !status.HasSupertype(step.supertypeSymbol) {
			matches = false
		}
		if step.field != 0 {
			if step.field != status.FieldID {
				matches = false
			} else if !status.CanHaveLaterSiblingsWithThisField {
				laterCanMatch = false
			}
		}
	}
	if matches && step.negatedFieldListID != 0 {
		for _, field := range c.query.negatedFields[step.negatedFieldListID:] {
			if field == 0 {
				break
			}
			if c.treeCursor.HasChildWithField(field) {
				return false, laterCanMatch
			}
		}
	}
	return matches, laterCanMatch
}

// armMatches runs the predicates of an alternation arm on the captures of a state
// that finished the arm. It drops the captures if they fail.
func (c *GenericCursor[N, TC]) armMatches(state *queryState, armPredID uint16) bool {
	if c.armPredFilter == nil || c.armPredFilter(armPredID, c.pool.get(state.captureListID)) {
		return true
	}
	c.pool.release(state.captureListID)
	state.captureListID = captureListNone
	return false
}

// advanceStates advances the states that wait at the depth of the current node
// (C/query.c:4256-4510). If the caller wants to stop when a match became certain, it
// reports whether one did.
func (c *GenericCursor[N, TC]) advanceStates(stopOnDefiniteStep bool) (didMatch bool) {
	q := c.query
	for j := 0; j < len(c.states) && !c.halted; {
		state := &c.states[j]
		step := &q.steps[state.stepIndex]

		if step.armPredID != 0 {
			c.unsettled = true
			if !c.armMatches(state, step.armPredID) {
				c.eraseState(j)
				continue
			}
			state.stepIndex++
			for {
				next := &q.steps[state.stepIndex]
				if next.armPredID != 0 {
					if !c.armMatches(state, next.armPredID) {
						state.dead = true
						break
					}
					state.stepIndex++
					continue
				}
				if next.isDeadEnd && next.alternativeIndex != NoStep {
					state.stepIndex = next.alternativeIndex
					continue
				}
				break
			}
			j++
			continue
		}

		if uint32(state.startDepth)+uint32(step.depth) != c.depth {
			j++
			continue
		}
		matches, laterCanMatch := c.testStep(state, step)
		if !matches {
			if laterCanMatch {
				j++
				continue
			}
			c.pool.release(state.captureListID)
			c.eraseState(j)
			continue
		}
		c.unsettled = true

		// Split the state so that a later sibling can match the step too, if the step has
		// captures or the match can still fail (C/query.c:4345-4357).
		copyCount := 0
		if laterCanMatch && (step.containsCaptures || q.stepIsFallible(state.patternIndex, state.stepIndex)) && c.copyState(j) {
			copyCount++
		}
		if c.states[j].needsParent {
			c.captureSkippedParent(j)
		}
		if step.captureIDs[0] != NoStep {
			c.captureNode(j, step, GenericCapture[N]{
				Node: c.treeCursor.Capture(), StartByte: c.node.StartByte, EndByte: c.node.EndByte,
			})
		}
		if c.states[j].dead {
			c.eraseState(j)
			j += copyCount
			continue
		}

		// Go on to the next step (C/query.c:4401-4427).
		state = &c.states[j]
		state.stepIndex++
		nextStep := &q.steps[state.stepIndex]
		state.seekingImmediateMatch = step.symbol == wildcardSymbol && !step.isNamed && nextStep.isImmediate
		state.skippedQuantifier = false
		if stopOnDefiniteStep && q.rootGuaranteed(c.states[j].patternIndex, c.states[j].stepIndex) {
			didMatch = true
		}
		j += 1 + copyCount + c.expandAlternatives(j)
	}
	return didMatch
}

// captureSkippedParent captures the parent of the current node for the wildcard at the
// root of a pattern, a step that the pattern does not start with (C/query.c:4362-4387).
func (c *GenericCursor[N, TC]) captureSkippedParent(j int) {
	if c.treeCursor.AtStart() {
		c.states[j].dead = true
		return
	}
	c.states[j].needsParent = false
	skipped := int(c.states[j].stepIndex) - 1
	for {
		step := &c.query.steps[skipped]
		if !step.isDeadEnd && !step.isPassThrough && step.armPredID == 0 && step.depth == 0 {
			if step.captureIDs[0] != NoStep {
				var parent GenericCapture[N]
				parent.Node, parent.StartByte, parent.EndByte = c.treeCursor.CaptureParent()
				c.captureNode(j, step, parent)
			}
			return
		}
		skipped--
	}
}

// expandAlternatives gives state j, which has just gone on to a step, a copy for each
// other step that it can go on from: alternatives, repetitions and optional steps
// (C/query.c:4432-4509). It returns how many copies it made.
func (c *GenericCursor[N, TC]) expandAlternatives(j int) (copyCount int) {
	q := c.query
	for k := j; k <= j+copyCount; k++ {
		for {
			state := &c.states[k]
			step := &q.steps[state.stepIndex]
			if step.armPredID != 0 {
				if !c.armMatches(state, step.armPredID) {
					state.dead = true
					break
				}
				state.stepIndex++
				continue
			}
			if step.alternativeIndex == NoStep {
				break
			}
			if step.isDeadEnd {
				state.stepIndex = step.alternativeIndex
				continue
			}
			if step.isPassThrough {
				state.stepIndex++
			}
			if !(step.alternativeIsSkip && step.isLastChild && c.nodeStatus().HasLaterNamedSiblings) && c.copyState(k) {
				copyCount++
				other := &c.states[k+1]
				other.stepIndex = step.alternativeIndex
				if step.isPassThrough {
					other.seekingImmediateMatch = true
				}
				if step.alternativeIsSkip {
					if !step.isImmediate {
						other.skippedQuantifier = q.steps[step.alternativeIndex].depth == step.depth
					} else if q.steps[c.states[k].stepIndex-1].depth < step.depth {
						other.seekingImmediateMatch = true
					}
				}
			}
			if !step.isPassThrough {
				break
			}
		}
	}
	return copyCount
}

// settleStates orders the states by their captures (C/query.c:4514), drops each state
// that another one covers, and finishes those that are done (C/query.c:4516-4630).
//
// What it does depends on the states alone. So after a run that left them as they were,
// it has nothing to do until one of them changes.
func (c *GenericCursor[N, TC]) settleStates() (didMatch bool) {
	if !c.unsettled {
		return false
	}
	for i := range c.states {
		c.states[i].hasInProgressAlternatives = false
	}
	c.unsettled = c.sortStatesByCapture()

	q := c.query
	var dedupChecks uint32
	lastPattern := uint32(math.MaxUint32)
	for j := 0; j < len(c.states); j++ {
		if c.states[j].dead {
			c.eraseState(j)
			j--
			continue
		}
		if pattern := uint32(c.states[j].patternIndex); pattern != lastPattern {
			lastPattern = pattern
			dedupChecks = 0
		}

		didRemove := false
		for k := j + 1; k < len(c.states); k++ {
			state, other := &c.states[j], &c.states[k]
			if other.startDepth != state.startDepth || other.patternIndex != state.patternIndex {
				break
			}
			if c.workBudget > 0 || c.attemptWorkBudget > 0 {
				dedupChecks++
				if dedupChecks&15 == 0 {
					c.unsettled = true // a skipped run would not count this work
					if !c.chargeWork(1) || !c.chargeAttemptWork(state.patternIndex, 1) {
						break
					}
				}
			}

			stateCaps, otherCaps := c.pool.get(state.captureListID), c.pool.get(other.captureListID)
			if len(stateCaps) > 0 && len(otherCaps) > 0 && otherCaps[0].StartByte >= stateCaps[len(stateCaps)-1].EndByte {
				break
			}

			leftContainsRight, rightContainsLeft := c.compareCaptures(state, other)
			if leftContainsRight {
				if state.stepIndex == other.stepIndex && (other.seekingImmediateMatch || !state.seekingImmediateMatch) {
					c.pool.release(other.captureListID)
					c.eraseState(k)
					k--
					continue
				}
				other.hasInProgressAlternatives = true
			}
			if rightContainsLeft {
				if state.stepIndex == other.stepIndex && (state.seekingImmediateMatch || !other.seekingImmediateMatch) {
					c.pool.release(state.captureListID)
					c.eraseState(j)
					j--
					didRemove = true
					break
				}
				state.hasInProgressAlternatives = true
			}
		}
		if c.halted {
			return didMatch
		}
		if didRemove || q.steps[c.states[j].stepIndex].depth != DoneDepth || c.states[j].hasInProgressAlternatives {
			continue
		}
		if uint32(c.states[j].startDepth) == c.depth { // C has the matches in here among the states
			c.keepHere(uint32(c.states[j].patternIndex))
		}
		c.pushFinishedState(c.states[j])
		c.eraseState(j)
		didMatch = true
		j--
	}

	c.deepest = 0
	for i := range c.states {
		c.deepest = max(c.deepest, c.waitDepth(&c.states[i]))
	}
	return didMatch
}

// forget lets the tree cursor drop the nodes that only dead states and returned matches
// captured, so that what it keeps does not grow with the number of matches.
func (c *GenericCursor[N, TC]) forget() {
	c.live = c.live[:0]
	for id := range c.pool.slots {
		if c.pool.slots[id].active && len(c.pool.lists[id]) != 0 {
			c.live = append(c.live, c.pool.lists[id])
		}
	}
	kept := c.treeCursor.Forget(c.live)
	clear(c.live)
	c.captured, c.forgetAt = 0, max(cursorMinCapturesToForget, kept)
}

// NextMatch is C ts_query_cursor_next_match (C/query.c:4652-4694).
func (c *GenericCursor[N, TC]) NextMatch() (match GenericMatch[N], ok bool) {
	ok = c.Next(&match)
	return match, ok
}

// Next is NextMatch for a caller that has room for the match. If there is none, it leaves
// *match alone.
func (c *GenericCursor[N, TC]) Next(match *GenericMatch[N]) bool {
	for len(c.finishedStates) == 0 {
		if c.nextHere < len(c.here) {
			found := c.here[c.nextHere]
			c.nextHere++
			match.ID, match.PatternIndex, match.StateSerial = c.nextStateID, found.patternIndex, 0
			match.Captures = nil
			if step := &c.query.steps[found.stepIndex]; step.captureIDs[0] != NoStep {
				match.Captures = c.appendHere(c.hereCaps[:0], step, c.treeCursor.Here())
			}
			c.nextStateID++
			return true
		}
		if !c.advance(false) {
			return false
		}
		if c.sharing {
			c.splitFinished()
		}
	}
	if c.finishedStatesHeapSize > 0 {
		c.heapifyFinishedStates()
	}

	stateIndex := uint32(0)
	if c.finishedStatesHeapSize > 0 {
		for i := uint32(1); int(i) < len(c.finishedStates); i++ {
			if c.finishedStates[i].heapInsertOrder < c.finishedStates[stateIndex].heapInsertOrder {
				stateIndex = i
			}
		}
	}

	state := &c.finishedStates[stateIndex]
	if state.id == math.MaxUint32 {
		state.id = c.nextStateID
		c.nextStateID++
	}
	match.ID, match.PatternIndex = state.id, state.patternIndex
	match.Captures, match.StateSerial = c.pool.get(state.captureListID), c.pool.serial(state.captureListID)
	c.pool.release(state.captureListID)
	if c.finishedStatesHeapSize > 0 {
		c.finishedStateErase(stateIndex)
		c.finishedStatesHeapSize = uint32(len(c.finishedStates))
	} else {
		c.finishedStates = append(c.finishedStates[:0], c.finishedStates[1:]...)
	}
	return true
}

// RemoveMatch is C ts_query_cursor_remove_match (C/query.c:4696-4734).
func (c *GenericCursor[N, TC]) RemoveMatch(matchID uint32) {
	if c.finishedStatesHeapSize > 0 {
		c.heapifyFinishedStates()
	}

	for i := range c.finishedStates {
		if c.finishedStates[i].id == matchID {
			c.pool.release(c.finishedStates[i].captureListID)
			if c.finishedStatesHeapSize > 0 {
				c.finishedStateErase(uint32(i))
				c.finishedStatesHeapSize = uint32(len(c.finishedStates))
			} else {
				copy(c.finishedStates[i:], c.finishedStates[i+1:])
				c.finishedStates = c.finishedStates[:len(c.finishedStates)-1]
			}
			return
		}
	}

	for i := range c.states {
		if c.states[i].id == matchID {
			c.pool.release(c.states[i].captureListID)
			c.eraseState(i)
			return
		}
	}
}

// RemoveStartedMatches removes every match that NextCapture has returned a
// capture from, finished or not, and releases its capture list, so that a
// following NextMatch starts after them. It has no C counterpart: C's
// ts_query_cursor_next_match returns such a match again with all of its
// captures (C/query.c:4652-4694). A match has an id only after NextCapture or
// NextMatch returned it (C/query.c:4677, 4832), and NextMatch removes the
// match it returns, so an assigned id marks a match that NextCapture started.
func (c *GenericCursor[N, TC]) RemoveStartedMatches() {
	if c.finishedStatesHeapSize > 0 {
		c.heapifyFinishedStates()
	}
	kept := c.finishedStates[:0]
	for _, st := range c.finishedStates {
		if st.id != math.MaxUint32 {
			c.pool.release(st.captureListID)
			continue
		}
		kept = append(kept, st)
	}
	removed := len(kept) != len(c.finishedStates)
	c.finishedStates = kept
	if removed && c.finishedStatesHeapSize > 0 {
		c.finishedStatesHeapSize = 0
		c.heapifyFinishedStates()
	}
	for i := 0; i < len(c.states); {
		if c.states[i].id != math.MaxUint32 {
			c.pool.release(c.states[i].captureListID)
			c.eraseState(i)
			continue
		}
		i++
	}
}

// NextCapture is C ts_query_cursor_next_capture (C/query.c:4736-4872).
func (c *GenericCursor[N, TC]) NextCapture() (GenericMatch[N], uint32, bool) {
	c.splitStates()
	for {
		c.keepHere(math.MaxUint32)
		c.heapifyFinishedStates()

		firstUnfinishedIdx, firstUnfinishedByte, firstUnfinishedPat, firstUnfinishedDefinite, foundUnfinished :=
			c.firstInProgressCapture(true)

		hasFinished := false

		for len(c.finishedStates) > 0 {
			state := &c.finishedStates[0]
			captures := c.pool.get(state.captureListID)
			if uint64(state.consumedCaptureCount) >= uint64(len(captures)) {
				c.pool.release(state.captureListID)
				c.finishedStatePop()
				c.finishedStatesHeapSize = uint32(len(c.finishedStates))
				continue
			}

			capture := &captures[state.consumedCaptureCount]
			if c.precedesRange(capture) || c.followsRange(capture) {
				state.consumedCaptureCount++
				c.finishedStateSiftDown(0)
				continue
			}

			if capture.StartByte < firstUnfinishedByte ||
				(capture.StartByte == firstUnfinishedByte && uint32(state.patternIndex) < firstUnfinishedPat) {
				hasFinished = true
			}
			break
		}

		var state *queryState
		fromFinished := false
		if hasFinished {
			state = &c.finishedStates[0]
			fromFinished = true
		} else if firstUnfinishedDefinite {
			state = &c.states[firstUnfinishedIdx]
		}

		if state != nil {
			if state.id == math.MaxUint32 {
				state.id = c.nextStateID
				c.nextStateID++
			}
			capIdx := state.consumedCaptureCount
			match := GenericMatch[N]{
				ID:           state.id,
				PatternIndex: state.patternIndex,
				Captures:     c.pool.get(state.captureListID),
				StateSerial:  c.pool.serial(state.captureListID),
			}
			state.consumedCaptureCount++
			if fromFinished {
				c.finishedStateSiftDown(0)
			}
			return match, capIdx, true
		}

		if c.pool.isEmpty() && foundUnfinished {
			c.pool.release(c.states[firstUnfinishedIdx].captureListID)
			c.eraseState(int(firstUnfinishedIdx))
		}

		if !c.advance(true) && len(c.finishedStates) == 0 {
			return GenericMatch[N]{}, 0, false
		}
	}
}

// MatchRecord converts a match returned by c into an L3 Match record.
func (c *GenericCursor[N, TC]) MatchRecord(m GenericMatch[N]) Match {
	rec := Match{
		Pattern:  int(m.PatternIndex),
		Captures: make([]Capture, 0, len(m.Captures)),
	}
	for _, cap := range m.Captures {
		rec.Captures = append(rec.Captures, c.CaptureRecord(cap))
	}
	return rec
}

// CaptureRecord converts a capture into a Capture record.
func (c *GenericCursor[N, TC]) CaptureRecord(cap GenericCapture[N]) Capture {
	typ := c.treeCursor.NodeType(cap.Node)
	if typ == "\\0" || typ == "\x00" {
		typ = ""
	}
	return Capture{
		Name:      c.query.CaptureNameForID(uint32(cap.Index)),
		Type:      typ,
		Named:     c.treeCursor.NodeIsNamed(cap.Node),
		StartByte: cap.StartByte,
		EndByte:   cap.EndByte,
	}
}
