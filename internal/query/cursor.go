package query

import (
	"math"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

const (
	captureListNone           uint32 = math.MaxUint32 // CAPTURE_LIST_NONE (C/query.c:357)
	workPerQueryCallbackCheck uint32 = 1000           // WORK_PER_QUERY_CALLBACK_CHECK (C/query.c:362)
)

var pointMax = Point{Row: math.MaxUint32, Column: math.MaxUint32}

type bytePointRange struct {
	startPoint Point
	endPoint   Point
	startByte  uint32
	endByte    uint32
}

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
func rangeIntersects(a, b *bytePointRange) bool {
	isEmpty := a.startByte == a.endByte
	return (a.endByte > b.startByte || (isEmpty && a.endByte == b.startByte)) &&
		(pointGT(a.endPoint, b.startPoint) || (isEmpty && a.endPoint == b.startPoint)) &&
		a.startByte < b.endByte &&
		pointLT(a.startPoint, b.endPoint)
}

// rangeWithin is C range_within (C/query.c:4020-4027).
func rangeWithin(a, b *bytePointRange) bool {
	return a.startByte >= b.startByte &&
		pointGTE(a.startPoint, b.startPoint) &&
		a.endByte <= b.endByte &&
		pointLTE(a.endPoint, b.endPoint)
}

// GenericCapture is one captured node of type N (C TSQueryCapture).
type GenericCapture[N comparable] struct {
	Node  N
	Index uint16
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
	// C/query.c:3925-3948), 0 when the match holds no capture list.
	StateSerial uint64
}

// NodeCapture is one captured ccore.Node value (C TSQueryCapture).
type NodeCapture = GenericCapture[ccore.Node]

// NodeMatch is one finished or streaming match returned by Cursor
// (C TSQueryMatch).
type NodeMatch = GenericMatch[ccore.Node]

// Counters records deterministic execution counters for one Cursor.Exec run.
type Counters struct {
	NodesEntered          uint64
	StatesCreated         uint64
	StatesSplit           uint64
	StatesDroppedNoMatch  uint64
	StatesDroppedLeave    uint64
	StatesDroppedShorter  uint64
	StatesDroppedDead     uint64
	StatesDroppedLimit    uint64
	FinishesDeferred      uint64
	PeakLiveStates        uint64
	CaptureListsAllocated uint64
	MatchesFinished       uint64
}

// CursorState is passed to CursorOptions.ProgressCallback (C TSQueryCursorState).
type CursorState struct {
	CurrentByteOffset uint32
}

// CursorOptions configures progress callbacks for ExecWithOptions
// (C TSQueryCursorOptions).
type CursorOptions struct {
	ProgressCallback func(CursorState) bool
}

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
// When clearEntries is false (used by (*Cursor).ClearTree, where N is the
// pointer-free value type ccore.Node), retained slices are resliced to length 0
// without zeroing their backing arrays so a previously returned Match.Captures
// slice remains readable until the next NextMatch, NextCapture, RemoveMatch, or
// Exec call on the cursor.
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
func (p *captureListPool[N]) acquire(allocated *uint64) uint32 {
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
	*allocated++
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
	includedRange          bytePointRange
	containingRange        bytePointRange
	nextStateID            uint32
	nextFinishedStateID    uint32
	progressCallback       func(CursorState) bool
	armPredFilter          func(armPredID uint16, captures []GenericCapture[N]) bool
	workCount              uint32
	workBudget             uint64
	workUsed               uint64
	attemptWorkBudget      uint64
	patternAttemptWork     []uint64
	patternLiveStates      []uint32
	onVisibleNode          bool
	ascending              bool
	halted                 bool
	didExceedMatchLimit    bool
	counters               Counters
}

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
	c.includedRange = bytePointRange{
		startPoint: Point{0, 0},
		endPoint:   pointMax,
		startByte:  0,
		endByte:    math.MaxUint32,
	}
	c.containingRange = bytePointRange{
		startPoint: Point{0, 0},
		endPoint:   pointMax,
		startByte:  0,
		endByte:    math.MaxUint32,
	}
	c.maxStartDepth = math.MaxUint32
}

// Cursor executes compiled Queries directly over ccore.NodeReader value nodes
// (C TSQueryCursor, C/query.c:329-352). Reuse a Cursor across calls to avoid
// heap allocations during traversal.
type Cursor struct {
	GenericCursor[ccore.Node, *ccoreTreeCursor]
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

// ExecWithOptions is C ts_query_cursor_exec_with_options (C/query.c:3530-3543).
func (c *Cursor) ExecWithOptions(q *Query, reader ccore.NodeReader, node ccore.Node, opts CursorOptions) {
	c.Exec(q, reader, node)
	c.progressCallback = opts.ProgressCallback
}

const (
	// Keep retention cutoffs on par with coreFactWalk (~256-416 KiB) so normal
	// files (e.g. a 500-function Go source) reuse scratch with zero churn while
	// oversized large-file bursts are dropped on ClearTree.
	cursorMaxRetainedOccNodes       = 32768 // 256 KiB of occStep (8 B each)
	cursorMaxRetainedStack          = 256   // ~10 KiB of treeCursorEntry (40 B each)
	cursorMaxRetainedStates         = 256   // ~6 KiB per state slice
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
	c.progressCallback = nil
	c.armPredFilter = nil
	c.workBudget = 0
	c.workUsed = 0
	c.workCount = 0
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
	c.didExceedMatchLimit = false
	c.halted = false
	c.maxStartDepth = math.MaxUint32
	c.includedRange = bytePointRange{
		startPoint: Point{0, 0},
		endPoint:   pointMax,
		startByte:  0,
		endByte:    math.MaxUint32,
	}
	c.containingRange = bytePointRange{
		startPoint: Point{0, 0},
		endPoint:   pointMax,
		startByte:  0,
		endByte:    math.MaxUint32,
	}
	c.pool.maxCaptureListCount = math.MaxUint32
	c.pool.trim(cursorMaxRetainedCaptureLists, cursorMaxRetainedCaptureListCap, false)
	c.tc.reader = ccore.NodeReader{}
	c.tc.lang = nil
	c.tc.rootAlias = 0
	c.tc.rootMask = 0
	if cap(c.tc.stack) > cursorMaxRetainedStack {
		c.tc.stack = nil
	} else {
		c.tc.stack = c.tc.stack[:0]
	}
	if cap(c.tc.occNodes) > cursorMaxRetainedOccNodes {
		c.tc.occNodes = nil
	} else {
		c.tc.occNodes = c.tc.occNodes[:0]
	}
}

// OccurrenceParent returns the recorded parent occurrence ID and visible-child
// ordinal of node under this cursor, or ok=false when node has no recorded
// occurrence identity.
func (c *Cursor) OccurrenceParent(node ccore.Node) (parentOccID, ord uint32, ok bool) {
	if c == nil || node.Ordinal == 0 || int(node.Ordinal) >= len(c.tc.occNodes) {
		return 0, 0, false
	}
	step := c.tc.occNodes[node.Ordinal]
	return step.parent, step.ord, true
}

// OccurrencePath appends the visible-child ordinal path from the cursor's
// Exec start node down to node, returning ok=true when node carries a recorded
// occurrence identity from this cursor.
func (c *Cursor) OccurrencePath(node ccore.Node, dst []uint32) ([]uint32, bool) {
	if c == nil || node.Ordinal == 0 || int(node.Ordinal) >= len(c.tc.occNodes) {
		return dst, false
	}
	base := len(dst)
	for cur := node.Ordinal; cur != 0; cur = c.tc.occNodes[cur].parent {
		dst = append(dst, c.tc.occNodes[cur].ord)
	}
	for i, j := base, len(dst)-1; i < j; i, j = i+1, j-1 {
		dst[i], dst[j] = dst[j], dst[i]
	}
	return dst, true
}

// Counters returns deterministic counters for the most recent Exec run.
func (c *GenericCursor[N, TC]) Counters() Counters { return c.counters }

// DidExceedMatchLimit is C ts_query_cursor_did_exceed_match_limit (C/query.c:3463).
func (c *GenericCursor[N, TC]) DidExceedMatchLimit() bool { return c.didExceedMatchLimit }

// MatchLimit is C ts_query_cursor_match_limit (C/query.c:3467).
func (c *GenericCursor[N, TC]) MatchLimit() uint32 { return c.pool.maxCaptureListCount }

// SetMatchLimit is C ts_query_cursor_set_match_limit (C/query.c:3471).
func (c *GenericCursor[N, TC]) SetMatchLimit(limit uint32) { c.pool.maxCaptureListCount = limit }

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
	c.includedRange.startByte = startByte
	c.includedRange.endByte = endByte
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
	c.includedRange.startPoint = startPoint
	c.includedRange.endPoint = endPoint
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
	c.containingRange.startByte = startByte
	c.containingRange.endByte = endByte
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
	c.containingRange.startPoint = startPoint
	c.containingRange.endPoint = endPoint
	return true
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
	c.workCount = 0
	c.workUsed = 0
	c.initPatternAttemptBuffers()
	c.progressCallback = nil
	c.armPredFilter = nil
	c.counters = Counters{}
}

// ExecWithOptions is C ts_query_cursor_exec_with_options (C/query.c:3530-3543).
func (c *GenericCursor[N, TC]) ExecWithOptions(q *Query, tc TC, empty bool, opts CursorOptions) {
	c.Exec(q, tc, empty)
	c.progressCallback = opts.ProgressCallback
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
	aByte := c.treeCursor.NodeStartByte(aCaps[a.consumedCaptureCount].Node)
	bByte := c.treeCursor.NodeStartByte(bCaps[b.consumedCaptureCount].Node)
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
	c.counters.MatchesFinished++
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
		node := captures[state.consumedCaptureCount].Node
		if c.treeCursor.NodeEndByte(node) <= c.includedRange.startByte ||
			pointLTE(c.treeCursor.NodeEndPoint(node), c.includedRange.startPoint) {
			state.consumedCaptureCount++
			i--
			continue
		}
		nodeStartByte := c.treeCursor.NodeStartByte(node)
		if !found || nodeStartByte < byteOffset ||
			(nodeStartByte == byteOffset && uint32(state.patternIndex) < patternIdx) {
			step := &c.query.steps[state.stepIndex]
			if wantDefinite {
				isDefinite = step.rootPatternGuaranteed && !step.isImmediate
			} else if step.rootPatternGuaranteed {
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

// compareNodes is C ts_query_cursor__compare_nodes (C/query.c:3670-3682).
func (c *GenericCursor[N, TC]) compareNodes(left, right N) int {
	if !c.treeCursor.SameNode(left, right) {
		ls := c.treeCursor.NodeStartByte(left)
		rs := c.treeCursor.NodeStartByte(right)
		if ls < rs {
			return -1
		}
		if ls > rs {
			return 1
		}
		le := c.treeCursor.NodeEndByte(left)
		re := c.treeCursor.NodeEndByte(right)
		if le > re {
			return -1
		}
		if le < re {
			return 1
		}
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
				left := leftCaps[i]
				right := rightCaps[j]
				if c.treeCursor.SameNode(left.Node, right.Node) && left.Index == right.Index {
					i++
					j++
				} else {
					switch c.compareNodes(left.Node, right.Node) {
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
	return c.treeCursor.NodeStartByte(aCaps[0].Node) < c.treeCursor.NodeStartByte(bCaps[0].Node)
}

// sortStatesByCapture is C ts_query_cursor__sort_states_by_capture (C/query.c:3764-3780).
func (c *GenericCursor[N, TC]) sortStatesByCapture() {
	states := c.states
	for i := 1; i < len(states); i++ {
		if !c.statePrecedes(&states[i], &states[i-1]) {
			continue
		}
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
	c.onPatternStateAdded(pattern.patternIndex)
	c.counters.StatesCreated++
	if uint64(len(c.states)) > c.counters.PeakLiveStates {
		c.counters.PeakLiveStates = uint64(len(c.states))
	}
}

// prepareToCapture is C ts_query_cursor__prepare_to_capture (C/query.c:3848-3893).
func (c *GenericCursor[N, TC]) prepareToCapture(state *queryState, stateIndexToPreserve uint32) (uint32, bool) {
	if state.captureListID == captureListNone {
		state.captureListID = c.pool.acquire(&c.counters.CaptureListsAllocated)
		if state.captureListID == captureListNone {
			c.didExceedMatchLimit = true
			stateIdx, _, _, _, found := c.firstInProgressCapture(false)
			if found && stateIdx != stateIndexToPreserve {
				other := &c.states[stateIdx]
				state.captureListID = other.captureListID
				other.captureListID = captureListNone
				other.dead = true
				c.counters.StatesDroppedLimit++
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

// captureNode is C ts_query_cursor__capture (C/query.c:3895-3920).
func (c *GenericCursor[N, TC]) captureNode(stateIdx int, step *queryStep, node N) {
	c.captureNodeWithMaxCaptures(stateIdx, step, node, math.MaxUint32)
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
func (c *GenericCursor[N, TC]) captureNodeWithMaxCaptures(stateIdx int, step *queryStep, node N, maxCaptures uint64) {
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
		list = append(list, GenericCapture[N]{Node: node, Index: capID})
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
	c.onPatternStateAdded(state.patternIndex)
	c.counters.StatesSplit++
	if uint64(len(c.states)) > c.counters.PeakLiveStates {
		c.counters.PeakLiveStates = uint64(len(c.states))
	}
	return true
}

func (c *GenericCursor[N, TC]) eraseState(idx int) {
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
		if sym, isRep := c.treeCursor.CurrentSubtreeIsRepetition(); isRep {
			return containsSortedUint16(c.query.repeatSymbolsWithRootlessPatterns, sym)
		}
		return true
	}
	return false
}

// advance is C ts_query_cursor__advance (C/query.c:4033-4650).
func (c *GenericCursor[N, TC]) advance(stopOnDefiniteStep bool) bool {
	didMatch := false
	q := c.query

	for {
		if c.halted {
			for len(c.states) > 0 {
				last := c.states[len(c.states)-1]
				c.states = c.states[:len(c.states)-1]
				c.onPatternStateRemoved(last.patternIndex)
				c.pool.release(last.captureListID)
			}
		}

		if didMatch || c.halted {
			return didMatch
		}

		// Progress callback and work-budget check (C/query.c:4051-4065).
		liveStates := uint32(len(c.states))
		if liveStates > 0 && !c.chargeWork(uint64(liveStates)) {
			continue
		}
		c.workCount += uint32(1) + liveStates
		if c.workCount >= workPerQueryCallbackCheck {
			c.workCount = 0
			if c.progressCallback != nil {
				offset := c.treeCursor.NodeStartByte(c.treeCursor.CurrentNode())
				if c.progressCallback(CursorState{CurrentByteOffset: offset}) {
					c.halted = true
					continue
				}
			}
		}

		if c.ascending {
			// Leave the current node (C/query.c:4068-4143).
			if c.onVisibleNode {
				deletedCount := 0
				n := len(c.states)
				for i := 0; i < n; i++ {
					state := c.states[i]
					step := &q.steps[state.stepIndex]
					if step.depth == DoneDepth && (uint32(state.startDepth) > c.depth || c.depth == 0) {
						c.pushFinishedState(state)
						c.onPatternStateRemoved(state.patternIndex)
						didMatch = true
						deletedCount++
					} else if step.depth != DoneDepth && uint32(state.startDepth)+uint32(step.depth) > c.depth {
						c.pool.release(state.captureListID)
						c.onPatternStateRemoved(state.patternIndex)
						c.counters.StatesDroppedLeave++
						deletedCount++
					} else if deletedCount > 0 {
						c.states[i-deletedCount] = state
					}
				}
				c.states = c.states[:n-deletedCount]
			}

			switch c.treeCursor.GotoNextSiblingInternal() {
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
			default:
				if c.treeCursor.GotoParent() {
					c.depth--
				} else {
					c.halted = true
				}
			}
		} else {
			// Enter a new node (C/query.c:4146-4648).
			node := c.treeCursor.CurrentNode()
			parentNode := c.treeCursor.ParentNode()

			parentIntersectsRange := c.treeCursor.IsNull(parentNode)
			if !parentIntersectsRange {
				parentRange := bytePointRange{
					startPoint: c.treeCursor.NodeStartPoint(parentNode),
					endPoint:   c.treeCursor.NodeEndPoint(parentNode),
					startByte:  c.treeCursor.NodeStartByte(parentNode),
					endByte:    c.treeCursor.NodeEndByte(parentNode),
				}
				parentIntersectsRange = rangeIntersects(&parentRange, &c.includedRange)
			}
			nodeRange := bytePointRange{
				startPoint: c.treeCursor.NodeStartPoint(node),
				endPoint:   c.treeCursor.NodeEndPoint(node),
				startByte:  c.treeCursor.NodeStartByte(node),
				endByte:    c.treeCursor.NodeEndByte(node),
			}
			nodeIntersectsRange := parentIntersectsRange && rangeIntersects(&nodeRange, &c.includedRange)
			nodeIntersectsContainingRange := rangeIntersects(&nodeRange, &c.containingRange)
			nodeWithinContainingRange := rangeWithin(&nodeRange, &c.containingRange)

			if nodeWithinContainingRange && c.onVisibleNode {
				c.counters.NodesEntered++
				symbol := c.treeCursor.NodeSymbol(node)
				isNamed := c.treeCursor.NodeIsNamed(node)
				isMissing := c.treeCursor.NodeIsMissing(node)
				status := c.treeCursor.CurrentStatus()

				nodeIsError := symbol == symError
				parentIsError := !c.treeCursor.IsNull(parentNode) && c.treeCursor.NodeSymbol(parentNode) == symError

				// Wildcard-root patterns (C/query.c:4206-4225).
				if !nodeIsError {
					for i := uint32(0); i < uint32(q.wildcardRootPatternCount); i++ {
						pat := &q.patternMap[i]
						step := &q.steps[pat.stepIndex]
						startDepth := c.depth - uint32(step.depth)
						var rangeOK bool
						if pat.isRooted {
							rangeOK = nodeIntersectsRange
						} else {
							rangeOK = parentIntersectsRange && !parentIsError
						}
						if rangeOK &&
							(step.field == 0 || status.FieldID == step.field) &&
							(step.supertypeSymbol == 0 || status.HasAnySupertype()) &&
							startDepth <= c.maxStartDepth {
							c.addState(pat)
							if c.halted {
								break
							}
						}
					}
				}

				// Symbol-matched root patterns (C/query.c:4228-4253).
				if !c.halted && symbol != SymNeverMatch {
					if idx, found := q.patternMapSearch(symbol); found {
						for int(idx) < len(q.patternMap) {
							pat := &q.patternMap[idx]
							step := &q.steps[pat.stepIndex]
							if step.symbol != symbol {
								break
							}
							startDepth := c.depth - uint32(step.depth)
							var rangeOK bool
							if pat.isRooted {
								rangeOK = nodeIntersectsRange
							} else {
								rangeOK = parentIntersectsRange && !parentIsError
							}
							if rangeOK &&
								(step.field == 0 || status.FieldID == step.field) &&
								startDepth <= c.maxStartDepth {
								c.addState(pat)
								if c.halted {
									break
								}
							}
							idx++
						}
					}
				}
				if c.halted {
					continue
				}

				// Advance all in-progress states (C/query.c:4256-4510).
				for j := 0; j < len(c.states); {
					copyCount := 0
					state := &c.states[j]
					step := &q.steps[state.stepIndex]
					state.hasInProgressAlternatives = false

					if step.armPredID != 0 {
						if c.armPredFilter != nil && !c.armPredFilter(step.armPredID, c.pool.get(state.captureListID)) {
							c.pool.release(state.captureListID)
							c.eraseState(j)
							continue
						}
						state.stepIndex++
						for {
							ns := &q.steps[state.stepIndex]
							if ns.armPredID != 0 {
								if c.armPredFilter != nil && !c.armPredFilter(ns.armPredID, c.pool.get(state.captureListID)) {
									c.pool.release(state.captureListID)
									state.captureListID = captureListNone
									state.dead = true
									break
								}
								state.stepIndex++
								continue
							}
							if ns.isDeadEnd && ns.alternativeIndex != NoStep {
								state.stepIndex = ns.alternativeIndex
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

					var nodeDoesMatch bool
					if step.symbol == wildcardSymbol {
						if step.isMissing {
							nodeDoesMatch = isMissing
						} else {
							nodeDoesMatch = !nodeIsError && (isNamed || !step.isNamed)
						}
					} else {
						nodeDoesMatch = symbol != SymNeverMatch && step.symbol != SymNeverMatch && symbol == step.symbol && (!step.isMissing || isMissing)
					}

					laterSiblingCanMatch := status.HasLaterSiblings
					if (step.isImmediate && isNamed && !state.skippedQuantifier) || state.seekingImmediateMatch {
						laterSiblingCanMatch = false
					}
					if step.isLastChild && status.HasLaterNamedSiblings {
						nodeDoesMatch = false
					}
					if step.supertypeSymbol != 0 && !status.HasSupertype(step.supertypeSymbol) {
						nodeDoesMatch = false
					}
					if step.field != 0 {
						if step.field == status.FieldID {
							if !status.CanHaveLaterSiblingsWithThisField {
								laterSiblingCanMatch = false
							}
						} else {
							nodeDoesMatch = false
						}
					}
					if step.negatedFieldListID != 0 {
						for nfIdx := int(step.negatedFieldListID); nfIdx < len(q.negatedFields); nfIdx++ {
							nfID := q.negatedFields[nfIdx]
							if nfID == 0 {
								break
							}
							if c.treeCursor.HasChildWithField(node, nfID) {
								nodeDoesMatch = false
								break
							}
						}
					}

					if !nodeDoesMatch {
						if !laterSiblingCanMatch {
							c.pool.release(state.captureListID)
							c.eraseState(j)
							c.counters.StatesDroppedNoMatch++
							continue
						}
						j++
						continue
					}

					// Split state for later siblings if step has captures or is fallible
					// (C/query.c:4345-4357).
					if laterSiblingCanMatch && (step.containsCaptures || q.stepIsFallible(state.stepIndex)) {
						if c.copyState(j) {
							copyCount++
						}
					}

					// Capture skipped wildcard parent if needed (C/query.c:4362-4387).
					if c.states[j].needsParent {
						if c.treeCursor.IsNull(parentNode) {
							c.states[j].dead = true
						} else {
							c.states[j].needsParent = false
							skippedIdx := int(c.states[j].stepIndex)
							for {
								skippedIdx--
								s := &q.steps[skippedIdx]
								if !s.isDeadEnd && !s.isPassThrough && s.armPredID == 0 && s.depth == 0 {
									break
								}
							}
							skippedStep := &q.steps[skippedIdx]
							if skippedStep.captureIDs[0] != NoStep {
								c.captureNode(j, skippedStep, parentNode)
							}
						}
					}

					// Capture current node (C/query.c:4390-4392).
					if step.captureIDs[0] != NoStep {
						c.captureNode(j, step, node)
					}

					if c.states[j].dead {
						c.eraseState(j)
						c.counters.StatesDroppedDead++
						j += copyCount
						continue
					}

					// Advance to next step (C/query.c:4401-4427).
					c.states[j].stepIndex++
					nextStep := &q.steps[c.states[j].stepIndex]
					if step.symbol == wildcardSymbol && !step.isNamed && nextStep.isImmediate {
						c.states[j].seekingImmediateMatch = true
					} else {
						c.states[j].seekingImmediateMatch = false
					}
					c.states[j].skippedQuantifier = false
					if stopOnDefiniteStep && nextStep.rootPatternGuaranteed {
						didMatch = true
					}

					// Expand alternatives, dead ends, arm-predicate checks, and pass-throughs
					// (C/query.c:4432-4509).
					endIndex := j + 1
					for k := j; k < endIndex; k++ {
						origK := k
						childStep := &q.steps[c.states[origK].stepIndex]
						if childStep.armPredID != 0 {
							if c.armPredFilter != nil && !c.armPredFilter(childStep.armPredID, c.pool.get(c.states[origK].captureListID)) {
								c.pool.release(c.states[origK].captureListID)
								c.states[origK].captureListID = captureListNone
								c.states[origK].dead = true
								continue
							}
							c.states[origK].stepIndex++
							k--
							continue
						}
						if childStep.alternativeIndex != NoStep {
							if childStep.isDeadEnd {
								c.states[origK].stepIndex = childStep.alternativeIndex
								k--
								continue
							}
							if childStep.isPassThrough {
								c.states[origK].stepIndex++
								k--
							}
							if childStep.alternativeIsSkip && childStep.isLastChild && status.HasLaterNamedSiblings {
								continue
							}
							if c.copyState(origK) {
								endIndex++
								copyCount++
								copyIdx := origK + 1
								c.states[copyIdx].stepIndex = childStep.alternativeIndex
								if childStep.isPassThrough {
									c.states[copyIdx].seekingImmediateMatch = true
								}
								if childStep.alternativeIsSkip {
									if !childStep.isImmediate {
										skipTarget := &q.steps[childStep.alternativeIndex]
										c.states[copyIdx].skippedQuantifier = skipTarget.depth == childStep.depth
									} else if q.steps[c.states[origK].stepIndex-1].depth < childStep.depth {
										c.states[copyIdx].seekingImmediateMatch = true
									}
								}
							}
						}
					}

					j += 1 + copyCount
					if c.halted {
						break
					}
				}
				if c.halted {
					continue
				}

				// Stable-sort states by capture position (C/query.c:4514).
				c.sortStatesByCapture()

				// Longest-match dedup + pattern finish pass (C/query.c:4516-4630).
				var dedupChecks uint32
				lastDedupPat := uint32(math.MaxUint32)
				for j := 0; j < len(c.states); j++ {
					if c.states[j].dead {
						c.eraseState(j)
						c.counters.StatesDroppedDead++
						j--
						continue
					}
					if uint32(c.states[j].patternIndex) != lastDedupPat {
						lastDedupPat = uint32(c.states[j].patternIndex)
						dedupChecks = 0
					}

					didRemove := false
					for k := j + 1; k < len(c.states); k++ {
						state := &c.states[j]
						other := &c.states[k]
						if other.startDepth != state.startDepth || other.patternIndex != state.patternIndex {
							break
						}
						if c.workBudget > 0 || c.attemptWorkBudget > 0 {
							dedupChecks++
							if dedupChecks&15 == 0 {
								if !c.chargeWork(1) || !c.chargeAttemptWork(state.patternIndex, 1) {
									break
								}
							}
						}

						stateCaps := c.pool.get(state.captureListID)
						otherCaps := c.pool.get(other.captureListID)
						if len(stateCaps) > 0 && len(otherCaps) > 0 &&
							c.treeCursor.NodeStartByte(otherCaps[0].Node) >= c.treeCursor.NodeEndByte(stateCaps[len(stateCaps)-1].Node) {
							break
						}

						leftContainsRight, rightContainsLeft := c.compareCaptures(state, other)
						if leftContainsRight {
							if state.stepIndex == other.stepIndex &&
								(other.seekingImmediateMatch || !state.seekingImmediateMatch) {
								c.pool.release(other.captureListID)
								c.eraseState(k)
								c.counters.StatesDroppedShorter++
								k--
								continue
							}
							c.states[k].hasInProgressAlternatives = true
						}
						if rightContainsLeft {
							if state.stepIndex == other.stepIndex &&
								(state.seekingImmediateMatch || !other.seekingImmediateMatch) {
								c.pool.release(state.captureListID)
								c.eraseState(j)
								c.counters.StatesDroppedShorter++
								j--
								didRemove = true
								break
							}
							c.states[j].hasInProgressAlternatives = true
						}
					}
					if c.halted {
						break
					}

					if !didRemove {
						state := c.states[j]
						if q.steps[state.stepIndex].depth == DoneDepth {
							if state.hasInProgressAlternatives {
								c.counters.FinishesDeferred++
							} else {
								c.pushFinishedState(state)
								c.eraseState(j)
								didMatch = true
								j--
							}
						}
					}
				}
			}

			// Descend if needed (C/query.c:4633-4648).
			if nodeIntersectsContainingRange && c.shouldDescend(nodeIntersectsRange) {
				switch c.treeCursor.GotoFirstChildInternal() {
				case TreeStepVisible:
					c.depth++
					c.onVisibleNode = true
					continue
				case TreeStepHidden:
					c.onVisibleNode = false
					continue
				}
			}
			c.ascending = true
		}
	}
}

// NextMatch is C ts_query_cursor_next_match (C/query.c:4652-4694).
func (c *GenericCursor[N, TC]) NextMatch() (GenericMatch[N], bool) {
	if len(c.finishedStates) == 0 {
		if !c.advance(false) {
			return GenericMatch[N]{}, false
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
	match := GenericMatch[N]{
		ID:           state.id,
		PatternIndex: state.patternIndex,
		Captures:     c.pool.get(state.captureListID),
		StateSerial:  c.pool.serial(state.captureListID),
	}
	c.pool.release(state.captureListID)
	if c.finishedStatesHeapSize > 0 {
		c.finishedStateErase(stateIndex)
		c.finishedStatesHeapSize = uint32(len(c.finishedStates))
	} else {
		copy(c.finishedStates[stateIndex:], c.finishedStates[stateIndex+1:])
		c.finishedStates = c.finishedStates[:len(c.finishedStates)-1]
	}
	return match, true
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
	for {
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

			node := captures[state.consumedCaptureCount].Node
			precedesRange := c.treeCursor.NodeEndByte(node) <= c.includedRange.startByte ||
				pointLTE(c.treeCursor.NodeEndPoint(node), c.includedRange.startPoint)
			followsRange := c.treeCursor.NodeStartByte(node) >= c.includedRange.endByte ||
				pointGTE(c.treeCursor.NodeStartPoint(node), c.includedRange.endPoint)
			if precedesRange || followsRange {
				state.consumedCaptureCount++
				c.finishedStateSiftDown(0)
				continue
			}

			nodeStartByte := c.treeCursor.NodeStartByte(node)
			if nodeStartByte < firstUnfinishedByte ||
				(nodeStartByte == firstUnfinishedByte && uint32(state.patternIndex) < firstUnfinishedPat) {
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
			c.counters.StatesDroppedLimit++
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
		StartByte: c.treeCursor.NodeStartByte(cap.Node),
		EndByte:   c.treeCursor.NodeEndByte(cap.Node),
	}
}
