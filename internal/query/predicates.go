package query

import (
	"bytes"
	"regexp"
)

// Standard tree-sitter text predicates evaluated over source bytes, matching
// go-tree-sitter's QueryMatch.SatisfiesTextPredicate
// (cgo_harness/internal/coracle/query.go:904-1053).

type textPredicateKind uint8

const (
	textPredEqCapture textPredicateKind = iota
	textPredEqString
	textPredMatchString
	textPredAnyString
)

type textPredicate struct {
	kind          textPredicateKind
	captureID     uint16
	otherCapture  uint16
	literal       []byte
	literals      [][]byte
	regex         *regexp.Regexp
	positive      bool
	matchAllNodes bool
}

func (q *Query) compileTextPredicates() {
	n := int(q.PatternCount())
	hasAny := false
	for p := 0; p < n; p++ {
		if len(q.PredicatesForPattern(uint32(p))) > 0 {
			hasAny = true
			break
		}
	}
	if !hasAny {
		return
	}
	q.textPredicates = make([][]textPredicate, n)
	for p := 0; p < n; p++ {
		steps := q.PredicatesForPattern(uint32(p))
		if len(steps) == 0 {
			continue
		}
		var preds []textPredicate
		start := 0
		for i, st := range steps {
			if st.Type != PredicateStepDone {
				continue
			}
			row := steps[start:i]
			start = i + 1
			if len(row) == 0 || row[0].Type != PredicateStepString {
				continue
			}
			op := q.StringValueForID(row[0].ValueID)
			args := row[1:]
			switch op {
			case "eq?", "not-eq?", "any-eq?", "any-not-eq?":
				if len(args) != 2 || args[0].Type != PredicateStepCapture {
					continue
				}
				positive := op == "eq?" || op == "any-eq?"
				matchAll := op == "eq?" || op == "not-eq?"
				if args[1].Type == PredicateStepCapture {
					preds = append(preds, textPredicate{
						kind:          textPredEqCapture,
						captureID:     uint16(args[0].ValueID),
						otherCapture:  uint16(args[1].ValueID),
						positive:      positive,
						matchAllNodes: matchAll,
					})
				} else if args[1].Type == PredicateStepString {
					preds = append(preds, textPredicate{
						kind:          textPredEqString,
						captureID:     uint16(args[0].ValueID),
						literal:       []byte(q.StringValueForID(args[1].ValueID)),
						positive:      positive,
						matchAllNodes: matchAll,
					})
				}
			case "match?", "not-match?", "any-match?", "any-not-match?":
				if len(args) != 2 || args[0].Type != PredicateStepCapture || args[1].Type != PredicateStepString {
					continue
				}
				re, err := regexp.Compile(q.StringValueForID(args[1].ValueID))
				if err != nil {
					continue
				}
				preds = append(preds, textPredicate{
					kind:          textPredMatchString,
					captureID:     uint16(args[0].ValueID),
					regex:         re,
					positive:      op == "match?" || op == "any-match?",
					matchAllNodes: op == "match?" || op == "not-match?",
				})
			case "any-of?", "not-any-of?":
				if len(args) < 2 || args[0].Type != PredicateStepCapture {
					continue
				}
				var lits [][]byte
				ok := true
				for _, a := range args[1:] {
					if a.Type != PredicateStepString {
						ok = false
						break
					}
					lits = append(lits, []byte(q.StringValueForID(a.ValueID)))
				}
				if ok {
					preds = append(preds, textPredicate{
						kind:      textPredAnyString,
						captureID: uint16(args[0].ValueID),
						literals:  lits,
						positive:  op == "any-of?",
					})
				}
			}
		}
		if len(preds) > 0 {
			q.textPredicates[p] = preds
		}
	}
}

// SatisfiesTextPredicates evaluates standard tree-sitter text predicates
// (#eq?, #not-eq?, #any-eq?, #any-not-eq?, #match?, #not-match?, #any-match?,
// #any-not-match?, #any-of?, #not-any-of?) on m against src without allocating.
func (c *GenericCursor[N, TC]) SatisfiesTextPredicates(m GenericMatch[N], src []byte) bool {
	if c.query == nil {
		return true
	}
	c.query.textPredicatesOnce.Do(c.query.compileTextPredicates)
	if int(m.PatternIndex) >= len(c.query.textPredicates) {
		return true
	}
	preds := c.query.textPredicates[m.PatternIndex]
	if len(preds) == 0 {
		return true
	}
	for i := range preds {
		if !c.evalTextPredicate(&preds[i], m.Captures, src) {
			return false
		}
	}
	return true
}

func (c *GenericCursor[N, TC]) nodeSlice(cap GenericCapture[N], src []byte) []byte {
	start, end := cap.StartByte, cap.EndByte
	if uint64(end) > uint64(len(src)) {
		end = uint32(len(src))
	}
	if start > end {
		return nil
	}
	return src[start:end]
}

func (c *GenericCursor[N, TC]) evalTextPredicate(p *textPredicate, captures []GenericCapture[N], src []byte) bool {
	switch p.kind {
	case textPredEqCapture:
		i, j := 0, 0
		for {
			for i < len(captures) && captures[i].Index != p.captureID {
				i++
			}
			for j < len(captures) && captures[j].Index != p.otherCapture {
				j++
			}
			if i >= len(captures) || j >= len(captures) {
				return i >= len(captures) && j >= len(captures)
			}
			eq := bytes.Equal(c.nodeSlice(captures[i], src), c.nodeSlice(captures[j], src))
			if eq != p.positive && p.matchAllNodes {
				return false
			}
			if eq == p.positive && !p.matchAllNodes {
				return true
			}
			i++
			j++
		}

	case textPredEqString:
		for _, cap := range captures {
			if cap.Index != p.captureID {
				continue
			}
			eq := bytes.Equal(c.nodeSlice(cap, src), p.literal)
			if eq != p.positive && p.matchAllNodes {
				return false
			}
			if eq == p.positive && !p.matchAllNodes {
				return true
			}
		}
		return true

	case textPredMatchString:
		for _, cap := range captures {
			if cap.Index != p.captureID {
				continue
			}
			matched := p.regex.Match(c.nodeSlice(cap, src))
			if matched != p.positive && p.matchAllNodes {
				return false
			}
			if matched == p.positive && !p.matchAllNodes {
				return true
			}
		}
		return true

	case textPredAnyString:
		for _, cap := range captures {
			if cap.Index != p.captureID {
				continue
			}
			text := c.nodeSlice(cap, src)
			matched := false
			for _, lit := range p.literals {
				if bytes.Equal(text, lit) {
					matched = true
					break
				}
			}
			if matched != p.positive {
				return false
			}
		}
		return true
	}
	return false
}

// NextMatchWithText returns the next match that satisfies the query's standard
// text predicates (matching go-tree-sitter's QueryMatches.Next,
// cgo_harness/internal/coracle/query.go:1008-1026).
func (c *Cursor) NextMatchWithText(src []byte) (NodeMatch, bool) {
	for {
		m, ok := c.NextMatch()
		if !ok {
			return NodeMatch{}, false
		}
		if c.SatisfiesTextPredicates(m, src) {
			return m, true
		}
	}
}

// NextCaptureWithText returns the next capture whose match satisfies the
// query's standard text predicates, removing failing matches via RemoveMatch
// (matching go-tree-sitter's QueryCaptures.Next,
// cgo_harness/internal/coracle/query.go:1034-1053).
func (c *Cursor) NextCaptureWithText(src []byte) (NodeMatch, uint32, bool) {
	for {
		m, idx, ok := c.NextCapture()
		if !ok {
			return NodeMatch{}, 0, false
		}
		if c.SatisfiesTextPredicates(m, src) {
			return m, idx, true
		}
		c.RemoveMatch(m.ID)
	}
}
