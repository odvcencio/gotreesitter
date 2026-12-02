package gotreesitter

import (
	"sync/atomic"
	"time"
)

type parseStopCheck func() ParseStopReason

func parseStopReasonIsActive(reason ParseStopReason) bool {
	switch reason {
	case ParseStopTimeout, ParseStopCancelled:
		return true
	default:
		return false
	}
}

func (p *Parser) enterParseBudget() func() {
	if !p.needsParseBudget() {
		return func() {}
	}
	return p.enterParseBudgetAt(time.Now())
}

func (p *Parser) enterParseBudgetAt(start time.Time) func() {
	if p == nil {
		return func() {}
	}
	if !p.needsParseBudget() {
		return func() {}
	}
	prevDepth := p.parseBudgetDepth
	prevDeadline := p.parseDeadline
	prevStopped := p.parseStoppedReason

	if prevDepth == 0 {
		p.parseStoppedReason = ParseStopNone
		if p.timeoutMicros > 0 {
			p.parseDeadline = start.Add(time.Duration(p.timeoutMicros) * time.Microsecond)
		} else {
			p.parseDeadline = time.Time{}
		}
	}
	p.parseBudgetDepth = prevDepth + 1

	return func() {
		p.parseBudgetDepth = prevDepth
		p.parseDeadline = prevDeadline
		p.parseStoppedReason = prevStopped
	}
}

func (p *Parser) needsParseBudget() bool {
	return p != nil && (p.parseBudgetDepth > 0 || p.timeoutMicros > 0 || p.cancellationFlag != nil || p.progressCallback() != nil)
}

func (p *Parser) activeParseStopCheck() parseStopCheck {
	if p == nil || !p.needsParseBudget() {
		return nil
	}
	if p.activeParseStopCheckFn == nil {
		p.activeParseStopCheckFn = p.activeParseStopReason
	}
	return p.activeParseStopCheckFn
}

func (p *Parser) activeParseStopReason() ParseStopReason {
	if p == nil {
		return ParseStopNone
	}
	if !p.needsParseBudget() {
		return ParseStopNone
	}
	if parseStopReasonIsActive(p.parseStoppedReason) {
		return p.parseStoppedReason
	}
	if flag := p.cancellationFlag; flag != nil && atomic.LoadUint32(flag) != 0 {
		return p.markActiveParseStopped(ParseStopCancelled)
	}
	if !p.parseDeadline.IsZero() && !time.Now().Before(p.parseDeadline) {
		return p.markActiveParseStopped(ParseStopTimeout)
	}
	return ParseStopNone
}

func (p *Parser) markActiveParseStopped(reason ParseStopReason) ParseStopReason {
	if p == nil || !parseStopReasonIsActive(reason) {
		return ParseStopNone
	}
	if !parseStopReasonIsActive(p.parseStoppedReason) {
		p.parseStoppedReason = reason
	}
	return p.parseStoppedReason
}

func (p *Parser) remainingTimeoutMicros() uint64 {
	if p == nil || p.timeoutMicros == 0 {
		return 0
	}
	if p.parseBudgetDepth == 0 || p.parseDeadline.IsZero() {
		return p.timeoutMicros
	}
	remaining := time.Until(p.parseDeadline)
	if remaining <= 0 {
		p.markActiveParseStopped(ParseStopTimeout)
		return 1
	}
	micros := remaining / time.Microsecond
	if micros <= 0 {
		return 1
	}
	return uint64(micros)
}
