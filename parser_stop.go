package gotreesitter

type parseOperationBudgetState struct {
	endBudget func()
}

func (p *Parser) beginParseOperationBudget() parseOperationBudgetState {
	if p == nil {
		return parseOperationBudgetState{}
	}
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
}

func (p *Parser) parseStopReasonNow() ParseStopReason {
	if p == nil || (p.parseBudgetDepth == 0 && p.cancellationFlag == nil) {
		return ParseStopNone
	}
	return p.activeParseStopReason()
}

func parseStopReasonIsTerminal(reason ParseStopReason) bool {
	return parseStopReasonIsActive(reason) || reason == ParseStopInvariantViolation
}
