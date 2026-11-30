package gotreesitter

import "slices"

type queryChildStepInfo struct {
	stepIdx int
	field   FieldID
}

func (q *Query) matchStepsWithPredicates(steps []QueryStep, stepIdx int, node *Node, lang *Language, source []byte, predicates []QueryPredicate, captures *[]QueryCapture) bool {
	return q.matchStepsWithParentPredicates(steps, stepIdx, node, nil, -1, lang, source, predicates, captures)
}

func (q *Query) matchStepsWithParentPredicates(steps []QueryStep, stepIdx int, node *Node, parent *Node, childIdx int, lang *Language, source []byte, predicates []QueryPredicate, captures *[]QueryCapture) bool {
	if stepIdx >= len(steps) {
		return false
	}

	step := &steps[stepIdx]

	if len(step.alternatives) > 0 {
		if !q.matchAlternationStep(step, node, parent, childIdx, lang, source, predicates, captures) {
			return false
		}
	} else {
		// Check if this node matches the current step.
		if !q.nodeMatchesStep(step, node, lang) {
			return false
		}
		q.appendCaptureIDs(step.captureIDs, node, captures)
		if !q.predicatesStillViable(predicates, *captures, source) {
			return false
		}
	}

	// Find child steps (steps at depth = step.depth + 1) that are direct
	// descendants of this step.
	childDepth := step.depth + 1
	childStart := stepIdx + 1

	// If there are no more steps, we matched successfully.
	if childStart >= len(steps) {
		return true
	}

	// If the next step is at the same depth or shallower, there are no
	// child constraints -- we matched.
	if steps[childStart].depth <= step.depth {
		return true
	}

	// Collect child step indices at childDepth (stop when we see a step
	// at a depth <= step.depth, meaning it belongs to a sibling/ancestor).
	var childStepsBuf [16]queryChildStepInfo
	childSteps := childStepsBuf[:0]
	for i := childStart; i < len(steps); i++ {
		if steps[i].depth <= step.depth {
			break
		}
		if steps[i].depth == childDepth {
			childSteps = append(childSteps, queryChildStepInfo{
				stepIdx: i,
				field:   steps[i].field,
			})
		}
	}
	return q.matchChildSteps(node, steps, childSteps, lang, source, predicates, captures)
}

// appendCaptureIDs appends every capture in ids, including ones a caller has
// disabled with DisableCapture. Predicates must see the full capture set, so
// disabled names are dropped only from a finished match's output; see
// filterDisabledCaptures.
func (q *Query) appendCaptureIDs(ids []int, node *Node, captures *[]QueryCapture) {
	if len(ids) == 0 {
		return
	}
	start := len(*captures)
	*captures = slices.Grow(*captures, len(ids))
	expanded := (*captures)[:start+len(ids)]
	for i, captureID := range ids {
		expanded[start+i] = QueryCapture{
			Name: q.captures[captureID],
			Node: node,
		}
	}
	*captures = expanded
}

// filterDisabledCaptures drops captures whose name DisableCapture removed
// from a finished match's captures, after predicates and directives have
// already evaluated the full set. DisableCapture's doc comment promises
// matching is unchanged; this keeps that promise by filtering only the
// returned output, not the captures predicates see while matching runs.
func (q *Query) filterDisabledCaptures(captures []QueryCapture) []QueryCapture {
	if len(q.disabledCaptureName) == 0 || len(captures) == 0 {
		return captures
	}
	out := captures[:0]
	for _, capture := range captures {
		if !q.isCaptureDisabled(capture.Name) {
			out = append(out, capture)
		}
	}
	return out
}

func cloneQueryCaptures(captures []QueryCapture) []QueryCapture {
	if len(captures) == 0 {
		return nil
	}
	out := make([]QueryCapture, len(captures))
	copy(out, captures)
	return out
}

// matchPatternAll returns the matches of pat rooted at node, in the order the
// C query cursor returns them (see orderQueryCompletions), and scratch, which
// ordering allocates on first use. scratch may be nil.
func (q *Query) matchPatternAll(pat *Pattern, node *Node, lang *Language, source []byte, budget *queryMatchBudget, scratch *queryOrderScratch[*Node, QueryCapture]) ([][]QueryCapture, *queryOrderScratch[*Node, QueryCapture]) {
	if len(pat.steps) == 0 {
		return nil, scratch
	}
	if pat.steps[0].quantifier == queryQuantifierZeroOrMore {
		return q.matchRootZeroOrMorePatternAll(pat, node, lang, source), scratch
	}
	if pat.steps[0].quantifier == queryQuantifierOneOrMore {
		return nil, scratch
	}

	var matches [][]QueryCapture
	q.matchStepsAllWithParentPredicates(pat.steps, 0, node, nil, -1, lang, source, pat.predicates, nil, budget, func(captures []QueryCapture, finish queryFinish[*Node]) {
		if !q.matchesPredicates(pat.predicates, captures, lang, source) {
			return
		}
		captures = q.applyDirectives(pat.predicates, captures, source)
		captures = q.filterDisabledCaptures(captures)
		if len(captures) == 0 && !queryStepsHaveCaptures(pat.steps) {
			// C merges matches without captures into one, so where they
			// finish does not matter.
			matches = append(matches, nil)
			return
		}
		matches = append(matches, queryCapturesWithFinish(captures, finish, publicQueryReader{}))
	})
	return orderQueryCompletions(matches, scratch, publicQueryReader{})
}

func (q *Query) matchRootZeroOrMorePatternAll(pat *Pattern, node *Node, lang *Language, source []byte) [][]QueryCapture {
	if node == nil {
		return nil
	}
	if q.matchesPredicates(pat.predicates, nil, lang, source) {
		captures := q.applyDirectives(pat.predicates, nil, source)
		return [][]QueryCapture{cloneQueryCaptures(captures)}
	}
	return nil
}

func (q *Query) matchPatternPostorderAll(pat *Pattern, node *Node, parent *Node, childIdx int, lang *Language, source []byte, budget *queryMatchBudget) [][]QueryCapture {
	if len(pat.steps) == 0 {
		return nil
	}
	switch pat.steps[0].quantifier {
	case queryQuantifierZeroOrMore, queryQuantifierOneOrMore:
	default:
		return nil
	}
	parent, childIdx = queryPatternSiblingContext(node, parent, childIdx)
	if len(q.matchPatternOnceAll(pat, node, parent, childIdx, lang, source, nil, budget)) == 0 {
		return nil
	}
	if next, nextParent, nextChildIdx := queryAdjacentSibling(node, parent, childIdx, 1); next != nil {
		if len(q.matchPatternOnceAll(pat, next, nextParent, nextChildIdx, lang, source, nil, budget)) > 0 {
			return nil
		}
	}

	runStart := node
	runStartParent := parent
	runStartChildIdx := childIdx
	for {
		prev, prevParent, prevChildIdx := queryAdjacentSibling(runStart, runStartParent, runStartChildIdx, -1)
		if prev == nil {
			break
		}
		if len(q.matchPatternOnceAll(pat, prev, prevParent, prevChildIdx, lang, source, nil, budget)) == 0 {
			break
		}
		runStart = prev
		runStartParent = prevParent
		runStartChildIdx = prevChildIdx
	}

	partials := [][]QueryCapture{nil}
	for current, currentParent, currentChildIdx := runStart, runStartParent, runStartChildIdx; current != nil; {
		var nextPartials [][]QueryCapture
		for _, captures := range partials {
			nextPartials = append(nextPartials, q.matchPatternOnceAll(pat, current, currentParent, currentChildIdx, lang, source, captures, budget)...)
		}
		if len(nextPartials) == 0 {
			break
		}
		partials = nextPartials
		if current == node {
			break
		}
		current, currentParent, currentChildIdx = queryAdjacentSibling(current, currentParent, currentChildIdx, 1)
	}

	var matches [][]QueryCapture
	for _, captures := range partials {
		if !q.matchesPredicates(pat.predicates, captures, lang, source) {
			continue
		}
		captures = q.applyDirectives(pat.predicates, captures, source)
		captures = q.filterDisabledCaptures(captures)
		matches = append(matches, cloneQueryCaptures(captures))
	}
	return matches
}

func queryPatternSiblingContext(node *Node, parent *Node, childIdx int) (*Node, int) {
	if node == nil {
		return nil, -1
	}
	if parent != nil && childIdx >= 0 {
		return parent, childIdx
	}
	if linkedParent, linkedIdx, ok := nodeParentLink(node); linkedParent != nil && ok && linkedIdx >= 0 {
		return linkedParent, linkedIdx
	}
	parent = node.Parent()
	return parent, nodeChildIndexInParent(node, parent)
}

func queryAdjacentSibling(node *Node, parent *Node, childIdx int, delta int) (*Node, *Node, int) {
	if node == nil {
		return nil, nil, -1
	}
	if parent != nil && childIdx >= 0 {
		nextIdx := childIdx + delta
		if nextIdx >= 0 && nextIdx < nodeChildCountNoMaterialize(parent) {
			return nodeChildAtForReason(parent, nextIdx, materializeForQuery), parent, nextIdx
		}
		return nil, parent, -1
	}
	var sibling *Node
	if delta > 0 {
		sibling = node.NextSibling()
	} else {
		sibling = node.PrevSibling()
	}
	siblingParent, siblingIdx := queryPatternSiblingContext(sibling, nil, -1)
	return sibling, siblingParent, siblingIdx
}

func (q *Query) matchPatternOnceAll(
	pat *Pattern,
	node *Node,
	parent *Node,
	childIdx int,
	lang *Language,
	source []byte,
	captures []QueryCapture,
	budget *queryMatchBudget,
) [][]QueryCapture {
	var matches [][]QueryCapture
	q.matchStepsAllWithParentPredicates(pat.steps, 0, node, parent, childIdx, lang, source, pat.predicates, captures, budget, func(next []QueryCapture, _ queryFinish[*Node]) {
		matches = append(matches, cloneQueryCaptures(next))
	})
	return matches
}

func nodeChildIndexInParent(node *Node, parent *Node) int {
	if node == nil || parent == nil {
		return -1
	}
	if views := nodeViews(node); views != nil {
		actual, index, ok := views.parent(node)
		if ok && actual == parent {
			return index
		}
		return -1
	}
	if idx := int(node.childIndex); idx >= 0 && idx < len(parent.children) && parent.children[idx] == node {
		return idx
	}
	for i, child := range parent.children {
		if child == node {
			return i
		}
	}
	return -1
}

func (q *Query) matchStepsAllWithParentPredicates(
	steps []QueryStep,
	stepIdx int,
	node *Node,
	parent *Node,
	childIdx int,
	lang *Language,
	source []byte,
	predicates []QueryPredicate,
	captures []QueryCapture,
	budget *queryMatchBudget,
	emit func(captures []QueryCapture, finish queryFinish[*Node]),
) {
	if stepIdx >= len(steps) || node == nil {
		return
	}

	step := &steps[stepIdx]
	if len(step.alternatives) > 0 {
		q.matchAlternationStepAll(step, node, parent, childIdx, lang, source, predicates, captures, budget, func(next []QueryCapture, finish queryFinish[*Node]) {
			q.matchStepChildrenAll(steps, stepIdx, node, lang, source, predicates, next, finish, budget, emit)
		})
		return
	}

	if !q.nodeMatchesStep(step, node, lang) {
		return
	}
	next := cloneQueryCaptures(captures)
	q.appendCaptureIDs(step.captureIDs, node, &next)
	if !q.predicatesStillViable(predicates, next, source) {
		return
	}
	q.matchStepChildrenAll(steps, stepIdx, node, lang, source, predicates, next, queryFinish[*Node]{node: node}, budget, emit)
}

// matchStepChildrenAll matches the child steps of steps[stepIdx] under node.
// finish is where the C cursor would finish the match so far; emit receives
// it for each completion.
func (q *Query) matchStepChildrenAll(
	steps []QueryStep,
	stepIdx int,
	node *Node,
	lang *Language,
	source []byte,
	predicates []QueryPredicate,
	captures []QueryCapture,
	finish queryFinish[*Node],
	budget *queryMatchBudget,
	emit func([]QueryCapture, queryFinish[*Node]),
) {
	step := &steps[stepIdx]
	childDepth := step.depth + 1
	childStart := stepIdx + 1

	if childStart >= len(steps) || steps[childStart].depth <= step.depth {
		emit(captures, finish)
		return
	}

	var childStepsBuf [16]queryChildStepInfo
	childSteps := childStepsBuf[:0]
	for i := childStart; i < len(steps); i++ {
		if steps[i].depth <= step.depth {
			break
		}
		if steps[i].depth == childDepth {
			childSteps = append(childSteps, queryChildStepInfo{
				stepIdx: i,
				field:   steps[i].field,
			})
		}
	}
	q.matchChildStepsAll(node, steps, childSteps, lang, source, predicates, captures, finish, budget, emit)
}

func (q *Query) matchAlternationStepAll(
	step *QueryStep,
	node *Node,
	parent *Node,
	childIdx int,
	lang *Language,
	source []byte,
	predicates []QueryPredicate,
	captures []QueryCapture,
	budget *queryMatchBudget,
	emit func([]QueryCapture, queryFinish[*Node]),
) {
	hasStepCaptures := len(step.captureIDs) > 0
	nodeNamed := node.IsNamed()
	nodeSymbol := lang.PublicSymbolForNamedness(node.Symbol(), nodeNamed)
	var nodeType string
	nodeTypeLoaded := false

	// Arms emit in arm order. matchPatternAll puts the finished matches in
	// the C cursor's order once the steps after the alternation have run.
	for i := range step.alternatives {
		alt := &step.alternatives[i]
		if !alternativeMatchesNodeCached(*alt, node, lang, nodeSymbol, nodeNamed, &nodeType, &nodeTypeLoaded) {
			continue
		}
		if !q.alternativeFieldMatches(alt, node, parent, childIdx, lang) {
			continue
		}

		if len(alt.steps) > 0 {
			// The arm's completions are buffered here, so emit is only
			// called directly. Passing emit into the arm's recursion would
			// make it escape and put the caller's closure on the heap for
			// every alternation step, structured or not.
			var arm []queryCompletion[*Node, QueryCapture]
			q.matchAlternationStructuredBranchAll(step, alt, node, lang, source, predicates, captures, budget, hasStepCaptures, func(next []QueryCapture, finish queryFinish[*Node]) {
				arm = append(arm, queryCompletion[*Node, QueryCapture]{captures: next, finish: finish})
			})
			for _, c := range arm {
				emit(c.captures, c.finish)
			}
			continue
		}
		next := cloneQueryCaptures(captures)
		if q.matchAlternationBranch(step, alt, node, lang, source, predicates, &next, hasStepCaptures) {
			emit(next, queryFinish[*Node]{node: node})
		}
	}
}

// matchAlternationStructuredBranchAll delivers every completion of a
// structured arm to emit, each carrying the captures made before the
// alternation and where the C cursor would finish it. The arm shares the
// caller's work budget.
func (q *Query) matchAlternationStructuredBranchAll(
	step *QueryStep,
	alt *alternativeSymbol,
	node *Node,
	lang *Language,
	source []byte,
	predicates []QueryPredicate,
	captures []QueryCapture,
	budget *queryMatchBudget,
	hasStepCaptures bool,
	emit func([]QueryCapture, queryFinish[*Node]),
) {
	base := cloneQueryCaptures(captures)
	if hasStepCaptures {
		q.appendCaptureIDs(step.captureIDs, node, &base)
		if !q.predicatesStillViable(predicates, base, source) {
			return
		}
	}
	q.matchStepsAllWithParentPredicates(alt.steps, 0, node, nil, -1, lang, source, predicates, base, budget, func(next []QueryCapture, finish queryFinish[*Node]) {
		if len(alt.predicates) == 0 || q.matchesPredicates(alt.predicates, next, lang, source) {
			emit(cloneQueryCaptures(next), finish)
		}
	})
}

func (q *Query) matchChildStepsAll(
	parent *Node,
	steps []QueryStep,
	childSteps []queryChildStepInfo,
	lang *Language,
	source []byte,
	predicates []QueryPredicate,
	captures []QueryCapture,
	finish queryFinish[*Node],
	budget *queryMatchBudget,
	emit func([]QueryCapture, queryFinish[*Node]),
) {
	childCount := nodeChildCountNoMaterialize(parent)
	var childrenBuf [64]*Node
	var children []*Node
	if childCount <= len(childrenBuf) {
		children = childrenBuf[:childCount]
	} else {
		children = make([]*Node, childCount)
	}
	var namedPosByIndexBuf [64]int
	var namedPosByIndex []int
	if childCount <= len(namedPosByIndexBuf) {
		namedPosByIndex = namedPosByIndexBuf[:childCount]
	} else {
		namedPosByIndex = make([]int, childCount)
	}
	namedPos := 0
	for i := 0; i < childCount; i++ {
		entry, ok := nodeChildEntryAtNoMaterialize(parent, i)
		if ok && stackEntryNodeIsNamed(entry) {
			namedPosByIndex[i] = namedPos
			namedPos++
		} else {
			namedPosByIndex[i] = -1
		}
	}

	q.matchChildStepsRecursiveAll(
		parent, children, namedPosByIndex, namedPos-1,
		steps, childSteps, 0, 0, childStepPrevMatch{lastIdx: -1}, queryLevelHold{},
		lang, source, predicates, captures, finish, budget, emit,
	)
}

func (q *Query) matchChildStepsRecursiveAll(
	parent *Node,
	children []*Node,
	namedPosByIndex []int,
	parentLastNamedPos int,
	steps []QueryStep,
	childSteps []queryChildStepInfo,
	childPos int,
	nextChildIdx int,
	prev childStepPrevMatch,
	hold queryLevelHold,
	lang *Language,
	source []byte,
	predicates []QueryPredicate,
	captures []QueryCapture,
	finish queryFinish[*Node],
	budget *queryMatchBudget,
	emit func([]QueryCapture, queryFinish[*Node]),
) {
	if childPos >= len(childSteps) {
		emit(captures, queryHeldFinish(hold, parent, finish, prev.lastIdx, len(captures)))
		return
	}

	cs := childSteps[childPos]
	step := &steps[cs.stepIdx]
	minCount, maxCount, ok := quantifierBounds(step.quantifier)
	if !ok {
		return
	}

	var candidateIndicesBuf [32]int
	candidateIndices := candidateIndicesBuf[:0]
	var candidatesOK bool
	candidateIndices, candidatesOK = q.collectChildCandidateIndices(parent, children, step, cs.field, nextChildIdx, lang, candidateIndices)
	if !candidatesOK {
		return
	}

	if maxCount < 0 || maxCount > len(candidateIndices) {
		maxCount = len(candidateIndices)
	}
	if minCount > len(candidateIndices) {
		return
	}

	for count := maxCount; count >= minCount; count-- {
		emittedForCount := false
		emitForCount := emit
		if step.quantifier != queryQuantifierOne {
			emitForCount = func(captures []QueryCapture, finish queryFinish[*Node]) {
				emittedForCount = true
				emit(captures, finish)
			}
		}

		var tryCombinations func(
			candidatePos int,
			chosen int,
			nextIdx int,
			span childStepNamedSpan,
			current []QueryCapture,
			currentFinish queryFinish[*Node],
		)

		tryCombinations = func(
			candidatePos int,
			chosen int,
			nextIdx int,
			span childStepNamedSpan,
			current []QueryCapture,
			currentFinish queryFinish[*Node],
		) {
			if !budget.charge() {
				return
			}
			if chosen == count {
				if count > 0 && !q.stepAnchorsSatisfied(step, namedPosByIndex, span, prev, parentLastNamedPos) {
					return
				}
				if count > 0 && currentFinish.kind == queryFinishAfterNode {
					last := materializedQueryChild(parent, children, span.lastIdx)
					currentFinish = queryFinishAfterChild(currentFinish, last, parent, span.lastIdx, len(children))
				}
				nextHold := hold.advance(step, count, span, prev, namedPosByIndex, len(current))
				q.matchChildStepsRecursiveAll(
					parent, children, namedPosByIndex, parentLastNamedPos,
					steps, childSteps, childPos+1, nextIdx, advancePrevMatch(prev, step, namedPosByIndex, span), nextHold,
					lang, source, predicates, current, currentFinish, budget, emitForCount,
				)
				return
			}

			remaining := count - chosen
			limit := len(candidateIndices) - remaining
			for i := candidatePos; i <= limit; i++ {
				childIdx := candidateIndices[i]
				child := materializedQueryChild(parent, children, childIdx)
				if child == nil {
					continue
				}

				nextIdxForChoice := nextIdx
				if childIdx+1 > nextIdxForChoice {
					nextIdxForChoice = childIdx + 1
				}

				spanForChoice := span.withChild(childIdx, namedPosByIndex[childIdx])

				q.matchStepsAllWithParentPredicates(
					steps, cs.stepIdx, child, parent, childIdx, lang, source, predicates, current, budget,
					func(next []QueryCapture, nextFinish queryFinish[*Node]) {
						tryCombinations(i+1, chosen+1, nextIdxForChoice, spanForChoice, next, nextFinish)
					},
				)
			}
		}

		tryCombinations(0, 0, nextChildIdx, emptyChildStepNamedSpan(), captures, finish)
		if budget.tripped() {
			return
		}
		if step.quantifier != queryQuantifierOne && emittedForCount {
			return
		}
	}
}

func (q *Query) collectChildCandidateIndices(
	parent *Node,
	children []*Node,
	step *QueryStep,
	field FieldID,
	nextChildIdx int,
	lang *Language,
	dst []int,
) ([]int, bool) {
	fieldName, ok := queryFieldName(field, lang)
	if !ok {
		return dst, false
	}

	collector := childCandidateCollector{
		q:             q,
		parent:        parent,
		children:      children,
		step:          step,
		fieldName:     fieldName,
		nextChildIdx:  nextChildIdx,
		lang:          lang,
		dst:           dst,
		contiguousRun: stepUsesContiguousRun(step),
	}
	return collector.collect(), true
}

type childCandidateCollector struct {
	q             *Query
	parent        *Node
	children      []*Node
	step          *QueryStep
	fieldName     string
	nextChildIdx  int
	lang          *Language
	dst           []int
	contiguousRun bool
	startedRun    bool
}

func (c *childCandidateCollector) collect() []int {
	for i := c.nextChildIdx; i < len(c.children); i++ {
		switch c.candidateState(i) {
		case childCandidateMatch:
			c.dst = append(c.dst, i)
			c.startedRun = true
			if c.fieldEnds(i) {
				return c.dst
			}
		case childCandidateStop:
			return c.dst
		case childCandidateSkip:
			// A child of the field that the step cannot use still ends the wait.
			if c.fieldEnds(i) {
				return c.dst
			}
		}
	}
	return c.dst
}

// fieldEnds is C's rule for a step with a field (C/query.c:4296-4300): after a child that
// fills the field, the state keeps waiting for a later sibling only if the cursor says that
// one can fill the same field (can_have_later_siblings_with_this_field). Otherwise no
// later child is a candidate. C applies the rule to a step that appears once; a repeated
// step walks its own states and is left as it was.
func (c *childCandidateCollector) fieldEnds(childIdx int) bool {
	if c.fieldName == "" || c.step.quantifier != queryQuantifierOne {
		return false
	}
	a := c.parent.ownerArena
	if a == nil || a.ccore == nil || !c.fieldMatches(childIdx) {
		return false
	}
	return !queryChildCanHaveLaterSiblingsWithField(c.parent, childIdx)
}

type childCandidateState uint8

const (
	childCandidateSkip childCandidateState = iota
	childCandidateMatch
	childCandidateStop
)

func (c *childCandidateCollector) candidateState(childIdx int) childCandidateState {
	if c.stackEntryRejects(childIdx) {
		return c.skipOrStop()
	}
	if c.fieldMatches(childIdx) {
		return childCandidateMatch
	}
	return c.skipOrStop()
}

func (c *childCandidateCollector) stackEntryRejects(childIdx int) bool {
	entry, hasEntry := nodeChildEntryAtNoMaterialize(c.parent, childIdx)
	return !hasEntry || !c.q.stackEntryCanMatchStep(c.step, entry, c.lang)
}

func (c *childCandidateCollector) fieldMatches(childIdx int) bool {
	if c.fieldName == "" {
		return true
	}
	if a := c.parent.ownerArena; a != nil && a.ccore != nil {
		field, _ := c.lang.FieldByName(c.fieldName)
		return (publicQueryReader{}).ChildHasField(c.parent, childIdx, field, c.lang)
	}
	return c.parent.FieldNameForChild(childIdx, c.lang) == c.fieldName
}

func (c *childCandidateCollector) skipOrStop() childCandidateState {
	if c.contiguousRun && c.startedRun {
		return childCandidateStop
	}
	return childCandidateSkip
}

func queryFieldName(field FieldID, lang *Language) (string, bool) {
	if field == 0 {
		return "", true
	}
	if int(field) <= 0 || int(field) >= len(lang.FieldNames) {
		return "", false
	}
	fieldName := lang.FieldNames[field]
	return fieldName, fieldName != ""
}

func stepUsesContiguousRun(step *QueryStep) bool {
	return step.quantifier == queryQuantifierZeroOrMore || step.quantifier == queryQuantifierOneOrMore
}

func quantifierBounds(quantifier queryQuantifier) (int, int, bool) {
	switch quantifier {
	case queryQuantifierOne:
		return 1, 1, true
	case queryQuantifierZeroOrOne:
		return 0, 1, true
	case queryQuantifierZeroOrMore:
		return 0, -1, true
	case queryQuantifierOneOrMore:
		return 1, -1, true
	default:
		return 0, 0, false
	}
}

// stepAnchorsSatisfied applies the C query cursor's anchor rules to the
// children a step matched. A leading anchor requires that no named sibling
// sits between the previous matched child and the first child of this
// span; anonymous siblings never break an anchor, except after an unnamed
// wildcard step, which C treats as seeking an immediate match of any node.
// A trailing anchor requires that no named sibling follows the span's last
// child. Both rules apply whether the matched children are named or not,
// which is how C matches `(identifier) . "="`.
func (q *Query) stepAnchorsSatisfied(
	step *QueryStep,
	namedPosByIndex []int,
	span childStepNamedSpan,
	prev childStepPrevMatch,
	parentLastNamedPos int,
) bool {
	if step.anchorBefore {
		if span.firstIdx < 0 {
			return false
		}
		if prev.unnamedWildcard && prev.lastIdx >= 0 {
			if span.firstIdx != prev.lastIdx+1 {
				return false
			}
		} else if namedCountBefore(namedPosByIndex, span.firstIdx) != prev.namedBoundary {
			return false
		}
	}
	if step.anchorAfter {
		if span.lastIdx < 0 {
			return false
		}
		if namedCountBefore(namedPosByIndex, span.lastIdx+1) != parentLastNamedPos+1 {
			return false
		}
	}
	return true
}

// childStepPrevMatch records where the previous child steps ended:
// namedBoundary is the number of named children consumed before the next
// step may start, lastIdx is the index of the last matched child (-1 when
// no child matched yet), and unnamedWildcard reports whether the step that
// matched lastIdx was an unnamed wildcard.
type childStepPrevMatch struct {
	namedBoundary   int
	lastIdx         int
	unnamedWildcard bool
}

// namedCountBefore returns the number of named children with an index
// below idx.
func namedCountBefore(namedPosByIndex []int, idx int) int {
	if idx > len(namedPosByIndex) {
		idx = len(namedPosByIndex)
	}
	for i := idx - 1; i >= 0; i-- {
		if pos := namedPosByIndex[i]; pos >= 0 {
			return pos + 1
		}
	}
	return 0
}

// advancePrevMatch returns the previous-match record after a step matched
// span (or nothing, when span is empty).
func advancePrevMatch(prev childStepPrevMatch, step *QueryStep, namedPosByIndex []int, span childStepNamedSpan) childStepPrevMatch {
	if span.lastIdx < 0 {
		return prev
	}
	return childStepPrevMatch{
		namedBoundary:   namedCountBefore(namedPosByIndex, span.lastIdx+1),
		lastIdx:         span.lastIdx,
		unnamedWildcard: step.symbol == 0 && !step.isNamed && step.textMatch == "" && len(step.alternatives) == 0,
	}
}

func (q *Query) matchChildSteps(
	parent *Node,
	steps []QueryStep,
	childSteps []queryChildStepInfo,
	lang *Language,
	source []byte,
	predicates []QueryPredicate,
	captures *[]QueryCapture,
) bool {
	childCount := nodeChildCountNoMaterialize(parent)
	var childrenBuf [64]*Node
	var children []*Node
	if childCount <= len(childrenBuf) {
		children = childrenBuf[:childCount]
	} else {
		children = make([]*Node, childCount)
	}
	var namedPosByIndexBuf [64]int
	var namedPosByIndex []int
	if childCount <= len(namedPosByIndexBuf) {
		namedPosByIndex = namedPosByIndexBuf[:childCount]
	} else {
		namedPosByIndex = make([]int, childCount)
	}
	namedPos := 0
	for i := 0; i < childCount; i++ {
		entry, ok := nodeChildEntryAtNoMaterialize(parent, i)
		if ok && stackEntryNodeIsNamed(entry) {
			namedPosByIndex[i] = namedPos
			namedPos++
		} else {
			namedPosByIndex[i] = -1
		}
	}
	parentLastNamedPos := namedPos - 1

	budget := newQueryMatchBudget(defaultQueryMatchWorkBudget)
	return q.matchChildStepsRecursive(
		parent, children, namedPosByIndex, parentLastNamedPos,
		steps, childSteps, 0, 0, childStepPrevMatch{lastIdx: -1},
		lang, source, predicates, captures, budget,
	)
}

func (q *Query) matchChildStepsRecursive(
	parent *Node,
	children []*Node,
	namedPosByIndex []int,
	parentLastNamedPos int,
	steps []QueryStep,
	childSteps []queryChildStepInfo,
	childPos int,
	nextChildIdx int,
	prev childStepPrevMatch,
	lang *Language,
	source []byte,
	predicates []QueryPredicate,
	captures *[]QueryCapture,
	budget *queryMatchBudget,
) bool {
	if childPos >= len(childSteps) {
		return true
	}

	var candidateIndicesBuf [32]int
	matcher := childStepMatcher{
		q:                  q,
		parent:             parent,
		children:           children,
		namedPosByIndex:    namedPosByIndex,
		parentLastNamedPos: parentLastNamedPos,
		steps:              steps,
		childSteps:         childSteps,
		childPos:           childPos,
		nextChildIdx:       nextChildIdx,
		prev:               prev,
		lang:               lang,
		source:             source,
		predicates:         predicates,
		captures:           captures,
		candidateIndices:   candidateIndicesBuf[:0],
		budget:             budget,
	}
	if !matcher.prepare() {
		return false
	}
	return matcher.match()
}

type childStepMatcher struct {
	q                  *Query
	parent             *Node
	children           []*Node
	namedPosByIndex    []int
	parentLastNamedPos int
	steps              []QueryStep
	childSteps         []queryChildStepInfo
	childPos           int
	nextChildIdx       int
	prev               childStepPrevMatch
	lang               *Language
	source             []byte
	predicates         []QueryPredicate
	captures           *[]QueryCapture
	budget             *queryMatchBudget

	cs               queryChildStepInfo
	step             *QueryStep
	minCount         int
	maxCount         int
	candidateIndices []int
}

type childStepNamedSpan struct {
	hasNamed bool
	first    int
	last     int
	// firstIdx and lastIdx are the child indices of the span's first and
	// last matched children, or -1 when the span is empty.
	firstIdx int
	lastIdx  int
}

func (m *childStepMatcher) prepare() bool {
	m.cs = m.childSteps[m.childPos]
	m.step = &m.steps[m.cs.stepIdx]
	minCount, maxCount, ok := quantifierBounds(m.step.quantifier)
	if !ok {
		return false
	}

	var candidatesOK bool
	m.candidateIndices, candidatesOK = m.q.collectChildCandidateIndices(
		m.parent, m.children, m.step, m.cs.field, m.nextChildIdx, m.lang, m.candidateIndices,
	)
	if !candidatesOK {
		return false
	}

	if maxCount < 0 || maxCount > len(m.candidateIndices) {
		maxCount = len(m.candidateIndices)
	}
	if minCount > len(m.candidateIndices) {
		return false
	}
	m.minCount = minCount
	m.maxCount = maxCount
	return true
}

func (m *childStepMatcher) match() bool {
	if m.canAggregateFinalStep() {
		return m.matchAggregatedFinalStep()
	}
	return m.matchQuantifierChoices()
}

func (m *childStepMatcher) canAggregateFinalStep() bool {
	return !predicatesCanRejectMatch(m.predicates) &&
		m.childPos == len(m.childSteps)-1 &&
		m.minCount == 1 &&
		m.maxCount == 1 &&
		!m.step.anchorBefore &&
		!m.step.anchorAfter
}

func (m *childStepMatcher) matchAggregatedFinalStep() bool {
	if m.canMatchAggregatedFinalStepWithoutMaterializing() {
		for _, childIdx := range m.candidateIndices {
			span := childStepNamedSpanForIndex(m.namedPosByIndex, childIdx)
			if m.anchorsSatisfied(span) {
				return true
			}
		}
		return false
	}

	any := false
	checkpoint := len(*m.captures)
	for _, childIdx := range m.candidateIndices {
		child := materializedQueryChild(m.parent, m.children, childIdx)
		if child == nil {
			continue
		}
		childCheckpoint := len(*m.captures)
		if !m.q.matchStepWithRollbackAtParentPredicates(
			m.steps, m.cs.stepIdx, child, m.parent, childIdx, m.lang, m.source, nil, m.captures,
		) {
			*m.captures = (*m.captures)[:childCheckpoint]
			continue
		}
		span := childStepNamedSpanForIndex(m.namedPosByIndex, childIdx)
		if !m.anchorsSatisfied(span) {
			*m.captures = (*m.captures)[:childCheckpoint]
			continue
		}
		any = true
	}
	if any {
		return true
	}
	*m.captures = (*m.captures)[:checkpoint]
	return false
}

func (m *childStepMatcher) matchQuantifierChoices() bool {
	for count := m.maxCount; count >= m.minCount; count-- {
		checkpoint := len(*m.captures)
		if m.matchChoiceCombinations(count, 0, 0, m.nextChildIdx, emptyChildStepNamedSpan()) {
			return true
		}

		*m.captures = (*m.captures)[:checkpoint]
		if m.budget.tripped() {
			return false
		}
	}
	return false
}

func (m *childStepMatcher) matchChoiceCombinations(count int, candidatePos int, chosen int, nextIdx int, span childStepNamedSpan) bool {
	if !m.budget.charge() {
		return false
	}
	if chosen == count {
		if !m.anchorsSatisfied(span) {
			return false
		}
		return m.q.matchChildStepsRecursive(
			m.parent, m.children, m.namedPosByIndex, m.parentLastNamedPos,
			m.steps, m.childSteps, m.childPos+1, nextIdx, advancePrevMatch(m.prev, m.step, m.namedPosByIndex, span),
			m.lang, m.source, m.predicates, m.captures, m.budget,
		)
	}

	remaining := count - chosen
	limit := len(m.candidateIndices) - remaining
	for i := candidatePos; i <= limit; i++ {
		childIdx := m.candidateIndices[i]
		child := materializedQueryChild(m.parent, m.children, childIdx)
		if child == nil {
			continue
		}

		childCheckpoint := len(*m.captures)
		if !m.q.matchStepWithRollbackAtParentPredicates(
			m.steps, m.cs.stepIdx, child, m.parent, childIdx, m.lang, m.source, m.predicates, m.captures,
		) {
			continue
		}

		nextIdxForChoice := maxInt(nextIdx, childIdx+1)
		spanForChoice := span.withChild(childIdx, m.namedPosByIndex[childIdx])
		if m.matchChoiceCombinations(count, i+1, chosen+1, nextIdxForChoice, spanForChoice) {
			return true
		}

		*m.captures = (*m.captures)[:childCheckpoint]
	}

	return false
}

func (m *childStepMatcher) anchorsSatisfied(span childStepNamedSpan) bool {
	return m.q.stepAnchorsSatisfied(m.step, m.namedPosByIndex, span, m.prev, m.parentLastNamedPos)
}

func childStepNamedSpanForIndex(namedPosByIndex []int, childIdx int) childStepNamedSpan {
	return emptyChildStepNamedSpan().withChild(childIdx, namedPosByIndex[childIdx])
}

func emptyChildStepNamedSpan() childStepNamedSpan {
	return childStepNamedSpan{first: -1, last: -1, firstIdx: -1, lastIdx: -1}
}

func (s childStepNamedSpan) withChild(childIdx int, namedPos int) childStepNamedSpan {
	if s.firstIdx < 0 {
		s.firstIdx = childIdx
	}
	s.lastIdx = childIdx
	if namedPos < 0 {
		return s
	}
	if !s.hasNamed {
		s.hasNamed = true
		s.first = namedPos
	}
	s.last = namedPos
	return s
}

func maxInt(a int, b int) int {
	if a > b {
		return a
	}
	return b
}

func materializedQueryChild(parent *Node, children []*Node, childIdx int) *Node {
	if childIdx < 0 || childIdx >= len(children) {
		return nil
	}
	child := children[childIdx]
	if child == nil {
		child = nodeChildAtForReason(parent, childIdx, materializeForQuery)
		children[childIdx] = child
	}
	return child
}

func (m *childStepMatcher) canMatchAggregatedFinalStepWithoutMaterializing() bool {
	return len(m.step.captureIDs) == 0 &&
		len(m.step.alternatives) == 0 &&
		m.step.supertype == 0 &&
		!queryStepHasNestedChildren(m.steps, m.cs.stepIdx)
}

func queryStepHasNestedChildren(steps []QueryStep, stepIdx int) bool {
	if stepIdx < 0 || stepIdx+1 >= len(steps) {
		return false
	}
	return steps[stepIdx+1].depth > steps[stepIdx].depth
}

func (q *Query) matchAlternationStep(step *QueryStep, node *Node, parent *Node, childIdx int, lang *Language, source []byte, predicates []QueryPredicate, captures *[]QueryCapture) bool {
	ctx := alternationMatchContext{
		q:               q,
		step:            step,
		node:            node,
		parent:          parent,
		childIdx:        childIdx,
		lang:            lang,
		source:          source,
		predicates:      predicates,
		captures:        captures,
		hasStepCaptures: len(step.captureIDs) > 0,
		nodeNamed:       node.IsNamed(),
	}
	ctx.nodeSymbol = lang.PublicSymbolForNamedness(node.Symbol(), ctx.nodeNamed)
	if idx := step.altIndex; idx != nil {
		return ctx.matchIndexedAlternation(idx)
	}
	return ctx.matchLinearAlternation()
}

type alternationMatchContext struct {
	q               *Query
	step            *QueryStep
	node            *Node
	parent          *Node
	childIdx        int
	lang            *Language
	source          []byte
	predicates      []QueryPredicate
	captures        *[]QueryCapture
	hasStepCaptures bool

	nodeNamed      bool
	nodeSymbol     Symbol
	nodeType       string
	nodeTypeLoaded bool
}

func (c *alternationMatchContext) matchIndexedAlternation(idx *queryAlternationIndex) bool {
	cursor := c.indexedAlternationCursor(idx)
	if !cursor.hasAny() {
		return false
	}
	for {
		nextAlt, sourceKind, ok := cursor.next()
		if !ok {
			return false
		}
		alt := &c.step.alternatives[nextAlt]
		if c.alternativeMatches(alt) {
			return true
		}
		cursor.advance(sourceKind)
	}
}

func (c *alternationMatchContext) matchLinearAlternation() bool {
	for _, alt := range c.step.alternatives {
		if !alternativeMatchesNodeCached(alt, c.node, c.lang, c.nodeSymbol, c.nodeNamed, &c.nodeType, &c.nodeTypeLoaded) {
			continue
		}
		if c.alternativeMatches(&alt) {
			return true
		}
	}
	return false
}

func (c *alternationMatchContext) alternativeMatches(alt *alternativeSymbol) bool {
	if alt.isMissing && !alternativeMatchesNodeCached(*alt, c.node, c.lang, c.nodeSymbol, c.nodeNamed, &c.nodeType, &c.nodeTypeLoaded) {
		return false
	}
	if !c.q.alternativeFieldMatches(alt, c.node, c.parent, c.childIdx, c.lang) {
		return false
	}
	return c.q.matchAlternationBranch(
		c.step, alt, c.node, c.lang, c.source, c.predicates, c.captures, c.hasStepCaptures,
	)
}

func (c *alternationMatchContext) indexedAlternationCursor(idx *queryAlternationIndex) indexedAlternationCursor {
	cursor := indexedAlternationCursor{
		symbolMatches:   idx.bySymbolNamed[alternationSymbolNamedKey(c.nodeSymbol, c.nodeNamed)],
		wildcardMatches: idx.wildcard,
	}
	if !c.nodeNamed && len(idx.byText) > 0 {
		if !c.nodeTypeLoaded {
			c.nodeType = c.node.Type(c.lang)
			c.nodeTypeLoaded = true
		}
		cursor.textMatches = idx.byText[c.nodeType]
	}
	return cursor
}

type indexedAlternativeSource uint8

const (
	indexedAlternativeNone indexedAlternativeSource = iota
	indexedAlternativeSymbol
	indexedAlternativeText
	indexedAlternativeWildcard
)

type indexedAlternationCursor struct {
	symbolMatches   []int
	textMatches     []int
	wildcardMatches []int
	iSym            int
	iText           int
	iWild           int
}

func (c *indexedAlternationCursor) hasAny() bool {
	return len(c.symbolMatches) > 0 || len(c.textMatches) > 0 || len(c.wildcardMatches) > 0
}

func (c *indexedAlternationCursor) next() (int, indexedAlternativeSource, bool) {
	nextAlt := -1
	source := indexedAlternativeNone
	if c.iSym < len(c.symbolMatches) {
		nextAlt = c.symbolMatches[c.iSym]
		source = indexedAlternativeSymbol
	}
	if c.iText < len(c.textMatches) && (nextAlt < 0 || c.textMatches[c.iText] < nextAlt) {
		nextAlt = c.textMatches[c.iText]
		source = indexedAlternativeText
	}
	if c.iWild < len(c.wildcardMatches) && (nextAlt < 0 || c.wildcardMatches[c.iWild] < nextAlt) {
		nextAlt = c.wildcardMatches[c.iWild]
		source = indexedAlternativeWildcard
	}
	return nextAlt, source, source != indexedAlternativeNone
}

func (c *indexedAlternationCursor) advance(source indexedAlternativeSource) {
	switch source {
	case indexedAlternativeSymbol:
		c.iSym++
	case indexedAlternativeText:
		c.iText++
	case indexedAlternativeWildcard:
		c.iWild++
	}
}

func (q *Query) alternativeFieldMatches(alt *alternativeSymbol, node *Node, parent *Node, childIdx int, lang *Language) bool {
	if alt == nil || alt.field == 0 {
		return true
	}
	if parent == nil || childIdx < 0 {
		// Root-level field-constrained patterns (for example `field: (node)`) are
		// matched against each candidate node and must resolve the real parent
		// relationship at match time.
		if linkedParent, linkedIdx, ok := nodeParentLink(node); linkedParent != nil && ok && linkedIdx >= 0 {
			parent = linkedParent
			childIdx = linkedIdx
		} else {
			parent = node.Parent()
			if parent == nil {
				return false
			}
			childIdx = -1
			childCount := nodeChildCountNoMaterialize(parent)
			for i := 0; i < childCount; i++ {
				child := nodeChildAtForReason(parent, i, materializeForQuery)
				if child == node {
					childIdx = i
					break
				}
			}
			if childIdx < 0 {
				return false
			}
		}
	}
	if int(alt.field) <= 0 || int(alt.field) >= len(lang.FieldNames) {
		return false
	}
	fieldName := lang.FieldNames[alt.field]
	if fieldName == "" {
		return false
	}
	if a := parent.ownerArena; a != nil && a.ccore != nil {
		return (publicQueryReader{}).ChildHasField(parent, childIdx, alt.field, lang)
	}
	return parent.FieldNameForChild(childIdx, lang) == fieldName
}

func (q *Query) matchAlternationBranch(
	step *QueryStep,
	alt *alternativeSymbol,
	node *Node,
	lang *Language,
	source []byte,
	predicates []QueryPredicate,
	captures *[]QueryCapture,
	hasStepCaptures bool,
) bool {
	if len(alt.steps) > 0 {
		// Fast path: no alternation-level captures and no branch predicates.
		// The predicate-aware rollback path protects captures from failed branches.
		if !hasStepCaptures && len(alt.predicates) == 0 {
			return q.matchStepWithRollbackPredicates(alt.steps, 0, node, lang, source, predicates, captures)
		}

		checkpoint := len(*captures)
		if hasStepCaptures {
			// Captures on the alternation itself apply regardless of chosen branch.
			q.appendCaptureIDs(step.captureIDs, node, captures)
			if !q.predicatesStillViable(predicates, *captures, source) {
				*captures = (*captures)[:checkpoint]
				return false
			}
		}
		if !q.matchStepWithRollbackPredicates(alt.steps, 0, node, lang, source, predicates, captures) {
			*captures = (*captures)[:checkpoint]
			return false
		}
		if len(alt.predicates) > 0 && !q.matchesPredicates(alt.predicates, *captures, lang, source) {
			*captures = (*captures)[:checkpoint]
			return false
		}
		return true
	}

	// Simple alternation branch captures (no nested structure).
	if !hasStepCaptures && len(alt.captureIDs) == 0 {
		return true
	}
	checkpoint := len(*captures)
	if hasStepCaptures {
		q.appendCaptureIDs(step.captureIDs, node, captures)
		if !q.predicatesStillViable(predicates, *captures, source) {
			*captures = (*captures)[:checkpoint]
			return false
		}
	}
	q.appendCaptureIDs(alt.captureIDs, node, captures)
	if !q.predicatesStillViable(predicates, *captures, source) {
		*captures = (*captures)[:checkpoint]
		return false
	}
	return true
}

func (q *Query) stackEntryCanMatchStep(step *QueryStep, entry stackEntry, lang *Language) bool {
	if !stackEntryHasNode(entry) {
		return false
	}
	nodeNamed := stackEntryNodeIsNamed(entry)
	nodeSymbol := lang.PublicSymbolForNamedness(stackEntryNodeSymbol(entry), nodeNamed)
	if len(step.alternatives) > 0 {
		return stackEntryMatchesAlternatives(step, entry, lang, nodeSymbol, nodeNamed)
	}
	return stackEntryMatchesScalarStep(step, entry, lang, nodeSymbol, nodeNamed)
}

func queryStackEntryTypeName(entry stackEntry, lang *Language) string {
	if stackEntryNodeSymbol(entry) == errorSymbol {
		return "ERROR"
	}
	if lang == nil {
		return ""
	}
	symbol := stackEntryNodeSymbol(entry)
	if int(symbol) >= 0 && int(symbol) < len(lang.SymbolNames) {
		return unescapePunctuationSymbolName(lang.SymbolNames[symbol])
	}
	return ""
}

func alternativeMatchesStackEntry(alt alternativeSymbol, entry stackEntry, lang *Language, nodeSymbol Symbol, nodeNamed bool) bool {
	if alt.symbol == 0 && alt.textMatch == "" {
		if alt.isMissing {
			return stackEntryNodeIsMissing(entry)
		}
		return (!alt.isNamed || nodeNamed) && stackEntryNodeSymbol(entry) != errorSymbol && stackEntryMaySatisfySupertype(entry, lang, alt.supertype)
	}
	if alt.textMatch != "" {
		return !nodeNamed && queryStackEntryTypeName(entry, lang) == alt.textMatch &&
			(!alt.isMissing || stackEntryNodeIsMissing(entry))
	}
	return nodeNamed == alt.isNamed &&
		nodeSymbol == lang.PublicSymbolForNamedness(alt.symbol, alt.isNamed) &&
		(!alt.isMissing || stackEntryNodeIsMissing(entry)) &&
		stackEntryMaySatisfySupertype(entry, lang, alt.supertype)
}

// nodeMatchesStep checks if a single node matches a single step's type/symbol constraint.
func (q *Query) nodeMatchesStep(step *QueryStep, node *Node, lang *Language) bool {
	if len(step.alternatives) > 0 {
		return nodeMatchesAlternatives(step, node, lang)
	}
	return nodeMatchesScalarStep(step, node, lang)
}

func stackEntryMatchesAlternatives(step *QueryStep, entry stackEntry, lang *Language, nodeSymbol Symbol, nodeNamed bool) bool {
	if idx := step.altIndex; idx != nil {
		return indexedAlternativesMatchStackEntry(idx, entry, lang, nodeSymbol, nodeNamed)
	}
	for _, alt := range step.alternatives {
		if alternativeMatchesStackEntry(alt, entry, lang, nodeSymbol, nodeNamed) {
			return true
		}
	}
	return false
}

func indexedAlternativesMatchStackEntry(idx *queryAlternationIndex, entry stackEntry, lang *Language, nodeSymbol Symbol, nodeNamed bool) bool {
	if len(idx.wildcard) > 0 {
		return true
	}
	if len(idx.bySymbolNamed[alternationSymbolNamedKey(nodeSymbol, nodeNamed)]) > 0 {
		return true
	}
	if !nodeNamed && len(idx.byText) > 0 {
		return len(idx.byText[queryStackEntryTypeName(entry, lang)]) > 0
	}
	return false
}

func stackEntryMatchesScalarStep(step *QueryStep, entry stackEntry, lang *Language, nodeSymbol Symbol, nodeNamed bool) bool {
	if step.textMatch != "" {
		if !nodeNamed && queryStackEntryTypeName(entry, lang) == step.textMatch {
			return !step.isMissing || stackEntryNodeIsMissing(entry)
		}
		return false
	}
	if step.symbol == 0 {
		if step.isMissing {
			return stackEntryNodeIsMissing(entry)
		}
		return (!step.isNamed || nodeNamed) && stackEntryNodeSymbol(entry) != errorSymbol && stackEntryMaySatisfySupertype(entry, lang, step.supertype)
	}
	if nodeNamed != step.isNamed || nodeSymbol != lang.PublicSymbolForNamedness(step.symbol, step.isNamed) {
		return false
	}
	return (!step.isMissing || stackEntryNodeIsMissing(entry)) && stackEntryMaySatisfySupertype(entry, lang, step.supertype)
}

func nodeMatchesAlternatives(step *QueryStep, node *Node, lang *Language) bool {
	nodeNamed := node.IsNamed()
	nodeSymbol := lang.PublicSymbolForNamedness(node.Symbol(), nodeNamed)
	if idx := step.altIndex; idx != nil {
		return indexedAlternativesMatchNode(idx, node, lang, nodeSymbol, nodeNamed)
	}

	var nodeType string
	nodeTypeLoaded := false
	for _, alt := range step.alternatives {
		if alternativeMatchesNodeCached(alt, node, lang, nodeSymbol, nodeNamed, &nodeType, &nodeTypeLoaded) {
			return true
		}
	}
	return false
}

func indexedAlternativesMatchNode(idx *queryAlternationIndex, node *Node, lang *Language, nodeSymbol Symbol, nodeNamed bool) bool {
	if len(idx.wildcard) > 0 {
		return true
	}
	if len(idx.bySymbolNamed[alternationSymbolNamedKey(nodeSymbol, nodeNamed)]) > 0 {
		return true
	}
	if !nodeNamed && len(idx.byText) > 0 {
		return len(idx.byText[node.Type(lang)]) > 0
	}
	return false
}

func nodeMatchesScalarStep(step *QueryStep, node *Node, lang *Language) bool {
	if step.textMatch != "" {
		if !node.IsNamed() && node.Type(lang) == step.textMatch {
			return !step.isMissing || node.IsMissing()
		}
		return false
	}

	if step.symbol == 0 {
		if step.isMissing {
			return node.IsMissing()
		}
		// A wildcard never matches an ERROR node (ts_query_cursor__advance).
		if node.IsError() {
			return false
		}
		if step.supertype != 0 && !node.hasSupertype(lang, step.supertype) {
			return false
		}
		return !step.isNamed || node.IsNamed()
	}

	nodeNamed := node.IsNamed()
	if nodeNamed != step.isNamed {
		return false
	}

	if lang.PublicSymbolForNamedness(node.Symbol(), nodeNamed) != lang.PublicSymbolForNamedness(step.symbol, step.isNamed) {
		return false
	}
	if step.isMissing && !node.IsMissing() {
		return false
	}
	if step.supertype != 0 && !node.hasSupertype(lang, step.supertype) {
		return false
	}

	return nodeAbsentFieldsSatisfied(step, node, lang)
}

// stackEntryMaySatisfySupertype is the entry-level prefilter for a supertype
// step. An entry that owns a Node answers from the node's record; any other
// entry defers to the node check after materialization.
func stackEntryMaySatisfySupertype(entry stackEntry, lang *Language, supertype Symbol) bool {
	if supertype == 0 {
		return true
	}
	if n := stackEntryNode(entry); n != nil {
		return n.hasSupertype(lang, supertype)
	}
	return true
}

func nodeAbsentFieldsSatisfied(step *QueryStep, node *Node, lang *Language) bool {
	for _, fid := range step.absentFields {
		if int(fid) <= 0 || int(fid) >= len(lang.FieldNames) {
			return false
		}
		fieldName := lang.FieldNames[fid]
		if fieldName == "" {
			return false
		}
		if node.ChildByFieldName(fieldName, lang) != nil {
			return false
		}
	}

	return true
}

func alternativeMatchesNodeCached(
	alt alternativeSymbol,
	node *Node,
	lang *Language,
	nodeSymbol Symbol,
	nodeNamed bool,
	nodeType *string,
	nodeTypeLoaded *bool,
) bool {
	// Wildcard in alternation `( _ )` should match any node.
	if alt.symbol == 0 && alt.textMatch == "" {
		if alt.isMissing {
			return node.IsMissing()
		}
		if node.IsError() {
			return false
		}
		if alt.supertype != 0 && !node.hasSupertype(lang, alt.supertype) {
			return false
		}
		return !alt.isNamed || nodeNamed
	}

	if alt.textMatch != "" {
		// String match for anonymous nodes.
		if nodeNamed {
			return false
		}
		if !*nodeTypeLoaded {
			*nodeType = node.Type(lang)
			*nodeTypeLoaded = true
		}
		return *nodeType == alt.textMatch && (!alt.isMissing || node.IsMissing())
	}

	return nodeNamed == alt.isNamed &&
		nodeSymbol == lang.PublicSymbolForNamedness(alt.symbol, alt.isNamed) &&
		(!alt.isMissing || node.IsMissing()) &&
		(alt.supertype == 0 || node.hasSupertype(lang, alt.supertype))
}
