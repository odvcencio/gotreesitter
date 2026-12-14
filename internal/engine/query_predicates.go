package engine

import (
	"unicode"
	"unicode/utf8"
)

func (q *Query) matchesPredicates(predicates []QueryPredicate, captures []QueryCapture, lang *Language, source []byte) bool {
	return matchesPredicatesWithReader(q, predicates, captures, lang, source, publicQueryReader{})
}

func (q *Query) predicatesStillViable(predicates []QueryPredicate, captures []QueryCapture, source []byte) bool {
	return predicatesStillViableWithReader(q, predicates, captures, source, publicQueryReader{})
}

func (q *Query) applyDirectives(predicates []QueryPredicate, captures []QueryCapture, source []byte) []QueryCapture {
	return applyDirectivesWithReader(q, predicates, captures, source, publicQueryReader{})
}

func matchesPredicatesWithReader[N comparable, C any, R queryNodeReader[N, C]](q *Query, predicates []QueryPredicate, captures []C, lang *Language, source []byte, reader R) bool {
	for _, pred := range predicates {
		if !matchesPredicateWithReader(q, pred, captures, lang, source, reader) {
			return false
		}
	}
	return true
}

func matchesPredicateWithReader[N comparable, C any, R queryNodeReader[N, C]](q *Query, pred QueryPredicate, captures []C, lang *Language, source []byte, reader R) bool {
	switch pred.kind {
	case predicateEq:
		return equalityPredicateMatchesWithReader(pred, captures, source, true, true, reader)
	case predicateNotEq:
		return equalityPredicateMatchesWithReader(pred, captures, source, false, true, reader)
	case predicateMatch, predicateLuaMatch:
		return regexPredicateMatchesWithReader(pred, captures, source, true, true, reader)
	case predicateNotMatch:
		return regexPredicateMatchesWithReader(pred, captures, source, false, true, reader)
	case predicateAnyEq:
		return equalityPredicateMatchesWithReader(pred, captures, source, true, false, reader)
	case predicateAnyNotEq:
		return equalityPredicateMatchesWithReader(pred, captures, source, false, false, reader)
	case predicateAnyMatch:
		return regexPredicateMatchesWithReader(pred, captures, source, true, false, reader)
	case predicateAnyNotMatch:
		return regexPredicateMatchesWithReader(pred, captures, source, false, false, reader)
	case predicateAnyOf:
		return anyOfPredicateMatchesWithReader(pred, captures, source, true, reader)
	case predicateNotAnyOf:
		return anyOfPredicateMatchesWithReader(pred, captures, source, false, reader)
	case predicateHasAncestor:
		return ancestorPredicateMatchesWithReader(pred, captures, lang, false, reader)
	case predicateNotHasAncestor:
		return ancestorPredicateMatchesWithReader(pred, captures, lang, true, reader)
	case predicateHasParent:
		return parentPredicateMatchesWithReader(pred, captures, lang, false, reader)
	case predicateNotHasParent:
		return parentPredicateMatchesWithReader(pred, captures, lang, true, reader)
	case predicateIs, predicateIsNot:
		return true
	case predicateCount:
		return countPredicateMatchesWithReader(pred, captures, reader)
	case predicateIsExported:
		text, ok := captureTextWithReader(pred.leftCapture, captures, source, reader)
		return ok && textIsExported(text)
	case predicateSet, predicateOffset, predicateSelectAdjacent, predicateStrip:
		return true
	default:
		return false
	}
}

func predicatesStillViableWithReader[N comparable, C any, R queryNodeReader[N, C]](q *Query, predicates []QueryPredicate, captures []C, source []byte, reader R) bool {
	for _, pred := range predicates {
		switch pred.kind {
		case predicateEq, predicateNotEq:
			left, leftOK := captureTextWithReader(pred.leftCapture, captures, source, reader)
			right, rightOK := predicateRightTextWithReader(pred, captures, source, reader)
			if leftOK && rightOK && ((left == right) != (pred.kind == predicateEq)) {
				return false
			}
		case predicateMatch, predicateLuaMatch, predicateNotMatch:
			left, ok := captureTextWithReader(pred.leftCapture, captures, source, reader)
			if ok {
				matched := pred.regex != nil && pred.regex.MatchString(left)
				if matched != (pred.kind != predicateNotMatch) {
					return false
				}
			}
		case predicateAnyOf, predicateNotAnyOf:
			left, ok := captureTextWithReader(pred.leftCapture, captures, source, reader)
			if ok && (stringInList(left, pred.values) != (pred.kind == predicateAnyOf)) {
				return false
			}
		case predicateIsExported:
			text, ok := captureTextWithReader(pred.leftCapture, captures, source, reader)
			if ok && !textIsExported(text) {
				return false
			}
		}
	}
	return true
}

func predicatesCanRejectMatch(predicates []QueryPredicate) bool {
	for _, pred := range predicates {
		switch pred.kind {
		case predicateSet, predicateOffset, predicateSelectAdjacent, predicateStrip, predicateIs, predicateIsNot:
		default:
			return true
		}
	}
	return false
}

func applyDirectivesWithReader[N comparable, C any, R queryNodeReader[N, C]](q *Query, predicates []QueryPredicate, captures []C, source []byte, reader R) []C {
	for _, pred := range predicates {
		switch pred.kind {
		case predicateSelectAdjacent:
			captures = applySelectAdjacentWithReader(pred, captures, reader)
		case predicateStrip:
			captures = applyStripWithReader(pred, captures, source, reader)
		case predicateOffset:
			captures = applyOffsetWithReader(pred, captures, source, reader)
		}
	}
	return captures
}

type captureBoundary struct{ start, end uint32 }

func applySelectAdjacent(pred QueryPredicate, captures []QueryCapture) []QueryCapture {
	return applySelectAdjacentWithReader(pred, captures, publicQueryReader{})
}

func applySelectAdjacentWithReader[N comparable, C any, R queryNodeReader[N, C]](pred QueryPredicate, captures []C, reader R) []C {
	var inline [8]captureBoundary
	anchors := inline[:0]
	for _, capture := range captures {
		node := reader.CaptureNode(capture)
		if reader.CaptureName(capture) == pred.rightCapture && !reader.IsNil(node) {
			anchors = append(anchors, captureBoundary{reader.StartByte(node), reader.EndByte(node)})
		}
	}
	out := captures[:0]
	for _, capture := range captures {
		if reader.CaptureName(capture) != pred.leftCapture {
			out = append(out, capture)
			continue
		}
		node := reader.CaptureNode(capture)
		adjacent := false
		if !reader.IsNil(node) {
			start, end := reader.StartByte(node), reader.EndByte(node)
			for _, anchor := range anchors {
				if end == anchor.start || start == anchor.end {
					adjacent = true
					break
				}
			}
		}
		if adjacent {
			out = append(out, capture)
		}
	}
	return out
}

// directiveCaptureScratch holds the working copy that directiveCaptureAt
// reuses between calls.
type directiveCaptureScratch struct {
	caps []QueryCapture
	pos  []int
}

// directivesNeedWholeList reports whether preds need the whole capture
// list for directives. That is the case when one #select-adjacent!'s left
// capture is another one's right capture, because then the order of
// filtering decides which anchors remain.
func directivesNeedWholeList(preds []QueryPredicate) bool {
	for i, a := range preds {
		if a.kind != predicateSelectAdjacent {
			continue
		}
		for j, b := range preds {
			if i == j || b.kind != predicateSelectAdjacent {
				continue
			}
			if a.leftCapture == b.rightCapture {
				return true
			}
		}
	}
	return false
}

func hasSelectAdjacentFor(preds []QueryPredicate, captureName string) bool {
	for _, pred := range preds {
		if pred.kind == predicateSelectAdjacent && pred.leftCapture == captureName {
			return true
		}
	}
	return false
}

// adjacentToCaptureNamed reports whether left is next to a capture named
// rightCapture in caps, with the same rule as applySelectAdjacentWithReader:
// the end of one is the start of the other.
func adjacentToCaptureNamed(left QueryCapture, rightCapture string, caps []QueryCapture) bool {
	if left.Node == nil {
		return false
	}
	start, end := left.Node.StartByte(), left.Node.EndByte()
	for _, capture := range caps {
		if capture.CaptureName != rightCapture || capture.Node == nil {
			continue
		}
		if end == capture.Node.StartByte() || start == capture.Node.EndByte() {
			return true
		}
	}
	return false
}

// directiveCaptureAtOne applies preds' directives to one capture and
// returns the result, or ok=false when #select-adjacent! drops it.
// #strip! and #offset! run on a one-element slice holding the capture, so
// their work is per capture, not per match. #select-adjacent! drops the
// capture only when its name is the directive's left capture and
// adjacentToAnchor, which scans for captures named by the directive's
// right capture, finds none next to it. The caller uses the whole-list
// directiveCaptureAt instead when directivesNeedWholeList reports true.
func (q *Query) directiveCaptureAtOne(preds []QueryPredicate, capture QueryCapture, source []byte, scratch *directiveCaptureScratch, adjacentToAnchor func(rightCapture string, left QueryCapture) bool) (QueryCapture, bool) {
	work := append(scratch.caps[:0], capture)
	for _, pred := range preds {
		switch pred.kind {
		case predicateSelectAdjacent:
			if work[0].CaptureName == pred.leftCapture && (adjacentToAnchor == nil || !adjacentToAnchor(pred.rightCapture, work[0])) {
				scratch.caps = work
				return QueryCapture{}, false
			}
		case predicateStrip:
			work = applyStrip(pred, work, source)
		case predicateOffset:
			work = applyOffsetWithReader(pred, work, source, publicQueryReader{})
		}
	}
	scratch.caps = work
	return work[0], true
}

// directiveCaptureAt applies preds' directives to caps exactly as
// applyDirectives does and returns the result for the capture that was at
// position idx of caps, or ok=false when #select-adjacent! drops it. caps is
// not modified.
func (q *Query) directiveCaptureAt(preds []QueryPredicate, caps []QueryCapture, idx int, source []byte, scratch *directiveCaptureScratch) (QueryCapture, bool) {
	work := append(scratch.caps[:0], caps...)
	pos := scratch.pos[:0]
	for i := range caps {
		pos = append(pos, i)
	}
	for _, pred := range preds {
		switch pred.kind {
		case predicateSelectAdjacent:
			work, pos = applySelectAdjacentIndexed(pred, work, pos)
		case predicateStrip:
			work = applyStrip(pred, work, source)
		case predicateOffset:
			work = applyOffsetWithReader(pred, work, source, publicQueryReader{})
		}
	}
	scratch.caps, scratch.pos = work, pos
	for j, p := range pos {
		if p == idx {
			return work[j], true
		}
	}
	return QueryCapture{}, false
}

// applySelectAdjacentIndexed is applySelectAdjacent that also filters pos,
// the original position of each capture, in step with captures.
func applySelectAdjacentIndexed(pred QueryPredicate, captures []QueryCapture, pos []int) ([]QueryCapture, []int) {
	var inline [8]captureBoundary
	anchors := inline[:0]
	for _, capture := range captures {
		if capture.CaptureName == pred.rightCapture && capture.Node != nil {
			anchors = append(anchors, captureBoundary{capture.Node.StartByte(), capture.Node.EndByte()})
		}
	}
	out := captures[:0]
	outPos := pos[:0]
	for i, capture := range captures {
		keep := capture.CaptureName != pred.leftCapture
		if !keep && capture.Node != nil {
			start, end := capture.Node.StartByte(), capture.Node.EndByte()
			for _, anchor := range anchors {
				if end == anchor.start || start == anchor.end {
					keep = true
					break
				}
			}
		}
		if keep {
			out = append(out, capture)
			outPos = append(outPos, pos[i])
		}
	}
	return out, outPos
}

func applyStrip(pred QueryPredicate, captures []QueryCapture, source []byte) []QueryCapture {
	return applyStripWithReader(pred, captures, source, publicQueryReader{})
}

func applyStripWithReader[N comparable, C any, R queryNodeReader[N, C]](pred QueryPredicate, captures []C, source []byte, reader R) []C {
	if pred.regex == nil {
		return captures
	}
	for i := range captures {
		node := reader.CaptureNode(captures[i])
		if reader.CaptureName(captures[i]) != pred.leftCapture || reader.IsNil(node) {
			continue
		}
		text := reader.Text(node, source)
		if stripped := pred.regex.ReplaceAllString(text, ""); stripped != text {
			reader.SetCaptureTextOverride(&captures[i], stripped)
		}
	}
	return captures
}

// foldQuantifiedPredicate implements the tree-sitter CLI v0.27.1 Rust
// binding fold (lib/binding_rust/lib.rs, satisfies_text_predicates) used
// to evaluate a text predicate over every node bound to a (possibly
// quantified) capture.
//
// matchAll selects "every node must satisfy" semantics (#eq?, #not-eq?,
// #match?, #not-match?, #lua-match?, #any-of?, #not-any-of?): a violating
// node fails the predicate, and zero bound nodes satisfy it vacuously.
// A false matchAll selects the #any-* string forms (#any-eq?,
// #any-not-eq?, #any-match?, #any-not-match?): the CLI returns true as
// soon as one node satisfies, but also falls through to true when no
// node does (including zero nodes), so these predicates always pass.
func foldQuantifiedPredicate(texts []string, positive, matchAll bool, satisfies func(string) bool) bool {
	result := true
	for _, text := range texts {
		isMatch := satisfies(text) == positive
		if !isMatch && matchAll {
			return false
		}
		if isMatch && !matchAll {
			return true
		}
	}
	return result
}

// equalityPredicateMatchesWithReader evaluates #eq?, #not-eq?, #any-eq?, and
// #any-not-eq?. positive selects equality (true) or inequality (false) as
// the satisfying condition; matchAll selects "every node" versus "at least
// one node" as described on foldQuantifiedPredicate.
func equalityPredicateMatchesWithReader[N comparable, C any, R queryNodeReader[N, C]](pred QueryPredicate, captures []C, source []byte, positive, matchAll bool, reader R) bool {
	if pred.rightCapture != "" {
		return capturePairPredicateMatchesWithReader(pred, captures, source, positive, matchAll, reader)
	}
	if source == nil {
		return pred.allowMissing
	}
	texts, ok := captureAllTextsWithReader(pred.leftCapture, captures, source, reader)
	if !ok {
		// CLI v0.27.1: zero bound nodes satisfy every text predicate.
		return true
	}
	return foldQuantifiedPredicate(texts, positive, matchAll, func(text string) bool {
		return text == pred.literal
	})
}

// capturePairPredicateMatchesWithReader evaluates a capture-vs-capture
// #eq?/#not-eq?/#any-eq?/#any-not-eq? predicate. It compares the two
// captures' nodes pairwise in declaration order, exactly as the Rust query
// binding does: a mismatched node count that never yields a satisfying pair
// (for matchAll=false) or exhausts without a violation (for matchAll=true)
// still needs both sides to run out at the same time to succeed.
func capturePairPredicateMatchesWithReader[N comparable, C any, R queryNodeReader[N, C]](pred QueryPredicate, captures []C, source []byte, positive, matchAll bool, reader R) bool {
	if source == nil {
		return pred.allowMissing
	}
	// CLI v0.27.1: a missing capture is an empty node list; the pairwise
	// scan below then succeeds only when both lists end together, so
	// [[],[]] passes and [[],[1]] / [[1],[]] fail.
	left, _ := captureAllTextsWithReader(pred.leftCapture, captures, source, reader)
	right, _ := captureAllTextsWithReader(pred.rightCapture, captures, source, reader)
	for len(left) > 0 && len(right) > 0 {
		isMatch := (left[0] == right[0]) == positive
		if !isMatch && matchAll {
			return false
		}
		if isMatch && !matchAll {
			return true
		}
		left = left[1:]
		right = right[1:]
	}
	return len(left) == 0 && len(right) == 0
}

// regexPredicateMatchesWithReader evaluates #match?, #not-match?,
// #lua-match?, #any-match?, and #any-not-match?. positive selects a match
// (true) or a non-match (false) as the satisfying condition; matchAll
// selects "every node" versus "at least one node" as described on
// foldQuantifiedPredicate. A nil regex (an invalid pattern) never matches
// any node.
func regexPredicateMatchesWithReader[N comparable, C any, R queryNodeReader[N, C]](pred QueryPredicate, captures []C, source []byte, positive, matchAll bool, reader R) bool {
	if source == nil {
		return pred.allowMissing
	}
	texts, ok := captureAllTextsWithReader(pred.leftCapture, captures, source, reader)
	if !ok {
		return true
	}
	return foldQuantifiedPredicate(texts, positive, matchAll, func(text string) bool {
		return pred.regex != nil && pred.regex.MatchString(text)
	})
}

// anyOfPredicateMatchesWithReader evaluates #any-of? and #not-any-of?.
// Despite the "any" in their name, both use "every node" semantics: every
// node bound to the capture must be in pred.values (#any-of?) or every node
// must be absent from it (#not-any-of?), matching the Rust query binding.
func anyOfPredicateMatchesWithReader[N comparable, C any, R queryNodeReader[N, C]](pred QueryPredicate, captures []C, source []byte, positive bool, reader R) bool {
	if source == nil {
		return pred.allowMissing
	}
	texts, ok := captureAllTextsWithReader(pred.leftCapture, captures, source, reader)
	if !ok {
		return true
	}
	return foldQuantifiedPredicate(texts, positive, true, func(text string) bool {
		return stringInList(text, pred.values)
	})
}

func ancestorPredicateMatchesWithReader[N comparable, C any, R queryNodeReader[N, C]](pred QueryPredicate, captures []C, lang *Language, negated bool, reader R) bool {
	return captureNodePredicateMatchesWithReader(pred.leftCapture, captures, negated, reader, func(node N) bool {
		for parent, ok := reader.Parent(node); ok; parent, ok = reader.Parent(parent) {
			if nodeTypeMatchesAnyWithReader(parent, pred.values, lang, reader) {
				return true
			}
		}
		return false
	})
}

func parentPredicateMatchesWithReader[N comparable, C any, R queryNodeReader[N, C]](pred QueryPredicate, captures []C, lang *Language, negated bool, reader R) bool {
	return captureNodePredicateMatchesWithReader(pred.leftCapture, captures, negated, reader, func(node N) bool {
		parent, ok := reader.Parent(node)
		return ok && nodeTypeMatchesAnyWithReader(parent, pred.values, lang, reader)
	})
}

func captureNodePredicateMatchesWithReader[N comparable, C any, R queryNodeReader[N, C]](name string, captures []C, negated bool, reader R, matches func(N) bool) bool {
	found, matched := false, false
	for _, capture := range captures {
		node := reader.CaptureNode(capture)
		if reader.CaptureName(capture) != name || reader.IsNil(node) {
			continue
		}
		found = true
		if matches(node) {
			matched = true
			break
		}
	}
	return found && (matched != negated)
}

func countPredicateMatchesWithReader[N comparable, C any, R queryNodeReader[N, C]](pred QueryPredicate, captures []C, reader R) bool {
	count := 0
	for _, capture := range captures {
		if reader.CaptureName(capture) == pred.leftCapture && !reader.IsNil(reader.CaptureNode(capture)) {
			count++
		}
	}
	switch pred.countOp {
	case ">":
		return count > pred.countValue
	case "<":
		return count < pred.countValue
	case ">=":
		return count >= pred.countValue
	case "<=":
		return count <= pred.countValue
	case "==":
		return count == pred.countValue
	case "!=":
		return count != pred.countValue
	default:
		return false
	}
}

func captureTextWithReader[N comparable, C any, R queryNodeReader[N, C]](name string, captures []C, source []byte, reader R) (string, bool) {
	if source == nil {
		return "", false
	}
	for _, capture := range captures {
		if reader.CaptureName(capture) != name {
			continue
		}
		if override := reader.CaptureTextOverride(capture); override != "" {
			return override, true
		}
		node := reader.CaptureNode(capture)
		if reader.IsNil(node) {
			return "", false
		}
		return reader.Text(node, source), true
	}
	return "", false
}

// predicateRightTextWithReader returns pred's right-hand comparison text:
// the literal argument, or the first node bound to the right capture. It
// backs predicatesStillViable's early-pruning check, which only needs a
// sound (not necessarily complete) partial-match test.
func predicateRightTextWithReader[N comparable, C any, R queryNodeReader[N, C]](pred QueryPredicate, captures []C, source []byte, reader R) (string, bool) {
	if pred.rightCapture == "" {
		return pred.literal, true
	}
	return captureTextWithReader(pred.rightCapture, captures, source, reader)
}

// captureAllTextsWithReader returns the text of every node bound to name, in
// declaration order, plus whether name has at least one bound node. Unlike
// captureTextWithReader, it does not stop at the first match: a quantified
// capture (from a `+` or `*` step) can bind more than one node, and a text
// predicate on it must see every bound node, not just the first.
func captureAllTextsWithReader[N comparable, C any, R queryNodeReader[N, C]](name string, captures []C, source []byte, reader R) ([]string, bool) {
	if source == nil {
		return nil, false
	}
	var texts []string
	for _, capture := range captures {
		if reader.CaptureName(capture) != name {
			continue
		}
		if override := reader.CaptureTextOverride(capture); override != "" {
			texts = append(texts, override)
			continue
		}
		node := reader.CaptureNode(capture)
		if reader.IsNil(node) {
			continue
		}
		texts = append(texts, reader.Text(node, source))
	}
	return texts, len(texts) > 0
}

func stringInList(value string, values []string) bool {
	for _, item := range values {
		if value == item {
			return true
		}
	}
	return false
}

func textIsExported(text string) bool {
	if text == "" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(text)
	return r != utf8.RuneError && unicode.IsUpper(r)
}

func typeNameMatchesAny(typeName string, names []string) bool {
	for _, name := range names {
		if name == typeName {
			return true
		}
	}
	return false
}

func nodeTypeMatchesAnyWithReader[N comparable, C any, R queryNodeReader[N, C]](node N, names []string, lang *Language, reader R) bool {
	if reader.IsNil(node) || lang == nil {
		return false
	}
	if typeNameMatchesAny(reader.Type(node, lang), names) {
		return true
	}
	internal := reader.Symbol(node)
	public := lang.PublicSymbol(internal)
	for _, name := range names {
		if nodeSymbolMatchesTypeName(internal, public, name, lang) {
			return true
		}
	}
	return false
}

func nodeSymbolMatchesTypeName(nodeInternal, nodePublic Symbol, typeName string, lang *Language) bool {
	symbol, ok := lang.SymbolByName(typeName)
	if !ok {
		return false
	}
	if nodeInternal == symbol || nodePublic == symbol {
		return true
	}
	if !lang.IsSupertype(symbol) {
		return false
	}
	for _, child := range lang.SupertypeChildren(symbol) {
		if child == nodeInternal || lang.PublicSymbol(child) == nodePublic {
			return true
		}
	}
	return false
}
