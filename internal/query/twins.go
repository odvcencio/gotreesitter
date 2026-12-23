package query

import (
	"cmp"
	"math"
	"slices"
)

// A twin is a pattern with the steps of an earlier pattern, apart from the names of its
// captures. The highlight query of HTML has 13 patterns for the text of an element, which
// differ only in those names and in their predicates.
//
// C gives each pattern a state of its own. Here a state of the earlier pattern stands for
// its twins too, because they would all do the same at each node. When a match is
// complete, each pattern gets it (see splitFinished).
type twin struct {
	patternIndex uint16
	stepOffset   uint16      // from the steps of the earlier pattern to those of this one
	captureIDs   [][2]uint16 // the captures with another id: in the earlier pattern, and in this one
}

// maxTwinDistance is how far findTwins looks back in patternMap for the earlier pattern.
// It keeps the work linear.
const maxTwinDistance = 64

// findTwins finds the twins among the patterns that start with a state. A pattern with
// more than one entry in patternMap has none and is none.
func (q *Query) findTwins(entries func(pattern uint16) int) {
	q.twins = nil
	for i := range q.patternMap { // in the order of symbols, then of patterns
		entry := &q.patternMap[i]
		if entry.start != startState || entries(entry.patternIndex) != 1 {
			continue
		}
		symbol := q.steps[entry.stepIndex].symbol
		for j := i - 1; j >= max(0, i-maxTwinDistance) && q.steps[q.patternMap[j].stepIndex].symbol == symbol; j-- {
			if earlier := &q.patternMap[j]; earlier.start == startState && q.addTwin(earlier.patternIndex, entry) {
				break
			}
		}
	}
}

// addTwin makes the pattern of entry a twin of an earlier pattern, if their steps are the
// same. Then their entries are the same too, because those follow from the steps.
func (q *Query) addTwin(earlier uint16, entry *patternEntry) bool {
	from, to := q.patternSteps(int(earlier))
	twinFrom, twinTo := q.patternSteps(int(entry.patternIndex))
	if twinTo-twinFrom != to-from {
		return false
	}
	captureIDs, same := q.sameSteps(from, to, twinFrom-from)
	if !same {
		return false
	}
	if q.twins == nil {
		q.twins = make([][]twin, len(q.patterns))
	}
	q.twins[earlier] = append(q.twins[earlier], twin{entry.patternIndex, uint16(twinFrom - from), captureIDs})
	entry.start = startTwin
	return true
}

// sameSteps reports whether the steps in a range are the same as those that come offset
// later, apart from the names of captures. Each name on one side must stand for one name
// on the other. It returns the ids that differ.
func (q *Query) sameSteps(from, to, offset int) (captureIDs [][2]uint16, same bool) {
	names := make([][2]uint16, 0, 8) // with NoStep, which stands for itself: the last step has no names
	for i := from; i < to; i++ {
		x, y := q.steps[i], q.steps[i+offset]
		for k, id := range x.captureIDs {
			ids := [2]uint16{id, y.captureIDs[k]}
			if slices.Contains(names, ids) {
				continue
			}
			if slices.ContainsFunc(names, func(other [2]uint16) bool { return other[0] == ids[0] || other[1] == ids[1] }) {
				return nil, false
			}
			names = append(names, ids)
		}
		y.captureIDs = x.captureIDs
		if y.alternativeIndex != NoStep {
			y.alternativeIndex -= uint16(offset)
		}
		// Only a cursor that returns single captures asks for this, and there each pattern
		// has its own states.
		y.rootPatternGuaranteed = x.rootPatternGuaranteed
		if x != y {
			return nil, false
		}
	}
	return slices.DeleteFunc(names, func(ids [2]uint16) bool { return ids[0] == ids[1] }), true
}

// canShare reports whether twins may share states now. Under a limit they may not,
// because it counts the capture lists of all states.
func (c *GenericCursor[N, TC]) canShare() bool {
	return c.query != nil && c.query.twins != nil && c.pool.maxCaptureListCount == math.MaxUint32
}

// twinState returns the state that a twin would have where the earlier pattern has state.
func (c *GenericCursor[N, TC]) twinState(state queryState, twin *twin) queryState {
	state.patternIndex = twin.patternIndex
	state.stepIndex += twin.stepOffset
	if state.captureListID != captureListNone {
		id := c.pool.acquire()
		list := append(c.pool.lists[id], c.pool.lists[state.captureListID]...)
		for _, ids := range twin.captureIDs {
			for i, capture := range c.pool.lists[state.captureListID] {
				if capture.Index == ids[0] {
					list[i].Index = ids[1]
				}
			}
		}
		c.pool.lists[id], state.captureListID = list, id
	}
	return state
}

// inPatternOrder puts states in the order that C has them in: by start depth, then by
// pattern. States of one pattern stay in their order.
func inPatternOrder(states []queryState) {
	slices.SortStableFunc(states, func(a, b queryState) int {
		if order := cmp.Compare(a.startDepth, b.startDepth); order != 0 {
			return order
		}
		return cmp.Compare(a.patternIndex, b.patternIndex)
	})
}

// splitFinished gives each twin its own finished state. All that are finished did so at the
// current node. A match of one node that comes after the last twin stays in here, because a
// state for it costs time and memory and changes nothing.
func (c *GenericCursor[N, TC]) splitFinished() {
	end, last := len(c.finishedStates), uint32(0)
	for i := range end {
		twins := c.query.twins[c.finishedStates[i].patternIndex]
		for k := range twins {
			if !c.chargeWork(1) {
				break
			}
			c.pushFinishedState(c.twinState(c.finishedStates[i], &twins[k]))
			if uint32(c.finishedStates[i].startDepth) == c.depth {
				last = max(last, uint32(twins[k].patternIndex))
			}
		}
	}
	if len(c.finishedStates) == end {
		return
	}
	c.keepHere(last)
	inPatternOrder(c.finishedStates)
	for i := range c.finishedStates {
		c.finishedStates[i].heapInsertOrder = c.nextFinishedStateID - uint32(len(c.finishedStates)-i)
	}
}

// splitStates gives each twin its own states, and lets none share one until the next Exec.
// It comes before all that C does with single states: to count them for a limit, and to
// return the captures of matches that are not complete.
func (c *GenericCursor[N, TC]) splitStates() {
	if !c.sharing {
		return
	}
	for i, end := 0, len(c.states); i < end; i++ {
		twins := c.query.twins[c.states[i].patternIndex]
		for k := range twins {
			c.states = append(c.states, c.twinState(c.states[i], &twins[k]))
			c.onPatternStateAdded(twins[k].patternIndex)
		}
	}
	inPatternOrder(c.states)
	c.sharing = false
}
