package engine

import (
	"slices"
	"unicode"
	"unicode/utf8"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

func (q *Query) matchesPredicates(predicates []QueryPredicate, captures []QueryCapture, lang *Language, source []byte) bool {
	for _, pred := range predicates {
		if !matchesPredicate(pred, captures, lang, source) {
			return false
		}
	}
	return true
}

func matchesPredicate(pred QueryPredicate, captures []QueryCapture, lang *Language, source []byte) bool {
	switch pred.kind {
	case predicateEq:
		return equalityPredicateMatches(pred, captures, source, true, true)
	case predicateNotEq:
		return equalityPredicateMatches(pred, captures, source, false, true)
	case predicateMatch, predicateLuaMatch:
		return regexPredicateMatches(pred, captures, source, true, true)
	case predicateNotMatch:
		return regexPredicateMatches(pred, captures, source, false, true)
	case predicateAnyEq:
		return equalityPredicateMatches(pred, captures, source, true, false)
	case predicateAnyNotEq:
		return equalityPredicateMatches(pred, captures, source, false, false)
	case predicateAnyMatch:
		return regexPredicateMatches(pred, captures, source, true, false)
	case predicateAnyNotMatch:
		return regexPredicateMatches(pred, captures, source, false, false)
	case predicateAnyOf:
		return anyOfPredicateMatches(pred, captures, source, true)
	case predicateNotAnyOf:
		return anyOfPredicateMatches(pred, captures, source, false)
	case predicateHasAncestor:
		return ancestorPredicateMatches(pred, captures, lang, false)
	case predicateNotHasAncestor:
		return ancestorPredicateMatches(pred, captures, lang, true)
	case predicateHasParent:
		return parentPredicateMatches(pred, captures, lang, false)
	case predicateNotHasParent:
		return parentPredicateMatches(pred, captures, lang, true)
	case predicateIs, predicateIsNot:
		return true
	case predicateCount:
		return countPredicateMatches(pred, captures)
	case predicateIsExported:
		if source == nil {
			return false
		}
		texts, _ := captureAllTexts(pred.leftCapture, captures, source)
		return len(texts) == 0 || textIsExported(texts[0])
	case predicateSet, predicateOffset, predicateSelectAdjacent, predicateStrip:
		return true
	default:
		return false
	}
}

func (q *Query) applyDirectives(predicates []QueryPredicate, captures []QueryCapture, source []byte) []QueryCapture {
	for _, pred := range predicates {
		switch pred.kind {
		case predicateSelectAdjacent:
			captures = applySelectAdjacent(pred, captures)
		case predicateStrip:
			captures = applyStrip(pred, captures, source)
		case predicateOffset:
			captures = applyOffset(pred, captures, source)
		}
	}
	return captures
}

type captureBoundary struct{ start, end uint32 }

func applySelectAdjacent(pred QueryPredicate, captures []QueryCapture) []QueryCapture {
	captures, _ = applySelectAdjacentIndexed(pred, captures, nil)
	return captures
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
// rightCapture in caps, with the same rule as applySelectAdjacent:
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
			work = applyOffset(pred, work, source)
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
			work = applyOffset(pred, work, source)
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

// applySelectAdjacentIndexed drops each capture with the name of the directive's left capture
// that is not next to one with the name of its right capture: the end of one is the start of
// the other. It filters pos, the original position of each capture, in step; pos may be nil.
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
			if pos != nil {
				outPos = append(outPos, pos[i])
			}
		}
	}
	return out, outPos
}

func applyStrip(pred QueryPredicate, captures []QueryCapture, source []byte) []QueryCapture {
	if pred.regex == nil {
		return captures
	}
	for i := range captures {
		node := captures[i].Node
		if captures[i].CaptureName != pred.leftCapture || node == nil {
			continue
		}
		text := node.Text(source)
		if stripped := pred.regex.ReplaceAllString(text, ""); stripped != text {
			captures[i].setText(stripped)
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

// equalityPredicateMatches evaluates #eq?, #not-eq?, #any-eq?, and
// #any-not-eq?. positive selects equality (true) or inequality (false) as
// the satisfying condition; matchAll selects "every node" versus "at least
// one node" as described on foldQuantifiedPredicate.
func equalityPredicateMatches(pred QueryPredicate, captures []QueryCapture, source []byte, positive, matchAll bool) bool {
	if pred.rightCapture != "" {
		return capturePairPredicateMatches(pred, captures, source, positive, matchAll)
	}
	if source == nil {
		return false
	}
	texts, ok := captureAllTexts(pred.leftCapture, captures, source)
	if !ok {
		// CLI v0.27.1: zero bound nodes satisfy every text predicate.
		return true
	}
	return foldQuantifiedPredicate(texts, positive, matchAll, func(text string) bool {
		return text == pred.literal
	})
}

// capturePairPredicateMatches evaluates a capture-vs-capture
// #eq?/#not-eq?/#any-eq?/#any-not-eq? predicate. It compares the two
// captures' nodes pairwise in declaration order, exactly as the Rust query
// binding does: a mismatched node count that never yields a satisfying pair
// (for matchAll=false) or exhausts without a violation (for matchAll=true)
// still needs both sides to run out at the same time to succeed.
func capturePairPredicateMatches(pred QueryPredicate, captures []QueryCapture, source []byte, positive, matchAll bool) bool {
	if source == nil {
		return false
	}
	// CLI v0.27.1: a missing capture is an empty node list; the pairwise
	// scan below then succeeds only when both lists end together, so
	// [[],[]] passes and [[],[1]] / [[1],[]] fail.
	left, _ := captureAllTexts(pred.leftCapture, captures, source)
	right, _ := captureAllTexts(pred.rightCapture, captures, source)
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

// regexPredicateMatches evaluates #match?, #not-match?,
// #lua-match?, #any-match?, and #any-not-match?. positive selects a match
// (true) or a non-match (false) as the satisfying condition; matchAll
// selects "every node" versus "at least one node" as described on
// foldQuantifiedPredicate. A nil regex (an invalid pattern) never matches
// any node.
func regexPredicateMatches(pred QueryPredicate, captures []QueryCapture, source []byte, positive, matchAll bool) bool {
	if source == nil {
		return false
	}
	texts, ok := captureAllTexts(pred.leftCapture, captures, source)
	if !ok {
		return true
	}
	return foldQuantifiedPredicate(texts, positive, matchAll, func(text string) bool {
		return pred.regex != nil && pred.regex.MatchString(text)
	})
}

// anyOfPredicateMatches evaluates #any-of? and #not-any-of?.
// Despite the "any" in their name, both use "every node" semantics: every
// node bound to the capture must be in pred.values (#any-of?) or every node
// must be absent from it (#not-any-of?), matching the Rust query binding.
func anyOfPredicateMatches(pred QueryPredicate, captures []QueryCapture, source []byte, positive bool) bool {
	if source == nil {
		return false
	}
	texts, ok := captureAllTexts(pred.leftCapture, captures, source)
	if !ok {
		return true
	}
	return foldQuantifiedPredicate(texts, positive, true, func(text string) bool {
		return slices.Contains(pred.values, text)
	})
}

func ancestorPredicateMatches(pred QueryPredicate, captures []QueryCapture, lang *Language, negated bool) bool {
	return captureNodePredicateMatches(pred.leftCapture, captures, negated, func(node *Node) bool {
		for parent := node.Parent(); parent != nil; parent = parent.Parent() {
			if nodeTypeMatchesAny(parent, pred.values, lang) {
				return true
			}
		}
		return false
	})
}

func parentPredicateMatches(pred QueryPredicate, captures []QueryCapture, lang *Language, negated bool) bool {
	return captureNodePredicateMatches(pred.leftCapture, captures, negated, func(node *Node) bool {
		return nodeTypeMatchesAny(node.Parent(), pred.values, lang)
	})
}

func captureNodePredicateMatches(name string, captures []QueryCapture, negated bool, matches func(*Node) bool) bool {
	found, matched := false, false
	for _, capture := range captures {
		node := capture.Node
		if capture.CaptureName != name || node == nil {
			continue
		}
		found = true
		if matches(node) {
			matched = true
			break
		}
	}
	return !found || matched != negated
}

func countPredicateMatches(pred QueryPredicate, captures []QueryCapture) bool {
	count := 0
	for _, capture := range captures {
		if capture.CaptureName == pred.leftCapture && capture.Node != nil {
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

// captureAllTexts returns the text of every node bound to name, in
// declaration order, plus whether name has at least one bound node. A quantified
// capture (from a `+` or `*` step) can bind more than one node, and a text
// predicate on it must see every bound node.
func captureAllTexts(name string, captures []QueryCapture, source []byte) ([]string, bool) {
	if source == nil {
		return nil, false
	}
	var texts []string
	for _, capture := range captures {
		if capture.CaptureName == name && capture.Node != nil {
			texts = append(texts, capture.Text(source))
		}
	}
	return texts, len(texts) > 0
}

func textIsExported(text string) bool {
	if text == "" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(text)
	return r != utf8.RuneError && unicode.IsUpper(r)
}

func nodeTypeMatchesAny(node *Node, names []string, lang *Language) bool {
	if node == nil || lang == nil {
		return false
	}
	if slices.Contains(names, node.Type(lang)) {
		return true
	}
	internal := node.Symbol()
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

// queryValueCapture is a capture of a query that runs on the core tree. It holds the core's
// node, so a query needs no *Node for it.
type queryValueCapture struct {
	captureName  string
	Node         ccore.Node
	TextOverride string
	// HasRangeOverride, when true, means the four fields below replace the
	// node's own byte and point range. See captureOverride.
	HasRangeOverride   bool
	StartByteOverride  uint32
	EndByteOverride    uint32
	StartPointOverride Point
	EndPointOverride   Point
}

func queryValueCaptureText(c queryValueCapture, rd ccore.NodeReader, source []byte) string {
	if c.TextOverride != "" {
		return c.TextOverride
	}
	if c.HasRangeOverride {
		if source == nil || c.EndByteOverride < c.StartByteOverride || uint64(c.EndByteOverride) > uint64(len(source)) {
			return ""
		}
		return string(source[c.StartByteOverride:c.EndByteOverride])
	}
	return coreNodeText(rd, c.Node, source)
}

func queryValueCaptureRange(c queryValueCapture, rd ccore.NodeReader) Range {
	if c.HasRangeOverride {
		return Range{
			StartByte:  c.StartByteOverride,
			EndByte:    c.EndByteOverride,
			StartPoint: c.StartPointOverride,
			EndPoint:   c.EndPointOverride,
		}
	}
	return coreNodeRange(rd, c.Node)
}

// coreApplyDirectives applies #select-adjacent!, #strip!, and #offset! in
// source order directly over value captures without interning *Node headers.
func coreApplyDirectives(
	predicates []QueryPredicate,
	caps []queryValueCapture,
	rd ccore.NodeReader,
	source []byte,
) []queryValueCapture {
	for _, pred := range predicates {
		switch pred.kind {
		case predicateSelectAdjacent:
			var inline [8]captureBoundary
			anchors := inline[:0]
			for _, capture := range caps {
				if capture.captureName == pred.rightCapture && !capture.Node.Null() {
					anchors = append(anchors, captureBoundary{rd.StartByte(capture.Node), rd.EndByte(capture.Node)})
				}
			}
			out := caps[:0]
			for _, capture := range caps {
				if capture.captureName != pred.leftCapture {
					out = append(out, capture)
					continue
				}
				adjacent := false
				if !capture.Node.Null() {
					start, end := rd.StartByte(capture.Node), rd.EndByte(capture.Node)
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
			caps = out
		case predicateStrip:
			if pred.regex == nil {
				continue
			}
			for i := range caps {
				if caps[i].captureName != pred.leftCapture || caps[i].Node.Null() {
					continue
				}
				text := coreNodeText(rd, caps[i].Node, source)
				if stripped := pred.regex.ReplaceAllString(text, ""); stripped != text {
					caps[i].TextOverride = stripped
				}
			}
		case predicateOffset:
			for i := range caps {
				if caps[i].captureName != pred.leftCapture {
					continue
				}
				var startPoint, endPoint Point
				if caps[i].HasRangeOverride {
					startPoint, endPoint = caps[i].StartPointOverride, caps[i].EndPointOverride
				} else if !caps[i].Node.Null() {
					startPoint = pointForByte(source, rd.StartByte(caps[i].Node))
					endPoint = pointForByte(source, rd.EndByte(caps[i].Node))
				} else {
					continue
				}
				newStartPoint := Point{
					Row:    addOffsetComponent(startPoint.Row, pred.offset[0]),
					Column: addOffsetComponent(startPoint.Column, pred.offset[1]),
				}
				newEndPoint := Point{
					Row:    addOffsetComponent(endPoint.Row, pred.offset[2]),
					Column: addOffsetComponent(endPoint.Column, pred.offset[3]),
				}
				newStartByte := byteForPoint(source, newStartPoint)
				newEndByte := byteForPoint(source, newEndPoint)
				if newEndByte < newStartByte {
					newEndByte = newStartByte
				}
				caps[i].HasRangeOverride = true
				caps[i].StartByteOverride = newStartByte
				caps[i].EndByteOverride = newEndByte
				caps[i].StartPointOverride = newStartPoint
				caps[i].EndPointOverride = newEndPoint
			}
		}
	}
	return caps
}
