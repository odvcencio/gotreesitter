package overlay

import (
	"bytes"
	"sort"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// structuralChangedRanges compares oldTree and newTree node by node and
// returns, in newSource coordinates and merged, ranges that cover every
// place where the two trees differ.
//
// hunks are the byte hunks that turn oldSource into newSource
// (spanEdits), ordered by position.
//
// Contract:
//
//  1. Soundness. For every node N of newTree that lies wholly outside
//     the returned ranges (its byte range neither overlaps nor touches
//     a returned range; for a zero-width node, its position is not
//     inside or at the edge of one), oldTree has a node O with the same
//     symbol, the same named, missing, extra and error flags, the same
//     number of children, and a byte range equal to N's range moved
//     back through the hunks; and O's parent is the counterpart of N's
//     parent (the two roots are counterparts of each other, and every
//     other node's counterpart is its paired old node under its
//     parent's counterpart). In words: outside the returned ranges the
//     two trees are the same tree, shifted. There is no same-child-
//     index requirement: an inserted or removed sibling shifts the
//     indexes of its later siblings, but that sibling itself has no
//     counterpart and is covered whole, and it lies inside the parent,
//     so the parent touches a returned range while the shifted
//     siblings still pair with their counterparts under the parent's
//     counterpart. This holds for any two trees of the same language,
//     however each was produced (in particular it does not rely on
//     newTree being an incremental reparse of oldTree, unlike
//     gotreesitter.DiffChangedRanges on a tree with recorded edits).
//  2. Old-tree soundness. For every old-tree node with no
//     counterpart in newTree, the forward image of its byte
//     range (clamped to the new span of any hunk it lies in)
//     lies in or touches a returned range. In words: the
//     place where an old node vanished is reported.
//  3. Every hunk's new span is covered. A pure deletion (zero-width
//     new span) contributes the zero-width range at its new start,
//     following the convention of computeHunkChangedRanges and
//     hunkLeafContribution in overlay.go (a deletion that touches no
//     token stays a zero-width range at the deletion point, and the
//     structural walk below can only widen it further).
//  4. Two identical trees over identical bytes give nil. A nil tree
//     or a nil root gives the whole document
//     (wholeDocumentRange(newSource)). No hunks with differing
//     sources also gives the whole document: without hunks nothing
//     would cover a same-length text change.
//  5. Ranges stay inside the document and are sorted and merged.
//  6. It reads both trees only; it does not edit, copy or release
//     them. Cost is linear in the number of nodes of the two trees
//     (position mapping through hunks is a binary search).
//
// Method: walk the two trees together from the roots with an explicit
// stack. A new position is mapped back to an old position by
// subtracting the size change of every hunk that ends at or before
// it, with the start and end edges of a span treated separately at
// hunk boundaries so that a span lying in an unchanged gap maps
// exactly. Two nodes correspond when symbol, flags and mapped byte
// range agree. Corresponding nodes have their children aligned with
// two indexes by mapped start position: corresponding children
// recurse (even when an inserted or removed sibling has shifted
// their child index), a child on either side with no counterpart
// contributes its whole range (an old-only child contributes its
// range moved forward into new coordinates, clamped to the
// document), and a paired child whose counterpart sits at a
// different child index still recurses. A pair with the same symbol
// and flags whose extent differs only at an edge (for example the
// root after a change at byte 0 or at the end) is not covered whole:
// the edge differences are covered and the children are still
// aligned and recursed into. A leaf that touches a hunk is covered
// by the hunk rule (item 3).
func structuralChangedRanges(oldTree, newTree *gotreesitter.Tree, oldSource, newSource []byte, hunks []hunk) []gotreesitter.Range {
	if oldTree == nil || newTree == nil {
		return []gotreesitter.Range{wholeDocumentRange(newSource)}
	}
	oldRoot := oldTree.RootNode()
	newRoot := newTree.RootNode()
	if oldRoot == nil || newRoot == nil {
		return []gotreesitter.Range{wholeDocumentRange(newSource)}
	}
	// With no hunks a same-length text change would be missed
	// entirely, because no hunk range covers it and nodes whose text
	// changed can still correspond under the linear in-hunk mapping.
	// Callers normally cannot reach this (spanEditsChecked returns
	// nil only for equal bytes); guard it anyway (item 4).
	if len(hunks) == 0 && !bytes.Equal(oldSource, newSource) {
		return []gotreesitter.Range{wholeDocumentRange(newSource)}
	}
	mapper := newStructdiffMapper(hunks)

	var ranges []gotreesitter.Range
	// Contract item 3: cover every hunk's new span. For a pure
	// deletion byteRangeAt(newSource, p, p) is the zero-width range
	// at the deletion point, as in computeHunkChangedRanges.
	for _, h := range hunks {
		ranges = append(ranges, byteRangeAt(newSource, h.newStart, h.newEnd))
	}

	type sdPair struct {
		oldNode *gotreesitter.Node
		newNode *gotreesitter.Node
	}
	stack := []sdPair{{oldNode: oldRoot, newNode: newRoot}}
	for len(stack) > 0 {
		p := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if p.newNode == nil {
			continue
		}
		if p.oldNode == nil || !mapper.corresponds(p.oldNode, p.newNode) {
			if p.oldNode == nil || !mapper.sameKind(p.oldNode, p.newNode) || !mapper.edgeOnly(p.oldNode, p.newNode) {
				ranges = append(ranges, structdiffNodeRange(p.newNode, newSource))
				if p.oldNode != nil {
					// The two nodes do not correspond, so the old
					// node vanished: the place where it was must be
					// reported, so cover its forward image as well
					// as the new node.
					ranges = append(ranges, byteRangeAt(newSource,
						mapper.oldToNewStart(int(p.oldNode.StartByte())),
						mapper.oldToNewEnd(int(p.oldNode.EndByte()))))
				}
				continue
			}
			// Same symbol and flags, and the extent moved back
			// through the hunks agrees with the old extent at one
			// edge: the extent differs only at an edge (when
			// neither mapped edge agrees this is no edge
			// counterpart: an old node inside a deleted hunk maps
			// forward onto an unrelated following new node, which
			// is covered whole above). The root after a change
			// at byte 0 or at the end is the common case. Cover only
			// the edge differences (in new coordinates, between
			// the new edge and the old edge mapped forward) and
			// fall through to align and recurse into the
			// children instead of covering the whole node. When
			// the forward-mapped edges already agree, the
			// back-mapping mismatch is at a hunk boundary point
			// and the hunk range added above touches this node
			// at that edge, so the node is still not outside the
			// returned ranges.
			oldFwdStart := mapper.oldToNewStart(int(p.oldNode.StartByte()))
			newStart := int(p.newNode.StartByte())
			if oldFwdStart != newStart {
				lo, hi := oldFwdStart, newStart
				if lo > hi {
					lo, hi = hi, lo
				}
				ranges = append(ranges, byteRangeAt(newSource, lo, hi))
			}
			oldFwdEnd := mapper.oldToNewEnd(int(p.oldNode.EndByte()))
			newEnd := int(p.newNode.EndByte())
			if oldFwdEnd != newEnd {
				lo, hi := oldFwdEnd, newEnd
				if lo > hi {
					lo, hi = hi, lo
				}
				ranges = append(ranges, byteRangeAt(newSource, lo, hi))
			}
		}
		oldCount := p.oldNode.ChildCount()
		newCount := p.newNode.ChildCount()
		i, j := 0, 0
		for i < oldCount && j < newCount {
			oc := p.oldNode.Child(i)
			nc := p.newNode.Child(j)
			if oc == nil && nc == nil {
				i++
				j++
				continue
			}
			if oc == nil {
				ranges = append(ranges, structdiffNodeRange(nc, newSource))
				j++
				continue
			}
			if nc == nil {
				ranges = append(ranges, byteRangeAt(newSource,
					mapper.oldToNewStart(int(oc.StartByte())),
					mapper.oldToNewEnd(int(oc.EndByte()))))
				i++
				continue
			}
			oldStart := mapper.oldToNewStart(int(oc.StartByte()))
			newStart := int(nc.StartByte())
			if oldStart < newStart {
				ranges = append(ranges, byteRangeAt(newSource,
					mapper.oldToNewStart(int(oc.StartByte())),
					mapper.oldToNewEnd(int(oc.EndByte()))))
				i++
				continue
			}
			if oldStart > newStart {
				ranges = append(ranges, structdiffNodeRange(nc, newSource))
				j++
				continue
			}
			// Equal mapped starts. A zero-width child sharing its
			// start with a non-empty sibling is an insertion or
			// deletion at that point, not the sibling's counterpart.
			oldZero := oc.StartByte() == oc.EndByte()
			newZero := nc.StartByte() == nc.EndByte()
			if oldZero != newZero {
				if oldZero {
					ranges = append(ranges, byteRangeAt(newSource,
						mapper.oldToNewStart(int(oc.StartByte())),
						mapper.oldToNewEnd(int(oc.EndByte()))))
					i++
				} else {
					ranges = append(ranges, structdiffNodeRange(nc, newSource))
					j++
				}
				continue
			}
			if !mapper.corresponds(oc, nc) {
				// Same start but not counterparts: an extra child
				// may share the start. Look one child ahead on
				// each side before pairing (and covering) these.
				if j+1 < newCount {
					if next := p.newNode.Child(j + 1); next != nil && mapper.corresponds(oc, next) {
						ranges = append(ranges, structdiffNodeRange(nc, newSource))
						j++
						continue
					}
				}
				if i+1 < oldCount {
					if next := p.oldNode.Child(i + 1); next != nil && mapper.corresponds(next, nc) {
						ranges = append(ranges, byteRangeAt(newSource,
							mapper.oldToNewStart(int(oc.StartByte())),
							mapper.oldToNewEnd(int(oc.EndByte()))))
						i++
						continue
					}
				}
			}
			stack = append(stack, sdPair{oldNode: oc, newNode: nc})
			i++
			j++
		}
		for ; i < oldCount; i++ {
			if oc := p.oldNode.Child(i); oc != nil {
				ranges = append(ranges, byteRangeAt(newSource,
					mapper.oldToNewStart(int(oc.StartByte())),
					mapper.oldToNewEnd(int(oc.EndByte()))))
			}
		}
		for ; j < newCount; j++ {
			if nc := p.newNode.Child(j); nc != nil {
				ranges = append(ranges, structdiffNodeRange(nc, newSource))
			}
		}
	}
	return mergeChangedRanges(ranges)
}

// structdiffNodeRange returns the range of a new-tree node, clamped
// to newSource when the node range falls outside it.
func structdiffNodeRange(n *gotreesitter.Node, newSource []byte) gotreesitter.Range {
	r := n.Range()
	srcLen := uint64(len(newSource))
	if uint64(r.StartByte) <= srcLen && uint64(r.EndByte) <= srcLen && r.StartByte <= r.EndByte {
		return r
	}
	s := min(uint64(r.StartByte), srcLen)
	e := min(uint64(r.EndByte), srcLen)
	return byteRangeAt(newSource, int(s), int(e))
}

// structdiffMapper maps byte positions between the old and new
// sources through hunks. prefix[i] is the total size change of
// hunks[:i]; total is the size change of all hunks. Start and end
// edges are mapped separately at hunk boundaries:
//
//   - a position in an unchanged gap maps by subtracting (or adding)
//     the size change of every hunk before the gap;
//   - the start edge of a span at a hunk's new end (or at a pure
//     deletion point) is the first position after the hunk;
//   - the end edge of a span at a hunk's new start (including a pure
//     deletion point) is the last position before the hunk;
//   - a position strictly inside a hunk maps linearly from the
//     hunk's start, and the image is clamped to the hunk's span
//     in the direction of the mapping (oldToNew* clamp to
//     [newStart,newEnd]; newToOld* clamp to [start,oldEnd]).
//     The clamps are load-bearing. When a hunk shrinks, the
//     unclamped old-to-new linear image h.newStart+(p-h.start)
//     sends an old position past h.newEnd, so an edge difference
//     computed from it, or a vanished old node's forward image
//     covered through it, starts too far right and misses bytes
//     between h.newEnd and the overshoot whose syntax changed.
//     Symmetrically, when a hunk grows, the unclamped new-to-old
//     linear image can overshoot h.oldEnd and coincide with an
//     old edge after the hunk, making two nodes look like exact
//     counterparts (corresponds/edgeOnly) when their extents
//     differ at that edge inside the hunk; the edge difference
//     is then never covered. Clamping keeps each image inside
//     the hunk's span on the target side, so no such difference
//     or covered image begins past the hunk, and no in-hunk
//     position can masquerade as a post-hunk old edge.
type structdiffMapper struct {
	hunks  []hunk
	prefix []int
	total  int
}

func newStructdiffMapper(hunks []hunk) *structdiffMapper {
	m := &structdiffMapper{hunks: hunks, prefix: make([]int, len(hunks)+1)}
	for i, h := range hunks {
		delta := (h.newEnd - h.newStart) - (h.oldEnd - h.start)
		m.prefix[i+1] = m.prefix[i] + delta
	}
	m.total = m.prefix[len(hunks)]
	return m
}

// sameKind reports whether old node o and new node n have the same
// symbol and the same named, missing, extra and error flags,
// regardless of their byte ranges.
func (m *structdiffMapper) sameKind(o, n *gotreesitter.Node) bool {
	return o.Symbol() == n.Symbol() &&
		o.IsNamed() == n.IsNamed() &&
		o.IsMissing() == n.IsMissing() &&
		o.IsExtra() == n.IsExtra() &&
		o.IsError() == n.IsError()
}

// corresponds reports whether old node o and new node n have the
// same symbol and flags and n's byte range, moved back through the
// hunks, equals o's byte range.
func (m *structdiffMapper) corresponds(o, n *gotreesitter.Node) bool {
	if !m.sameKind(o, n) {
		return false
	}
	return m.newToOldStart(int(n.StartByte())) == int(o.StartByte()) &&
		m.newToOldEnd(int(n.EndByte())) == int(o.EndByte())
}

// edgeOnly reports whether n's byte range, moved back through the
// hunks, agrees with o's byte range at the start edge or at the
// end edge (corresponds is the case where both agree). A pair
// failing this is not an edge counterpart and is covered whole.
func (m *structdiffMapper) edgeOnly(o, n *gotreesitter.Node) bool {
	return m.newToOldStart(int(n.StartByte())) == int(o.StartByte()) ||
		m.newToOldEnd(int(n.EndByte())) == int(o.EndByte())
}

func (m *structdiffMapper) newToOldStart(p int) int {
	idx := sort.Search(len(m.hunks), func(i int) bool { return m.hunks[i].newEnd >= p })
	if idx >= len(m.hunks) {
		return p - m.total
	}
	h := m.hunks[idx]
	if p < h.newStart {
		return p - m.prefix[idx]
	}
	if h.newStart == h.newEnd {
		return h.oldEnd
	}
	if p == h.newEnd {
		return h.oldEnd
	}
	return clampInt(h.start+(p-h.newStart), h.start, h.oldEnd)
}

func (m *structdiffMapper) newToOldEnd(p int) int {
	idx := sort.Search(len(m.hunks), func(i int) bool { return m.hunks[i].newEnd >= p })
	if idx >= len(m.hunks) {
		return p - m.total
	}
	h := m.hunks[idx]
	if p < h.newStart {
		return p - m.prefix[idx]
	}
	if p == h.newStart {
		return h.start
	}
	if p == h.newEnd {
		return h.oldEnd
	}
	return clampInt(h.start+(p-h.newStart), h.start, h.oldEnd)
}

func (m *structdiffMapper) oldToNewStart(p int) int {
	idx := sort.Search(len(m.hunks), func(i int) bool { return m.hunks[i].oldEnd >= p })
	if idx >= len(m.hunks) {
		return p + m.total
	}
	h := m.hunks[idx]
	if p < h.start {
		return p + m.prefix[idx]
	}
	if h.start == h.oldEnd {
		return h.newEnd
	}
	if p == h.oldEnd {
		return h.newEnd
	}
	return clampInt(h.newStart+(p-h.start), h.newStart, h.newEnd)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (m *structdiffMapper) oldToNewEnd(p int) int {
	idx := sort.Search(len(m.hunks), func(i int) bool { return m.hunks[i].oldEnd >= p })
	if idx >= len(m.hunks) {
		return p + m.total
	}
	h := m.hunks[idx]
	if p < h.start {
		return p + m.prefix[idx]
	}
	if p == h.start {
		return h.newStart
	}
	if p == h.oldEnd {
		return h.newEnd
	}
	return clampInt(h.newStart+(p-h.start), h.newStart, h.newEnd)
}
