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

// NodeCapture is one captured value node (C TSQueryCapture).
type NodeCapture struct {
	Node  ccore.Node
	Index uint16
}

// NodeMatch is one finished or streaming match returned by Cursor
// (C TSQueryMatch). Captures aliases cursor-owned storage and remains valid
// until the next NextMatch, NextCapture, RemoveMatch, or Exec call on the same
// Cursor.
type NodeMatch struct {
	ID           uint32
	PatternIndex uint16
	Captures     []NodeCapture
}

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
type queryState struct {
	id                        uint32
	captureListID             uint32
	heapInsertOrder           uint32
	startDepth                uint16
	stepIndex                 uint16
	patternIndex              uint16
	consumedCaptureCount      uint16
	seekingImmediateMatch     bool
	hasInProgressAlternatives bool
	dead                      bool
	needsParent               bool
	skippedQuantifier         bool
}

/******************
 * CaptureListPool (C/query.c:446-514)
 ******************/

type captureListPool struct {
	lists               [][]NodeCapture
	active              []bool
	maxCaptureListCount uint32
	freeIDStack         []uint32
}

func newCaptureListPool() captureListPool {
	return captureListPool{
		maxCaptureListCount: math.MaxUint32,
	}
}

// reset is C capture_list_pool_reset (C/query.c:455-462).
func (p *captureListPool) reset() {
	p.freeIDStack = p.freeIDStack[:0]
	for i := range p.lists {
		p.active[i] = false
		p.freeIDStack = append(p.freeIDStack, uint32(i))
	}
}

// get is C capture_list_pool_get (C/query.c:472-475).
func (p *captureListPool) get(id uint32) []NodeCapture {
	if int(id) >= len(p.lists) {
		return nil
	}
	return p.lists[id]
}

// isEmpty is C capture_list_pool_is_empty (C/query.c:482-486).
func (p *captureListPool) isEmpty() bool {
	return len(p.freeIDStack) == 0 && uint32(len(p.lists)) >= p.maxCaptureListCount
}

// acquire is C capture_list_pool_acquire (C/query.c:488-506).
func (p *captureListPool) acquire(allocated *uint64) uint32 {
	if n := len(p.freeIDStack); n > 0 {
		id := p.freeIDStack[n-1]
		p.freeIDStack = p.freeIDStack[:n-1]
		p.lists[id] = p.lists[id][:0]
		p.active[id] = true
		return id
	}
	i := uint32(len(p.lists))
	if i >= p.maxCaptureListCount {
		return captureListNone
	}
	p.lists = append(p.lists, make([]NodeCapture, 0, 4))
	p.active = append(p.active, true)
	*allocated++
	return i
}

// release is C capture_list_pool_release (C/query.c:508-514).
// Note: we leave p.lists[id]'s slice contents intact until a future acquire
// resets it, so a returned NodeMatch.Captures remains valid until the next
// cursor call, matching C's pointer lifetime without copying.
func (p *captureListPool) release(id uint32) {
	if int(id) >= len(p.lists) {
		return
	}
	if !p.active[id] {
		return
	}
	p.active[id] = false
	p.freeIDStack = append(p.freeIDStack, id)
}

/***************
 * QueryCursor (C/query.c:329-352, 516-648, 3426-4880)
 ***************/

// Cursor executes compiled Queries directly over ccore.NodeReader value nodes
// (C TSQueryCursor, C/query.c:329-352). Reuse a Cursor across calls to avoid
// heap allocations during traversal.
type Cursor struct {
	query                  *Query
	treeCursor             ccoreTreeCursor
	states                 []queryState
	finishedStates         []queryState
	finishedStatesHeapSize uint32
	pool                   captureListPool
	depth                  uint32
	maxStartDepth          uint32
	includedRange          bytePointRange
	containingRange        bytePointRange
	nextStateID            uint32
	nextFinishedStateID    uint32
	progressCallback       func(CursorState) bool
	workCount              uint32
	onVisibleNode          bool
	ascending              bool
	halted                 bool
	didExceedMatchLimit    bool
	counters               Counters
}

// NewCursor is C ts_query_cursor_new (C/query.c:3426-3453).
func NewCursor() *Cursor {
	return &Cursor{
		states:         make([]queryState, 0, 8),
		finishedStates: make([]queryState, 0, 8),
		pool:           newCaptureListPool(),
		includedRange: bytePointRange{
			startPoint: Point{0, 0},
			endPoint:   pointMax,
			startByte:  0,
			endByte:    math.MaxUint32,
		},
		containingRange: bytePointRange{
			startPoint: Point{0, 0},
			endPoint:   pointMax,
			startByte:  0,
			endByte:    math.MaxUint32,
		},
		maxStartDepth: math.MaxUint32,
	}
}

// Counters returns deterministic counters for the most recent Exec run.
func (c *Cursor) Counters() Counters { return c.counters }

// DidExceedMatchLimit is C ts_query_cursor_did_exceed_match_limit (C/query.c:3463).
func (c *Cursor) DidExceedMatchLimit() bool { return c.didExceedMatchLimit }

// MatchLimit is C ts_query_cursor_match_limit (C/query.c:3467).
func (c *Cursor) MatchLimit() uint32 { return c.pool.maxCaptureListCount }

// SetMatchLimit is C ts_query_cursor_set_match_limit (C/query.c:3471).
func (c *Cursor) SetMatchLimit(limit uint32) { c.pool.maxCaptureListCount = limit }

// SetMaxStartDepth is C ts_query_cursor_set_max_start_depth (C/query.c:4874).
func (c *Cursor) SetMaxStartDepth(maxStartDepth uint32) { c.maxStartDepth = maxStartDepth }

// SetByteRange is C ts_query_cursor_set_byte_range (C/query.c:3545-3559).
func (c *Cursor) SetByteRange(startByte, endByte uint32) bool {
	if endByte == 0 {
		endByte = math.MaxUint32
	}
	if startByte > endByte {
		return false
	}
	c.includedRange.startByte = startByte
	c.includedRange.endByte = endByte
	return true
}

// SetPointRange is C ts_query_cursor_set_point_range (C/query.c:3561-3575).
func (c *Cursor) SetPointRange(startPoint, endPoint Point) bool {
	if endPoint.Row == 0 && endPoint.Column == 0 {
		endPoint = pointMax
	}
	if pointGT(startPoint, endPoint) {
		return false
	}
	c.includedRange.startPoint = startPoint
	c.includedRange.endPoint = endPoint
	return true
}

// SetContainingByteRange is C ts_query_cursor_set_containing_byte_range (C/query.c:3577-3591).
func (c *Cursor) SetContainingByteRange(startByte, endByte uint32) bool {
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
func (c *Cursor) SetContainingPointRange(startPoint, endPoint Point) bool {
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

// Exec prepares the cursor to execute q on node read via reader
// (C ts_query_cursor_exec, C/query.c:3481-3528).
func (c *Cursor) Exec(q *Query, reader ccore.NodeReader, node ccore.Node) {
	c.states = c.states[:0]
	c.finishedStates = c.finishedStates[:0]
	c.finishedStatesHeapSize = 0
	var lang *Language
	if q != nil {
		lang = q.language
	}
	c.treeCursor.reset(reader, lang, node)
	c.pool.reset()
	c.onVisibleNode = true
	c.nextStateID = 0
	c.nextFinishedStateID = 0
	c.depth = 0
	c.ascending = false
	c.halted = q == nil || node.Null()
	c.query = q
	c.didExceedMatchLimit = false
	c.workCount = 0
	c.progressCallback = nil
	c.counters = Counters{}
}

// ExecWithOptions is C ts_query_cursor_exec_with_options (C/query.c:3530-3543).
func (c *Cursor) ExecWithOptions(q *Query, reader ccore.NodeReader, node ccore.Node, opts CursorOptions) {
	c.Exec(q, reader, node)
	c.progressCallback = opts.ProgressCallback
}

/********************
 * FinishedStateHeap (C/query.c:527-648)
 ********************/

// finishedStatePrecedes is C finished_state_precedes (C/query.c:535-549).
func (c *Cursor) finishedStatePrecedes(a, b *queryState) bool {
	aCaps := c.pool.get(a.captureListID)
	bCaps := c.pool.get(b.captureListID)
	if int(a.consumedCaptureCount) >= len(aCaps) {
		return false
	}
	if int(b.consumedCaptureCount) >= len(bCaps) {
		return true
	}
	aByte := c.treeCursor.nodeStartByte(aCaps[a.consumedCaptureCount].Node)
	bByte := c.treeCursor.nodeStartByte(bCaps[b.consumedCaptureCount].Node)
	if aByte != bByte {
		return aByte < bByte
	}
	if a.patternIndex != b.patternIndex {
		return a.patternIndex < b.patternIndex
	}
	return a.heapInsertOrder < b.heapInsertOrder
}

// finishedStateSiftDown is C finished_state_sift_down (C/query.c:551-579).
func (c *Cursor) finishedStateSiftDown(index uint32) {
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
func (c *Cursor) finishedStateSiftUp(index uint32) {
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
func (c *Cursor) finishedStatePop() {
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
func (c *Cursor) finishedStateErase(index uint32) {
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
func (c *Cursor) pushFinishedState(state queryState) {
	state.heapInsertOrder = c.nextFinishedStateID
	c.nextFinishedStateID++
	c.finishedStates = append(c.finishedStates, state)
	c.counters.MatchesFinished++
}

// heapifyFinishedStates is C ts_query_cursor__heapify_finished_states (C/query.c:639-648).
func (c *Cursor) heapifyFinishedStates() {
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
func (c *Cursor) firstInProgressCapture(wantDefinite bool) (stateIdx, byteOffset, patternIdx uint32, isDefinite, found bool) {
	stateIdx = math.MaxUint32
	byteOffset = math.MaxUint32
	patternIdx = math.MaxUint32
	for i := 0; i < len(c.states); i++ {
		state := &c.states[i]
		if state.dead {
			continue
		}
		captures := c.pool.get(state.captureListID)
		if int(state.consumedCaptureCount) >= len(captures) {
			continue
		}
		node := captures[state.consumedCaptureCount].Node
		if c.treeCursor.nodeEndByte(node) <= c.includedRange.startByte ||
			pointLTE(c.treeCursor.nodeEndPoint(node), c.includedRange.startPoint) {
			state.consumedCaptureCount++
			i--
			continue
		}
		nodeStartByte := c.treeCursor.nodeStartByte(node)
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
func (c *Cursor) compareNodes(left, right ccore.Node) int {
	if !sameNode(left, right) {
		ls := c.treeCursor.nodeStartByte(left)
		rs := c.treeCursor.nodeStartByte(right)
		if ls < rs {
			return -1
		}
		if ls > rs {
			return 1
		}
		le := c.treeCursor.nodeEndByte(left)
		re := c.treeCursor.nodeEndByte(right)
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
func (c *Cursor) compareCaptures(leftState, rightState *queryState) (leftContainsRight, rightContainsLeft bool) {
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
				if sameNode(left.Node, right.Node) && left.Index == right.Index {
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
func (c *Cursor) statePrecedes(a, b *queryState) bool {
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
	return c.treeCursor.nodeStartByte(aCaps[0].Node) < c.treeCursor.nodeStartByte(bCaps[0].Node)
}

// sortStatesByCapture is C ts_query_cursor__sort_states_by_capture (C/query.c:3764-3780).
func (c *Cursor) sortStatesByCapture() {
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
func (c *Cursor) addState(pattern *patternEntry) {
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
	c.counters.StatesCreated++
	if uint64(len(c.states)) > c.counters.PeakLiveStates {
		c.counters.PeakLiveStates = uint64(len(c.states))
	}
}

// prepareToCapture is C ts_query_cursor__prepare_to_capture (C/query.c:3848-3893).
func (c *Cursor) prepareToCapture(state *queryState, stateIndexToPreserve uint32) (uint32, bool) {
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
				c.pool.lists[state.captureListID] = c.pool.lists[state.captureListID][:0]
				return state.captureListID, true
			}
			return captureListNone, false
		}
	}
	return state.captureListID, true
}

// captureNode is C ts_query_cursor__capture (C/query.c:3895-3920).
func (c *Cursor) captureNode(stateIdx int, step *queryStep, node ccore.Node) {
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
	for j := 0; j < maxStepCaptureCount; j++ {
		capID := step.captureIDs[j]
		if capID == NoStep {
			break
		}
		list = append(list, NodeCapture{Node: node, Index: capID})
	}
	c.pool.lists[listID] = list
}

// copyState is C ts_query_cursor__copy_state (C/query.c:3925-3948).
// It inserts the duplicate immediately after stateIdx and returns true if
// copying succeeded (false when the capture list pool is exhausted).
func (c *Cursor) copyState(stateIdx int) bool {
	state := c.states[stateIdx]
	copied := state
	copied.captureListID = captureListNone

	if state.captureListID != captureListNone {
		newListID, ok := c.prepareToCapture(&copied, uint32(stateIdx))
		if !ok {
			return false
		}
		oldCaps := c.pool.get(state.captureListID)
		c.pool.lists[newListID] = append(c.pool.lists[newListID], oldCaps...)
	}

	c.states = append(c.states, queryState{})
	copy(c.states[stateIdx+2:], c.states[stateIdx+1:])
	c.states[stateIdx+1] = copied
	c.counters.StatesSplit++
	if uint64(len(c.states)) > c.counters.PeakLiveStates {
		c.counters.PeakLiveStates = uint64(len(c.states))
	}
	return true
}

func (c *Cursor) eraseState(idx int) {
	copy(c.states[idx:], c.states[idx+1:])
	c.states = c.states[:len(c.states)-1]
}

// shouldDescend is C ts_query_cursor__should_descend (C/query.c:3950-4002).
func (c *Cursor) shouldDescend(nodeIntersectsRange bool) bool {
	if nodeIntersectsRange && c.depth < c.maxStartDepth {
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
		if sym, isRep := c.treeCursor.currentSubtreeIsRepetition(); isRep {
			return containsSortedUint16(c.query.repeatSymbolsWithRootlessPatterns, sym)
		}
		return true
	}
	return false
}

// advance is C ts_query_cursor__advance (C/query.c:4033-4650).
func (c *Cursor) advance(stopOnDefiniteStep bool) bool {
	didMatch := false
	q := c.query

	for {
		if c.halted {
			for len(c.states) > 0 {
				last := c.states[len(c.states)-1]
				c.states = c.states[:len(c.states)-1]
				c.pool.release(last.captureListID)
			}
		}

		if didMatch || c.halted {
			return didMatch
		}

		// Progress callback check (C/query.c:4051-4065).
		c.workCount += 1 + uint32(len(c.states))
		if c.workCount >= workPerQueryCallbackCheck {
			c.workCount = 0
			if c.progressCallback != nil {
				offset := c.treeCursor.nodeStartByte(c.treeCursor.currentNode())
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
						didMatch = true
						deletedCount++
					} else if step.depth != DoneDepth && uint32(state.startDepth)+uint32(step.depth) > c.depth {
						c.pool.release(state.captureListID)
						c.counters.StatesDroppedLeave++
						deletedCount++
					} else if deletedCount > 0 {
						c.states[i-deletedCount] = state
					}
				}
				c.states = c.states[:n-deletedCount]
			}

			switch c.treeCursor.gotoNextSiblingInternal() {
			case treeCursorStepVisible:
				if !c.onVisibleNode {
					c.depth++
					c.onVisibleNode = true
				}
				c.ascending = false
			case treeCursorStepHidden:
				if c.onVisibleNode {
					c.depth--
					c.onVisibleNode = false
				}
				c.ascending = false
			default:
				if c.treeCursor.gotoParent() {
					c.depth--
				} else {
					c.halted = true
				}
			}
		} else {
			// Enter a new node (C/query.c:4146-4648).
			node := c.treeCursor.currentNode()
			parentNode := c.treeCursor.parentNode()

			parentIntersectsRange := parentNode.Null()
			if !parentIntersectsRange {
				parentRange := bytePointRange{
					startPoint: c.treeCursor.nodeStartPoint(parentNode),
					endPoint:   c.treeCursor.nodeEndPoint(parentNode),
					startByte:  c.treeCursor.nodeStartByte(parentNode),
					endByte:    c.treeCursor.nodeEndByte(parentNode),
				}
				parentIntersectsRange = rangeIntersects(&parentRange, &c.includedRange)
			}
			nodeRange := bytePointRange{
				startPoint: c.treeCursor.nodeStartPoint(node),
				endPoint:   c.treeCursor.nodeEndPoint(node),
				startByte:  c.treeCursor.nodeStartByte(node),
				endByte:    c.treeCursor.nodeEndByte(node),
			}
			nodeIntersectsRange := parentIntersectsRange && rangeIntersects(&nodeRange, &c.includedRange)
			nodeIntersectsContainingRange := rangeIntersects(&nodeRange, &c.containingRange)
			nodeWithinContainingRange := rangeWithin(&nodeRange, &c.containingRange)

			if nodeWithinContainingRange && c.onVisibleNode {
				c.counters.NodesEntered++
				symbol := c.treeCursor.nodeSymbol(node)
				isNamed := c.treeCursor.nodeIsNamed(node)
				isMissing := c.treeCursor.nodeIsMissing(node)
				status := c.treeCursor.currentStatus()

				nodeIsError := symbol == symError
				parentIsError := !parentNode.Null() && c.treeCursor.nodeSymbol(parentNode) == symError

				// Wildcard-root patterns (C/query.c:4206-4225).
				if !nodeIsError {
					for i := uint16(0); i < q.wildcardRootPatternCount; i++ {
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
							(step.field == 0 || status.fieldID == step.field) &&
							(step.supertypeSymbol == 0 || status.supertypeCount > 0) &&
							startDepth <= c.maxStartDepth {
							c.addState(pat)
						}
					}
				}

				// Symbol-matched root patterns (C/query.c:4228-4253).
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
							(step.field == 0 || status.fieldID == step.field) &&
							startDepth <= c.maxStartDepth {
							c.addState(pat)
						}
						idx++
					}
				}

				// Advance all in-progress states (C/query.c:4256-4510).
				for j := 0; j < len(c.states); {
					copyCount := 0
					state := &c.states[j]
					step := &q.steps[state.stepIndex]
					state.hasInProgressAlternatives = false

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
						nodeDoesMatch = symbol == step.symbol && (!step.isMissing || isMissing)
					}

					laterSiblingCanMatch := status.hasLaterSiblings
					if (step.isImmediate && isNamed && !state.skippedQuantifier) || state.seekingImmediateMatch {
						laterSiblingCanMatch = false
					}
					if step.isLastChild && status.hasLaterNamedSiblings {
						nodeDoesMatch = false
					}
					if step.supertypeSymbol != 0 {
						hasSuper := false
						for k := uint8(0); k < status.supertypeCount; k++ {
							if status.supertypes[k] == step.supertypeSymbol {
								hasSuper = true
								break
							}
						}
						if !hasSuper {
							nodeDoesMatch = false
						}
					}
					if step.field != 0 {
						if step.field == status.fieldID {
							if !status.canHaveLaterSiblingsWithThisField {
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
							if c.treeCursor.hasChildWithField(node.H, nfID) {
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
						if parentNode.Null() {
							c.states[j].dead = true
						} else {
							c.states[j].needsParent = false
							skippedIdx := int(c.states[j].stepIndex)
							for {
								skippedIdx--
								s := &q.steps[skippedIdx]
								if !s.isDeadEnd && !s.isPassThrough && s.depth == 0 {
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

					// Expand alternatives, dead ends, and pass-throughs (C/query.c:4432-4509).
					endIndex := j + 1
					for k := j; k < endIndex; k++ {
						origK := k
						childStep := &q.steps[c.states[origK].stepIndex]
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
							if childStep.alternativeIsSkip && childStep.isLastChild && status.hasLaterNamedSiblings {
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
				}

				// Stable-sort states by capture position (C/query.c:4514).
				c.sortStatesByCapture()

				// Longest-match dedup + pattern finish pass (C/query.c:4516-4630).
				for j := 0; j < len(c.states); j++ {
					if c.states[j].dead {
						c.eraseState(j)
						c.counters.StatesDroppedDead++
						j--
						continue
					}

					didRemove := false
					for k := j + 1; k < len(c.states); k++ {
						state := &c.states[j]
						other := &c.states[k]
						if other.startDepth != state.startDepth || other.patternIndex != state.patternIndex {
							break
						}

						stateCaps := c.pool.get(state.captureListID)
						otherCaps := c.pool.get(other.captureListID)
						if len(stateCaps) > 0 && len(otherCaps) > 0 &&
							c.treeCursor.nodeStartByte(otherCaps[0].Node) >= c.treeCursor.nodeEndByte(stateCaps[len(stateCaps)-1].Node) {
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
				switch c.treeCursor.gotoFirstChildInternal() {
				case treeCursorStepVisible:
					c.depth++
					c.onVisibleNode = true
					continue
				case treeCursorStepHidden:
					c.onVisibleNode = false
					continue
				}
			}
			c.ascending = true
		}
	}
}

// NextMatch is C ts_query_cursor_next_match (C/query.c:4652-4694).
func (c *Cursor) NextMatch() (NodeMatch, bool) {
	if len(c.finishedStates) == 0 {
		if !c.advance(false) {
			return NodeMatch{}, false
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
	match := NodeMatch{
		ID:           state.id,
		PatternIndex: state.patternIndex,
		Captures:     c.pool.get(state.captureListID),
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
func (c *Cursor) RemoveMatch(matchID uint32) {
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

// NextCapture is C ts_query_cursor_next_capture (C/query.c:4736-4872).
func (c *Cursor) NextCapture() (NodeMatch, uint32, bool) {
	for {
		c.heapifyFinishedStates()

		firstUnfinishedIdx, firstUnfinishedByte, firstUnfinishedPat, firstUnfinishedDefinite, foundUnfinished :=
			c.firstInProgressCapture(true)

		hasFinished := false
		firstFinishedByte := firstUnfinishedByte
		firstFinishedPat := firstUnfinishedPat

		for len(c.finishedStates) > 0 {
			state := &c.finishedStates[0]
			captures := c.pool.get(state.captureListID)
			if int(state.consumedCaptureCount) >= len(captures) {
				c.pool.release(state.captureListID)
				c.finishedStatePop()
				c.finishedStatesHeapSize = uint32(len(c.finishedStates))
				continue
			}

			node := captures[state.consumedCaptureCount].Node
			precedesRange := c.treeCursor.nodeEndByte(node) <= c.includedRange.startByte ||
				pointLTE(c.treeCursor.nodeEndPoint(node), c.includedRange.startPoint)
			followsRange := c.treeCursor.nodeStartByte(node) >= c.includedRange.endByte ||
				pointGTE(c.treeCursor.nodeStartPoint(node), c.includedRange.endPoint)
			if precedesRange || followsRange {
				state.consumedCaptureCount++
				c.finishedStateSiftDown(0)
				continue
			}

			nodeStartByte := c.treeCursor.nodeStartByte(node)
			if nodeStartByte < firstFinishedByte ||
				(nodeStartByte == firstFinishedByte && uint32(state.patternIndex) < firstFinishedPat) {
				hasFinished = true
				firstFinishedByte = nodeStartByte
				firstFinishedPat = uint32(state.patternIndex)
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
			capIdx := uint32(state.consumedCaptureCount)
			match := NodeMatch{
				ID:           state.id,
				PatternIndex: state.patternIndex,
				Captures:     c.pool.get(state.captureListID),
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
			return NodeMatch{}, 0, false
		}
	}
}

// MatchRecord converts a NodeMatch returned by c into an L3 Match record.
func (c *Cursor) MatchRecord(m NodeMatch) Match {
	rec := Match{
		Pattern:  int(m.PatternIndex),
		Captures: make([]Capture, 0, len(m.Captures)),
	}
	for _, cap := range m.Captures {
		rec.Captures = append(rec.Captures, c.CaptureRecord(cap))
	}
	return rec
}

// CaptureRecord converts a NodeCapture into a Capture record.
func (c *Cursor) CaptureRecord(cap NodeCapture) Capture {
	typ := c.treeCursor.nodeType(cap.Node)
	if typ == "\\0" || typ == "\x00" {
		typ = ""
	}
	return Capture{
		Name:      c.query.CaptureNameForID(uint32(cap.Index)),
		Type:      typ,
		Named:     c.treeCursor.nodeIsNamed(cap.Node),
		StartByte: c.treeCursor.nodeStartByte(cap.Node),
		EndByte:   c.treeCursor.nodeEndByte(cap.Node),
	}
}
