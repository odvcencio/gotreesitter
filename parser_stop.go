package gotreesitter

type parseOperationBudgetState struct {
	endBudget func()
}

func (p *Parser) beginParseOperationBudget() parseOperationBudgetState {
	if p == nil {
		return parseOperationBudgetState{}
	}
	if p.cNodeMemoOperationDepth == 0 {
		// Keep retries in one operation warm. Start each independent operation
		// with the same logical cache size so parser reuse cannot change shape.
		if len(p.cNodeMemoCache) > cNodeMemoCacheInitialSize {
			p.cNodeMemoCache = p.cNodeMemoCache[:cNodeMemoCacheInitialSize]
		}
		p.cNodeMemoOperationPeakTier = RecoveryNodeMemoTierNone
		if cold := p.forestDeclineMemo; cold != nil {
			cold.cNodeMemoCollisions = 0
		}
	}
	p.cNodeMemoOperationDepth++
	state := parseOperationBudgetState{}
	if p.needsParseBudget() {
		state.endBudget = p.enterParseBudget()
	}
	return state
}

func (p *Parser) endParseOperationBudget(state parseOperationBudgetState) {
	if state.endBudget != nil {
		state.endBudget()
	}
	if p == nil {
		return
	}
	p.cNodeMemoOperationDepth--
	if p.cNodeMemoOperationDepth == 0 {
		p.finishCNodeMemoParse()
		p.clearSnippetRootMemo()
	}
}

func (p *Parser) parseStopReasonNow() ParseStopReason {
	// Parse loops arm parseBudgetDepth. Retry work can poll cancellation between budgets.
	if p == nil || (p.parseBudgetDepth == 0 && p.cancellationFlag == nil) {
		return ParseStopNone
	}
	if r := p.pollProgressCallback(); r != ParseStopNone {
		return r
	}
	return p.activeParseStopReason()
}

func parseStopReasonIsTerminal(reason ParseStopReason) bool {
	return parseStopReasonIsActive(reason) || reason == ParseStopInvariantViolation
}

// progressOpsPerCall is the cadence of the progress callback on the present engine:
// one call per this many stop checks, as C calls it once per 100 operations
// (C/parser.c:81, :1581).
const progressOpsPerCall = 100

// pollProgressCallback calls the progress callback on the present engine's cadence.
// The core has its own cadence and position and calls the callback itself.
func (p *Parser) pollProgressCallback() ParseStopReason {
	cb := p.progressCallback()
	if cb == nil {
		return ParseStopNone
	}
	cold := p.forestDeclineMemo
	cold.progressOps++
	if cold.progressOps < progressOpsPerCall {
		return ParseStopNone
	}
	cold.progressOps = 0
	if cb(ParseState{CurrentByteOffset: cold.progressOffset}) {
		return p.markActiveParseStopped(ParseStopCancelled)
	}
	return ParseStopNone
}
