package query

// LowerQuantifier describes a step's repetition quantifier for BuildFromAST.
type LowerQuantifier uint8

const (
	LowerQuantifierOne LowerQuantifier = iota
	LowerQuantifierZeroOrOne
	LowerQuantifierZeroOrMore
	LowerQuantifierOneOrMore
)

// LowerAlternative describes one branch of an alternation step in BuildFromAST.
type LowerAlternative struct {
	Symbol     uint16
	Supertype  uint16
	Field      uint16
	IsNamed    bool
	IsMissing  bool
	TextMatch  string
	CaptureIDs []uint16
	Steps      []LowerStep
	ArmPredID  uint16 // 1-based branch-predicate ID when the branch has rejecting arm-local predicates
}

// LowerStep is one node in the preorder-with-depth public query AST fed to BuildFromAST.
type LowerStep struct {
	Symbol          uint16
	Supertype       uint16
	Field           uint16
	AbsentFields    []uint16
	CaptureIDs      []uint16
	GroupCaptureIDs []uint16 // outer captures attached to a synthetic grouped-sibling root
	IsNamed         bool
	IsMissing       bool
	Depth           int
	Quantifier      LowerQuantifier
	AnchorBefore    bool
	AnchorAfter     bool
	Synthetic       bool
	TextMatch       string
	Alternatives    []LowerAlternative
}

// LowerPattern is one top-level pattern fed to BuildFromAST.
type LowerPattern struct {
	StartByte      uint32
	EndByte        uint32
	Steps          []LowerStep
	PredCaptureIDs []uint16 // capture IDs referenced by pattern-level predicates
}

// BuildFromAST lowers a resolved public query AST directly into an executable
// *Query without re-parsing query source. It preserves public capture IDs,
// pattern indices, field fallbacks, unknown anonymous literals, step captures
// up to C's MAX_STEP_CAPTURE_COUNT (3; further captures are dropped as in C)
// and negated fields up to C's MAX_NEGATED_FIELD_COUNT (8; further fields
// are dropped as in C, after validation), and arm-local predicate checks,
// while running C's pattern-map construction, wildcard-root skip, loop-back
// fixup, and parse-table analysis (with AllowImpossiblePatterns).
func BuildFromAST(lang *Language, captures []string, patterns []LowerPattern) *Query {
	if lang != nil {
		lang.ensureInit()
	}
	q := &Query{
		captures:        newSymbolTable(),
		predicateValues: newSymbolTable(),
		negatedFields:   []uint16{0},
		language:        lang,
	}
	for _, name := range captures {
		q.captures.insertName(name)
	}

	for pi, pat := range patterns {
		patternIndex := uint32(pi)
		startStepIndex := uint32(len(q.steps))
		startPredIndex := uint32(len(q.predicateSteps))

		for _, cid := range pat.PredCaptureIDs {
			q.predicateSteps = append(q.predicateSteps, PredicateStep{
				Type:    PredicateStepCapture,
				ValueID: uint32(cid),
			})
		}

		for idx := 0; idx < len(pat.Steps); {
			idx = q.lowerStepTree(pat.Steps, idx, 0, false, false)
		}
		q.steps = append(q.steps, newQueryStep(0, DoneDepth, false))

		qp := queryPattern{
			stepsOffset:          startStepIndex,
			stepsLength:          uint32(len(q.steps)) - startStepIndex,
			predicateStepsOffset: startPredIndex,
			predicateStepsLength: uint32(len(q.predicateSteps)) - startPredIndex,
			startByte:            pat.StartByte,
			endByte:              pat.EndByte,
		}
		q.patterns = append(q.patterns, qp)
		q.captureQuantifiers = append(q.captureQuantifiers, nil)

		if len(pat.Steps) == 0 {
			continue
		}

		// Pattern map population + wildcard-root skip (C/query.c:3094-3145).
		wildcardRootAlt := NoStep
		curStart := startStepIndex
		patternMapIterations := 0
		for {
			patternMapIterations++
			if patternMapIterations > int(qp.stepsLength)+2 || int(curStart) >= len(q.steps) {
				break
			}
			step := &q.steps[curStart]
			if step.symbol == wildcardSymbol && step.depth == 0 && step.field == 0 && !step.isMissing && step.armPredID == 0 && int(curStart+1) < len(q.steps) {
				secondStep := &q.steps[curStart+1]
				if secondStep.symbol != wildcardSymbol && secondStep.depth == 1 && !secondStep.isImmediate && secondStep.armPredID == 0 {
					wildcardRootAlt = step.alternativeIndex
					curStart++
					step = secondStep
					q.hasSkippedWildcardRoot = true
				}
			}

			startDepth := step.depth
			isRooted := startDepth == 0
			for si := curStart + 1; int(si) < len(q.steps); si++ {
				childStep := &q.steps[si]
				if childStep.isDeadEnd {
					break
				}
				if childStep.armPredID != 0 {
					continue
				}
				if childStep.depth == startDepth {
					isRooted = false
					break
				}
			}

			q.patternMapInsert(step.symbol, patternEntry{
				stepIndex:    uint16(curStart),
				patternIndex: uint16(patternIndex),
				isRooted:     isRooted,
			})
			if step.symbol == wildcardSymbol {
				q.wildcardRootPatternCount++
			}

			if step.alternativeIndex != NoStep && uint32(step.alternativeIndex) > curStart {
				curStart = uint32(step.alternativeIndex)
			} else if wildcardRootAlt != NoStep && uint32(wildcardRootAlt) > curStart {
				curStart = uint32(wildcardRootAlt)
				wildcardRootAlt = NoStep
			} else {
				break
			}
		}

		// Fix up quantifier loop-backs inside alternations (C/query.c:3155-3192).
		patStart := qp.stepsOffset
		patEnd := patStart + qp.stepsLength - 1 // exclude DONE
		for i := patStart; i < patEnd; i++ {
			s := &q.steps[i]
			if !s.isPassThrough || !s.isInsideAlternation || s.alternativeIndex == NoStep || uint32(s.alternativeIndex) >= i {
				continue
			}
			targetIdx := uint32(s.alternativeIndex)
			target := q.steps[targetIdx]
			targetAlt := target.alternativeIndex
			if targetAlt == NoStep || uint32(targetAlt) <= targetIdx || uint32(targetAlt) >= patEnd {
				continue
			}

			copyIdx := uint32(len(q.steps))
			copied := target
			copied.alternativeIndex = NoStep
			q.steps = append(q.steps, copied)

			redirect := newQueryStep(0, target.depth, false)
			redirect.isDeadEnd = true
			redirect.alternativeIndex = uint16(targetIdx + 1)
			q.steps = append(q.steps, redirect)

			q.steps[i].alternativeIndex = uint16(copyIdx)
		}
	}

	if lang != nil {
		q.analyzePatterns(true)
	}
	return q
}

func (q *Query) addStepCaptures(stepIdx uint32, capIDs []uint16) {
	step := &q.steps[stepIdx]
	for _, capID := range capIDs {
		step.addCapture(capID)
	}
}

func (q *Query) prependStepCaptures(stepIdx uint32, capIDs []uint16) {
	if len(capIDs) == 0 {
		return
	}
	step := &q.steps[stepIdx]
	var existing []uint16
	for i := 0; i < maxStepCaptureCount; i++ {
		if step.captureIDs[i] == NoStep {
			break
		}
		existing = append(existing, step.captureIDs[i])
		step.captureIDs[i] = NoStep
	}
	q.addStepCaptures(stepIdx, capIDs)
	q.addStepCaptures(stepIdx, existing)
}

func (q *Query) prependCapturesToChain(startIdx, limit int, capIDs []uint16) {
	if len(capIDs) == 0 {
		return
	}
	cur := startIdx
	for cur < limit {
		step := &q.steps[cur]
		if !step.isDeadEnd && !step.isPassThrough && step.armPredID == 0 {
			q.prependStepCaptures(uint32(cur), capIDs)
		}
		next := step.alternativeIndex
		if next == NoStep || int(next) <= cur || int(next) >= limit {
			break
		}
		cur = int(next)
	}
}

func (q *Query) addCapturesToChain(startIdx, limit int, capIDs []uint16) {
	if len(capIDs) == 0 {
		return
	}
	cur := startIdx
	for cur < limit {
		step := &q.steps[cur]
		if !step.isDeadEnd && !step.isPassThrough && step.armPredID == 0 {
			q.addStepCaptures(uint32(cur), capIDs)
		}
		next := step.alternativeIndex
		if next == NoStep || int(next) <= cur || int(next) >= limit {
			break
		}
		cur = int(next)
	}
}

func (q *Query) setFieldOnChain(startIdx, limit int, fieldID uint16) {
	if fieldID == 0 {
		return
	}
	cur := startIdx
	for cur < limit {
		step := &q.steps[cur]
		if !step.isDeadEnd && !step.isPassThrough && step.armPredID == 0 && step.field == 0 {
			step.field = fieldID
		}
		next := step.alternativeIndex
		if next == NoStep || int(next) <= cur || int(next) >= limit {
			break
		}
		cur = int(next)
	}
}

func (q *Query) setLastChildOnChain(startIdx, limit int) {
	cur := startIdx
	for cur < limit {
		step := &q.steps[cur]
		if !step.isDeadEnd && !step.isPassThrough && step.armPredID == 0 {
			step.isLastChild = true
		}
		next := step.alternativeIndex
		if next == NoStep || int(next) <= cur || int(next) >= limit {
			break
		}
		cur = int(next)
	}
}

// lowerAlternativeNullable reports whether an alternation arm can match
// without consuming a node: a steps arm is nullable when every element in
// its sequence is nullable, and a scalar arm consumes its node.
func lowerAlternativeNullable(alt *LowerAlternative) bool {
	if len(alt.Steps) == 0 {
		return false
	}
	return lowerStepsSequenceNullable(alt.Steps, 0, len(alt.Steps))
}

// lowerStepsSequenceNullable reports whether the sibling sequence in
// steps[start:end] (preorder LowerSteps) can match without consuming a
// node. A synthetic sequence is nullable when every direct sibling is
// nullable; an alternation is nullable when an arm is nullable; a
// concrete step consumes its node. '?' and '*' permit zero consumption.
func lowerStepsSequenceNullable(steps []LowerStep, start, end int) bool {
	for i := start; i < end; {
		nullable, next := lowerStepSubtreeNullable(steps, i)
		if !nullable {
			return false
		}
		if next <= i {
			return false
		}
		i = next
	}
	return true
}

func lowerStepSubtreeNullable(steps []LowerStep, idx int) (bool, int) {
	if idx < 0 || idx >= len(steps) {
		return true, idx
	}
	root := &steps[idx]
	endIdx := idx + 1
	for endIdx < len(steps) && steps[endIdx].Depth > root.Depth {
		endIdx++
	}
	if root.Quantifier == LowerQuantifierZeroOrOne || root.Quantifier == LowerQuantifierZeroOrMore {
		return true, endIdx
	}
	bodyNullable := false
	switch {
	case root.Synthetic:
		bodyNullable = lowerStepsSequenceNullable(steps, idx+1, endIdx)
	case len(root.Alternatives) > 0:
		for i := range root.Alternatives {
			if lowerAlternativeNullable(&root.Alternatives[i]) {
				bodyNullable = true
				break
			}
		}
	default:
		bodyNullable = false
	}
	return bodyNullable, endIdx
}

func (q *Query) applyLowerQuantifier(startIdx int, depth uint16, quant LowerQuantifier, isInsideAlt bool, bodyNullable bool) {
	if startIdx < 0 || startIdx >= len(q.steps) {
		return
	}
	// A repetition around a nullable body would create a pass-through
	// back edge forming an executable epsilon cycle (C/query.c:2980-3015
	// contains the analogous links with no guard). Normalize it away
	// for direct BuildFromAST callers, which have no error return:
	// '+' becomes exactly one iteration (whose own '?'/'*' skip links
	// still permit zero) and '*' becomes '?'. Consuming repetition is
	// unchanged. This Go guard claims no C rejection.
	if bodyNullable {
		switch quant {
		case LowerQuantifierOneOrMore:
			return
		case LowerQuantifierZeroOrMore:
			quant = LowerQuantifierZeroOrOne
		}
	}
	switch quant {
	case LowerQuantifierOneOrMore:
		repeatStep := newQueryStep(wildcardSymbol, depth, false)
		repeatStep.isInsideAlternation = isInsideAlt
		repeatStep.alternativeIndex = uint16(startIdx)
		repeatStep.isPassThrough = true
		q.steps = append(q.steps, repeatStep)

	case LowerQuantifierZeroOrMore:
		repeatStep := newQueryStep(wildcardSymbol, depth, false)
		repeatStep.isInsideAlternation = isInsideAlt
		repeatStep.alternativeIndex = uint16(startIdx)
		repeatStep.isPassThrough = true
		q.steps = append(q.steps, repeatStep)

		tail := startIdx
		for {
			next := q.steps[tail].alternativeIndex
			if next == NoStep || int(next) <= tail || int(next) >= len(q.steps)-1 {
				break
			}
			tail = int(next)
		}
		q.steps[tail].alternativeIndex = uint16(len(q.steps))
		q.steps[tail].alternativeIsSkip = true

	case LowerQuantifierZeroOrOne:
		tail := startIdx
		for {
			next := q.steps[tail].alternativeIndex
			if next == NoStep || int(next) <= tail || int(next) >= len(q.steps) {
				break
			}
			tail = int(next)
		}
		q.steps[tail].alternativeIndex = uint16(len(q.steps))
		q.steps[tail].alternativeIsSkip = true
	}
}

func (q *Query) resolveLowerScalar(symbol, supertype uint16, isNamed, isMissing bool, textMatch string) (sym, superSym uint16, named, missing bool) {
	missing = isMissing
	if textMatch != "" {
		if q.language != nil {
			sym = q.language.symbolForName(textMatch, false)
			if sym == 0 {
				for i, name := range q.language.SymbolNames {
					if name != textMatch {
						continue
					}
					if i < len(q.language.SymbolMetadata) && q.language.SymbolMetadata[i].Named {
						continue
					}
					sym = q.language.publicSymbol(uint16(i))
					if sym != 0 {
						break
					}
				}
			}
		}
		if sym == 0 {
			sym = SymNeverMatch
		}
		return sym, 0, false, missing
	}

	if symbol == 0 {
		sym = wildcardSymbol
		if supertype != 0 {
			if q.language != nil {
				superSym = q.language.publicSymbol(supertype)
			} else {
				superSym = supertype
			}
			return sym, superSym, false, missing
		}
		return sym, 0, isNamed, missing
	}

	if symbol == symError {
		return symError, 0, false, missing
	}
	if symbol == SymNeverMatch {
		return SymNeverMatch, 0, false, missing
	}

	if q.language != nil {
		sym = q.language.publicSymbol(symbol)
		if supertype != 0 {
			superSym = q.language.publicSymbol(supertype)
		}
	} else {
		sym = symbol
		superSym = supertype
	}
	return sym, superSym, false, missing
}

func (q *Query) lowerStepTree(steps []LowerStep, idx int, depth uint16, isImmediate bool, isInsideAlt bool) int {
	root := &steps[idx]
	rootASTDepth := root.Depth
	endIdx := idx + 1
	for endIdx < len(steps) && steps[endIdx].Depth > rootASTDepth {
		endIdx++
	}

	startIdx := len(q.steps)
	imm := isImmediate || root.AnchorBefore

	switch {
	case root.Synthetic:
		first := true
		lastChildStart := -1
		for c := idx + 1; c < endIdx; {
			childStart := len(q.steps)
			childImm := steps[c].AnchorBefore
			if first {
				childImm = childImm || imm
				first = false
			}
			c = q.lowerStepTree(steps, c, depth, childImm, isInsideAlt)
			lastChildStart = childStart
		}
		limit := len(q.steps)
		if root.AnchorAfter && lastChildStart >= 0 {
			q.setLastChildOnChain(lastChildStart, limit)
		}
		if root.Field != 0 {
			q.setFieldOnChain(startIdx, limit, root.Field)
		}
		if len(root.CaptureIDs) > 0 {
			q.addCapturesToChain(startIdx, limit, root.CaptureIDs)
		}
		if len(root.GroupCaptureIDs) > 0 {
			q.addCapturesToChain(startIdx, limit, root.GroupCaptureIDs)
		}
		q.applyLowerQuantifier(startIdx, depth, root.Quantifier, isInsideAlt, lowerStepsSequenceNullable(steps, idx+1, endIdx))

	case len(root.Alternatives) > 0:
		var branchStarts []int
		hasHoistedSkip := false
		for i := range root.Alternatives {
			alt := &root.Alternatives[i]
			branchStart := len(q.steps)
			if len(alt.Steps) > 0 {
				for k := 0; k < len(alt.Steps); {
					stepImm := alt.Steps[k].AnchorBefore
					if k == 0 {
						stepImm = stepImm || imm
					}
					k = q.lowerStepTree(alt.Steps, k, depth, stepImm, true)
				}
				branchLimit := len(q.steps)
				if alt.Field != 0 {
					q.setFieldOnChain(branchStart, branchLimit, alt.Field)
				}
			} else {
				sym, superSym, named, missing := q.resolveLowerScalar(alt.Symbol, alt.Supertype, alt.IsNamed, alt.IsMissing, alt.TextMatch)
				s := newQueryStep(sym, depth, imm)
				s.supertypeSymbol = superSym
				s.isNamed = named
				s.isMissing = missing
				s.field = alt.Field
				s.isInsideAlternation = true
				q.steps = append(q.steps, s)
				if len(alt.CaptureIDs) > 0 {
					q.addStepCaptures(uint32(branchStart), alt.CaptureIDs)
				}
			}
			if alt.ArmPredID != 0 {
				armStep := newQueryStep(0, depth, false)
				armStep.armPredID = alt.ArmPredID
				armStep.isInsideAlternation = true
				q.steps = append(q.steps, armStep)
			}
			branchStarts = append(branchStarts, branchStart)
			q.steps = append(q.steps, newQueryStep(0, depth, false))
		}
		q.steps = q.steps[:len(q.steps)-1]

		for i := 0; i < len(branchStarts)-1; i++ {
			stepIdx := branchStarts[i]
			nextStepIdx := branchStarts[i+1]
			endStepIdx := nextStepIdx - 1
			q.steps[endStepIdx].alternativeIndex = uint16(len(q.steps))
			q.steps[endStepIdx].isDeadEnd = true

			tail := stepIdx
			for {
				next := q.steps[tail].alternativeIndex
				if next == NoStep || int(next) <= tail || int(next) >= endStepIdx {
					break
				}
				tail = int(next)
			}
			if q.steps[tail].alternativeIsSkip && int(q.steps[tail].alternativeIndex) == endStepIdx {
				hasHoistedSkip = true
				q.steps[tail].alternativeIsSkip = false
			}
			q.steps[tail].alternativeIndex = uint16(nextStepIdx)
		}

		limit := len(q.steps)
		if root.Field != 0 {
			q.setFieldOnChain(startIdx, limit, root.Field)
		}
		if len(root.CaptureIDs) > 0 {
			q.prependCapturesToChain(startIdx, limit, root.CaptureIDs)
		}
		if len(root.GroupCaptureIDs) > 0 {
			q.addCapturesToChain(startIdx, limit, root.GroupCaptureIDs)
		}
		if root.AnchorAfter {
			q.setLastChildOnChain(startIdx, limit)
		}
		alternationNullable := false
		for i := range root.Alternatives {
			if lowerAlternativeNullable(&root.Alternatives[i]) {
				alternationNullable = true
				break
			}
		}
		// Normalize a nullable repetition before deciding whether to
		// restore the hoisted skip: '+' over a nullable alternation
		// becomes exactly one iteration (applyLowerQuantifier), and
		// that one iteration must keep the skip so it can match
		// empty; '*' over a nullable alternation becomes '?'.
		effectiveQuantifier := root.Quantifier
		if alternationNullable {
			switch effectiveQuantifier {
			case LowerQuantifierOneOrMore:
				effectiveQuantifier = LowerQuantifierOne
			case LowerQuantifierZeroOrMore:
				effectiveQuantifier = LowerQuantifierZeroOrOne
			}
		}
		if hasHoistedSkip && effectiveQuantifier == LowerQuantifierOne {
			effectiveQuantifier = LowerQuantifierZeroOrOne
		}
		q.applyLowerQuantifier(startIdx, depth, effectiveQuantifier, isInsideAlt, alternationNullable)

	default:
		sym, superSym, named, missing := q.resolveLowerScalar(root.Symbol, root.Supertype, root.IsNamed, root.IsMissing, root.TextMatch)
		absentValid := true
		if len(root.AbsentFields) > 0 {
			for _, fid := range root.AbsentFields {
				if fid == 0 || q.language == nil || int(fid) >= len(q.language.FieldNames) || q.language.FieldNames[fid] == "" {
					absentValid = false
					break
				}
			}
			if !absentValid {
				sym = SymNeverMatch
			}
		}

		s := newQueryStep(sym, depth, imm)
		s.supertypeSymbol = superSym
		s.isNamed = named
		s.isMissing = missing
		s.field = root.Field
		s.isLastChild = root.AnchorAfter
		s.isInsideAlternation = isInsideAlt
		q.steps = append(q.steps, s)

		if len(root.CaptureIDs) > 0 {
			q.addStepCaptures(uint32(startIdx), root.CaptureIDs)
		}
		if len(root.GroupCaptureIDs) > 0 {
			q.addStepCaptures(uint32(startIdx), root.GroupCaptureIDs)
		}
		if len(root.AbsentFields) > 0 && absentValid {
			// C keeps only the first MAX_NEGATED_FIELD_COUNT negated
			// fields per step (C/query.c:2732-2735); later fields were
			// still validated above, but are not stored or checked.
			absent := root.AbsentFields
			if len(absent) > maxNegatedFieldCount {
				absent = absent[:maxNegatedFieldCount]
			}
			q.addNegatedFields(uint16(startIdx), absent)
		}

		for c := idx + 1; c < endIdx; {
			c = q.lowerStepTree(steps, c, depth+1, false, isInsideAlt)
		}
		// A concrete scalar consumes its node, so its body is not nullable.
		q.applyLowerQuantifier(startIdx, depth, root.Quantifier, isInsideAlt, false)
	}

	return endIdx
}
