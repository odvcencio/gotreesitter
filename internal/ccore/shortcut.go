package ccore

import (
	"bytes"
	"slices"
)

const shortcutMaxPatches = 64

type shortcutPatch struct {
	start uint32
	data  []byte // immutable replacement bytes; non-empty
}

// shortcutMemo owns the root before the first edit and an immutable snapshot of
// its text (base src plus at most shortcutMaxPatches sorted, non-overlapping
// byte overlays from prior shortcut reparses).
// The cell transfers its root ownership to base when it publishes that edit.
type shortcutMemo struct {
	base       Handle
	src        []byte
	patches    []shortcutPatch
	patchBytes int64
	edit       editRange
	edits      int
	same       bool // the shortcut for edits of the same length is on
	lengths    bool // the shortcut for edits that change the length of a line is on
}

// serves reports whether a shortcut can take the reparse after this edit. It
// then needs the tree from before the edit, so the edit must not be made in place.
func (m *shortcutMemo) serves(e *editRange) bool {
	return m.same && e.keepsLength() || m.lengths && e.changesLength()
}

// keepsLength reports whether the edit replaces text in one line by as many bytes.
func (e *editRange) keepsLength() bool {
	return e.start.bytes < e.oldEnd.bytes && e.oldEnd.bytes == e.newEnd.bytes && e.inOneLine()
}

// changesLength reports whether the edit makes one line longer or shorter.
func (e *editRange) changesLength() bool {
	return e.start.bytes <= e.oldEnd.bytes && e.start.bytes <= e.newEnd.bytes && e.oldEnd.bytes != e.newEnd.bytes && e.inOneLine()
}

// inOneLine reports whether the old and the new text end in the line in which
// they start, with columns that agree with their bytes.
func (e *editRange) inOneLine() bool {
	return e.oldEnd.row == e.start.row && e.newEnd.row == e.start.row &&
		e.oldEnd.col >= e.start.col && e.newEnd.col >= e.start.col &&
		e.oldEnd.col-e.start.col == e.oldEnd.bytes-e.start.bytes && e.newEnd.col-e.start.col == e.newEnd.bytes-e.start.bytes
}

func (m *shortcutMemo) retainedBytes() int64 {
	if m == nil {
		return 0
	}
	return int64(len(m.src)) + m.patchBytes + int64(cap(m.patches))*sizeOf[shortcutPatch]() + sizeOf[shortcutMemo]()
}

// SetShortcut enables token-invariant same-length reparses for trees this parser builds.
func (p *Parser) SetShortcut(on bool) { p.shortcutOn = on }

// SetLengthShortcut enables single-line length-changing leaf reparses for trees
// this parser builds.
func (p *Parser) SetLengthShortcut(on bool) { p.lengthShortcutOn = on }

// ShortcutTaken reports whether the last parse used the shortcut.
func (p *Parser) ShortcutTaken() bool { return p.shortcutTaken }

// ShortcutWhy reports why the last shortcut attempt declined.
func (p *Parser) ShortcutWhy() string { return p.shortcutWhy }

var shortcutReasons = [...]string{"taken", "no-memo", "not-same-length", "edit-mismatch", "newline", "root-extent-or-error", "leaves", "relex-differs", "logger", "leaf-state-or-error"}

// ShortcutCount reports the number of attempts with the given outcome.
func (p *Parser) ShortcutCount(reason string) uint64 {
	for i, name := range shortcutReasons {
		if reason == name {
			return p.shortcutCounts[i]
		}
	}
	return 0
}

func (p *Parser) shortcutDecline(reason string) bool {
	p.shortcutWhy = reason
	for i, name := range shortcutReasons {
		if reason == name {
			p.shortcutCounts[i]++
			break
		}
	}
	return false
}

// shortcutFrame is one node of the paired walk: h in the edited tree, whose
// has_changes mark says whether the edit touches the node, and b, the same node
// in the unedited tree, which gives the positions, the lex state and the leaf
// to compare with. The edit copied the nodes it marks (Tree.EditInPlace leaves an
// edit that a shortcut serves to the copy) and changed no child list, so the two
// trees have the same shape.
type shortcutFrame struct {
	h       Handle
	b       Handle
	start   Length
	pos     Length
	next    int
	entered bool
}

// shortcutSameLengthChangedLeaf compares the outputs of C/parser.c:505
// ts_parser__lex for a single-line length-changing edit: the re-lexed leaf must
// keep base's symbol, lookahead, keyword/missing/external/column flags and
// scanner state, while matching the edited leaf's updated padding and size.
func (p *Parser) shortcutSameLengthChangedLeaf(edited, base, nh Handle) bool {
	return p.symbol(nh) == p.symbol(base) && p.padding(nh) == p.padding(edited) &&
		p.size(nh) == p.size(edited) && p.lookaheadBytes(nh) == p.lookaheadBytes(base) &&
		p.isKeyword(nh) == p.isKeyword(base) && p.missing(nh) == p.missing(base) &&
		p.hasExternalTokens(nh) == p.hasExternalTokens(base) &&
		p.hasFlag(nh, inlDependsOnColumn, heapDependsOnColumn) == p.hasFlag(base, inlDependsOnColumn, heapDependsOnColumn) &&
		p.hasExternalStateChange(nh) == p.hasExternalStateChange(base) &&
		bytes.Equal(p.extState(nh), p.extState(base))
}

// shortcutSameLeaf compares the outputs of C/parser.c:505 ts_parser__lex,
// including the external scanner state written by C/parser.c:390.
func (p *Parser) shortcutSameLeaf(a, b Handle) bool {
	return p.symbol(a) == p.symbol(b) && p.padding(a) == p.padding(b) &&
		p.size(a) == p.size(b) && p.lookaheadBytes(a) == p.lookaheadBytes(b) &&
		p.isKeyword(a) == p.isKeyword(b) && p.missing(a) == p.missing(b) &&
		p.hasExternalTokens(a) == p.hasExternalTokens(b) &&
		p.hasFlag(a, inlDependsOnColumn, heapDependsOnColumn) == p.hasFlag(b, inlDependsOnColumn, heapDependsOnColumn) &&
		p.hasExternalStateChange(a) == p.hasExternalStateChange(b) &&
		bytes.Equal(p.extState(a), p.extState(b))
}

// externalOnlyEndLexer recognizes the scanner-owned lexical layout emitted by
// grammargen: the only internal token is unconditional builtin end.
func (t *Tables) externalOnlyEndLexer() bool {
	if len(t.ExternalSymbols) == 0 || uint64(t.TokenCount) != uint64(len(t.ExternalSymbols))+1 ||
		len(t.LexStates) != 1 || len(t.KeywordLexStates) != 0 {
		return false
	}
	s := t.LexStates[0]
	return s.AcceptEnd && s.AcceptToken == 0 && !s.AcceptEOF && !s.Skip &&
		s.Default == -1 && s.EOF == -1 && len(s.Trans) == 0
}

// Reopening a marked ancestor can scan its leading token in the ancestor's
// entry state, even when that token precedes the changed bytes.
func (p *Parser) shortcutExternalPrefixDiffers(entry, first uint16) bool {
	if entry == 0 || entry == stateNone || entry == first || int(entry) >= len(p.t.LexModes) || int(first) >= len(p.t.LexModes) {
		return false
	}
	current, previous := p.t.LexModes[entry].ExternalLexState, p.t.LexModes[first].ExternalLexState
	if current == 0 || current == previous {
		return false
	}
	rows := p.extRows()
	return int(current) >= len(rows) || int(previous) >= len(rows) || !slices.Equal(rows[current], rows[previous])
}

// tryShortcut replays C/parser.c:505 ts_parser__lex for each leaf that the
// edit marked as changed. old is the edited tree: C/subtree.c:634
// ts_subtree_edit set has_changes on the leaves whose text or lookahead the
// edit touches, which are the leaves C's own reparse would lex again, so the
// shortcut lexes no token that C would reuse. Each such leaf is lexed at its
// position and in its state in the unedited tree and compared with the
// unedited leaf. A changed token or an unavailable state leaves the normal
// parse to decide the result. Publication retains the unedited root and sweeps
// the temporary lexed leaves using the normal store rules.
func (p *Parser) tryShortcut(src []byte, old Handle) bool {
	m := p.shortcutMemo
	if p.logf != nil {
		return p.shortcutDecline("logger")
	}
	if m.edits != 1 {
		return p.shortcutDecline("no-memo")
	}
	if m.base == 0 { // no shortcut serves the edit, so it was made in place
		return p.shortcutDecline("not-same-length")
	}
	if why := shortcutEditReasonOverlay(m.src, m.patches, src, m.edit); why != "" {
		if p.lengthShortcutOn && (why == "not-same-length" || !p.shortcutOn) {
			return p.tryLengthShortcut(src, old)
		}
		return p.shortcutDecline(why)
	}
	if !p.shortcutOn {
		return p.shortcutDecline("not-same-length")
	}
	if p.totalSize(m.base).bytes != uint32(len(src)) || p.totalSize(old).bytes != uint32(len(src)) || p.errorCost(m.base) != 0 {
		return p.shortcutDecline("root-extent-or-error")
	}
	p.src, p.stop = src, ""
	p.cacheTok, p.cacheAt = 0, 0
	p.extReset(false)
	defer p.extFinish()
	externalOnly := p.t.externalOnlyEndLexer()
	var frames []shortcutFrame
	frames = push(&p.led, frames, shortcutFrame{h: old, b: m.base})
	var lastExt Handle
	leaves := 0
	for len(frames) != 0 {
		f := &frames[len(frames)-1]
		if !f.entered {
			f.entered = true
			if !p.hasChanges(f.h) {
				if p.hasExternalTokens(f.b) {
					lastExt = p.lastExternalToken(f.b)
				}
				frames = frames[:len(frames)-1]
				continue
			}
			if externalOnly && p.childCount(f.b) != 0 && p.hasExternalTokens(f.b) &&
				p.shortcutExternalPrefixDiffers(p.parseState(f.b), p.leafParseState(f.b)) {
				return p.shortcutDecline("leaf-state-or-error")
			}
			if p.childCount(f.h) != p.childCount(f.b) {
				return p.shortcutDecline("no-memo") // old is not the memo's tree with one edit
			}
			if p.childCount(f.b) == 0 {
				h, start := f.b, f.start
				frames = frames[:len(frames)-1]
				if uint32(p.symbol(h)) >= p.t.TokenCount && p.t.TokenCount > 0 {
					continue
				}
				leaves++
				if leaves > 64 {
					return p.shortcutDecline("leaves")
				}
				state := p.parseState(h)
				if state == 0 || state == stateNone || int(state) >= len(p.t.LexModes) || p.symbol(h) == symError || p.missing(h) {
					return p.shortcutDecline("leaf-state-or-error")
				}
				p.nodes = p.nodes[:0]
				p.linkPool = p.linkPool[:0]
				p.linkFree = p.linkFree[:0]
				p.heads = p.heads[:0]
				p.nodes = push(&p.led, p.nodes, stackNode{refCount: 1, state: state, position: start})
				p.heads = push(&p.led, p.heads, stackHead{node: 0, lastExternal: lastExt, status: headActive})
				p.cacheTok, p.cacheAt = 0, 0
				p.tokens++
				nh, ok := p.lex(0, state)
				if !ok || nh == 0 || p.stop != "" || !p.shortcutSameLeaf(h, nh) {
					return p.shortcutDecline("relex-differs")
				}
				if p.hasExternalTokens(h) {
					lastExt = h
				}
				continue
			}
			f.pos = f.start
		}
		kids, baseKids := p.children(f.h), p.children(f.b)
		if f.next == len(baseKids) {
			frames = frames[:len(frames)-1]
			continue
		}
		child, baseChild, pos := kids[f.next], baseKids[f.next], f.pos
		f.next++
		f.pos = lenAdd(f.pos, p.totalSize(baseChild)) // positions are the unedited tree's
		frames = push(&p.led, frames, shortcutFrame{h: child, b: baseChild, start: pos})
	}
	if leaves == 0 {
		return p.shortcutDecline("leaves")
	}
	p.finished, p.stop = m.base, ""
	// The one reused node is the root of the whole old tree.
	p.reusedNodes, p.reusedBytes, p.largestReuse = 1, uint64(len(src)), uint32(len(src))
	p.shifts, p.reductions, p.maxVersions, p.multiTokens = 0, 0, 0, 0
	p.maxProcessed, p.selectCandidates = 0, 0
	p.shortcutTaken = true
	p.shortcutCounts[0]++
	return true
}

const lengthShortcutMaxMarkedNodes = 512

type lengthShortcutFrame struct {
	h         Handle
	b         Handle
	start     Length
	pos       Length
	next      int
	entered   bool
	parentIdx int
	childSlot int
	markedIdx int
}

type lengthShortcutMarked struct {
	h, b        Handle
	parentIdx   int
	childSlot   int
	firstLeaf   int
	firstChild  int
	nextSibling int
	rebuilt     Handle
}

type lengthShortcutLeaf struct {
	parentIdx   int
	childSlot   int
	nextSibling int
	h           Handle
	extra       bool
}

// tryLengthShortcut replays C/parser.c:505 ts_parser__lex for each leaf marked
// by C/subtree.c:634 ts_subtree_edit after a single-line length-changing edit.
// Phase 1 verifies every marked leaf against the edited span and base token
// identity without allocating internal nodes. Phase 2 rebuilds only the marked
// ancestor spine bottom-up using C/subtree.c:349 ts_subtree_summarize_children
// length/lookahead rules, leaving all untouched subtrees shared with m.base so
// publication retains them and sweeps any temporary lexed leaves.
func (p *Parser) tryLengthShortcut(src []byte, old Handle) bool {
	m := p.shortcutMemo
	if why := shortcutLengthEditReasonOverlay(m.src, m.patches, src, m.edit); why != "" {
		return p.shortcutDecline(why)
	}
	if len(m.src) == 0 || len(src) == 0 || p.totalSize(m.base).bytes != uint32(len(m.src)) || p.totalSize(old).bytes != uint32(len(src)) || p.errorCost(m.base) != 0 {
		return p.shortcutDecline("root-extent-or-error")
	}
	if p.childCount(m.base) == 0 || !p.hasChanges(old) {
		return p.shortcutDecline("leaves")
	}
	p.src, p.stop = src, ""
	p.cacheTok, p.cacheAt = 0, 0
	p.extReset(false)
	defer p.extFinish()
	externalOnly := p.t.externalOnlyEndLexer()
	var frames []lengthShortcutFrame
	var marked []lengthShortcutMarked
	var replLeaves []lengthShortcutLeaf
	frames = push(&p.led, frames, lengthShortcutFrame{h: old, b: m.base, parentIdx: -1, markedIdx: -1})
	var lastExt Handle
	leaves := 0
	reusedNodes := 0
	var reusedBytes uint64
	var largestReuse uint32
	for len(frames) != 0 {
		f := &frames[len(frames)-1]
		if !f.entered {
			f.entered = true
			if !p.hasChanges(f.h) {
				// An unmarked external subtree starting after the edit on the
				// same row could inspect column via the external scanner.
				if p.ext.active && f.start.bytes >= m.edit.newEnd.bytes && f.start.row == m.edit.start.row && p.hasExternalTokens(f.b) {
					return p.shortcutDecline("leaf-state-or-error")
				}
				if p.hasExternalTokens(f.b) {
					lastExt = p.lastExternalToken(f.b)
				}
				tb := p.totalSize(f.b).bytes
				reusedNodes++
				reusedBytes += uint64(tb)
				if tb > largestReuse {
					largestReuse = tb
				}
				frames = frames[:len(frames)-1]
				continue
			}
			if externalOnly && p.childCount(f.b) != 0 && p.hasExternalTokens(f.b) &&
				p.shortcutExternalPrefixDiffers(p.parseState(f.b), p.leafParseState(f.b)) {
				return p.shortcutDecline("leaf-state-or-error")
			}
			if p.childCount(f.h) != p.childCount(f.b) {
				return p.shortcutDecline("no-memo")
			}
			if p.childCount(f.b) == 0 {
				h, b, start, parentIdx, childSlot := f.h, f.b, f.start, f.parentIdx, f.childSlot
				frames = frames[:len(frames)-1]
				if uint32(p.symbol(b)) >= p.t.TokenCount && p.t.TokenCount > 0 {
					if p.padding(h) != p.padding(b) || p.size(h) != p.size(b) {
						return p.shortcutDecline("leaf-state-or-error")
					}
					continue
				}
				leaves++
				if leaves > 64 {
					return p.shortcutDecline("leaves")
				}
				state := p.parseState(b)
				if state == 0 || state == stateNone || int(state) >= len(p.t.LexModes) ||
					p.symbol(b) == symError || p.symbol(b) == 0 || p.missing(b) ||
					p.hasFlag(b, inlDependsOnColumn, heapDependsOnColumn) {
					return p.shortcutDecline("leaf-state-or-error")
				}
				p.nodes = p.nodes[:0]
				p.linkPool = p.linkPool[:0]
				p.linkFree = p.linkFree[:0]
				p.heads = p.heads[:0]
				p.nodes = push(&p.led, p.nodes, stackNode{refCount: 1, state: state, position: start})
				p.heads = push(&p.led, p.heads, stackHead{node: 0, lastExternal: lastExt, status: headActive})
				p.cacheTok, p.cacheAt = 0, 0
				p.tokens++
				nh, ok := p.lex(0, state)
				if !ok || nh == 0 || p.stop != "" ||
					!p.shortcutSameLengthChangedLeaf(h, b, nh) ||
					(p.size(nh).bytes == 0) != (p.size(b).bytes == 0) {
					return p.shortcutDecline("relex-differs")
				}
				leafIdx := len(replLeaves)
				prevLeaf := -1
				if parentIdx >= 0 {
					prevLeaf = marked[parentIdx].firstLeaf
					marked[parentIdx].firstLeaf = leafIdx
				}
				replLeaves = push(&p.led, replLeaves, lengthShortcutLeaf{
					parentIdx:   parentIdx,
					childSlot:   childSlot,
					nextSibling: prevLeaf,
					h:           nh,
					extra:       p.extra(b),
				})
				if p.hasExternalTokens(nh) {
					lastExt = nh
				}
				continue
			}
			if p.symbol(f.b) == symError || p.symbol(f.b) == symErrorRepeat {
				return p.shortcutDecline("root-extent-or-error")
			}
			if len(marked) >= lengthShortcutMaxMarkedNodes {
				return p.shortcutDecline("leaves")
			}
			idx := len(marked)
			prevChild := -1
			if f.parentIdx >= 0 {
				prevChild = marked[f.parentIdx].firstChild
				marked[f.parentIdx].firstChild = idx
			}
			marked = push(&p.led, marked, lengthShortcutMarked{
				h:           f.h,
				b:           f.b,
				parentIdx:   f.parentIdx,
				childSlot:   f.childSlot,
				firstLeaf:   -1,
				firstChild:  -1,
				nextSibling: prevChild,
			})
			f.markedIdx = idx
			f.pos = f.start
		}
		kids, baseKids := p.children(f.h), p.children(f.b)
		if f.next == len(baseKids) {
			frames = frames[:len(frames)-1]
			continue
		}
		j := f.next
		child, baseChild, pos := kids[j], baseKids[j], f.pos
		f.next++
		f.pos = lenAdd(f.pos, p.totalSize(child)) // positions are the edited tree's (src coordinates)
		frames = push(&p.led, frames, lengthShortcutFrame{
			h: child, b: baseChild, start: pos, parentIdx: f.markedIdx, childSlot: j, markedIdx: -1,
		})
	}
	if leaves == 0 || len(marked) == 0 || reusedNodes == 0 {
		return p.shortcutDecline("leaves")
	}
	var kidsBuf [16]Handle
	for i := len(marked) - 1; i >= 0; i-- {
		mk := &marked[i]
		baseKids := p.children(mk.b)
		var newKids []Handle
		if len(baseKids) <= len(kidsBuf) {
			newKids = kidsBuf[:len(baseKids)]
		} else {
			var ok bool
			newKids, ok = Make[Handle](&p.led, len(baseKids))
			if !ok {
				p.stop = stopProgress
				return p.shortcutDecline("leaves")
			}
		}
		copy(newKids, baseKids)
		for li := mk.firstLeaf; li >= 0; li = replLeaves[li].nextSibling {
			lh := replLeaves[li].h
			if replLeaves[li].extra {
				lh = p.setExtra(lh, true)
			}
			newKids[replLeaves[li].childSlot] = lh
		}
		for ci := mk.firstChild; ci >= 0; ci = marked[ci].nextSibling {
			newKids[marked[ci].childSlot] = marked[ci].rebuilt
		}
		r := *p.rec(mk.b)
		r.flags &^= heapHasChanges | heapMark
		var lookaheadEnd uint32
		for j, ch := range newKids {
			cpad, csize, clook := p.padding(ch), p.size(ch), p.lookaheadBytes(ch)
			if j == 0 {
				r.padding = cpad
				r.size = csize
			} else {
				r.size = lenAdd(r.size, lenAdd(cpad, csize))
			}
			if end := r.padding.bytes + r.size.bytes + clook; end > lookaheadEnd {
				lookaheadEnd = end
			}
		}
		r.lookaheadBytes = lookaheadEnd - r.size.bytes - r.padding.bytes
		nh := p.claim()
		r.childrenStart = p.addKids(newKids)
		if p.logging {
			p.core.fire("storage")
		}
		p.nNode++
		p.fill(nh, r)
		*p.recMeta(nh) = *p.recMeta(mk.b)
		mk.rebuilt = nh
	}
	root := marked[0].rebuilt
	if p.totalSize(root).bytes != uint32(len(src)) {
		return p.shortcutDecline("root-extent-or-error")
	}
	p.finished, p.stop = root, ""
	p.reusedNodes, p.reusedBytes, p.largestReuse = reusedNodes, reusedBytes, largestReuse
	p.shifts, p.reductions, p.maxVersions, p.multiTokens = 0, 0, 0, 0
	p.maxProcessed, p.selectCandidates = 0, 0
	p.shortcutTaken = true
	p.shortcutCounts[0]++
	return true
}

func shortcutLengthEditReasonOverlay(base []byte, patches []shortcutPatch, src []byte, e editRange) string {
	start, oldEnd, newEnd := e.start.bytes, e.oldEnd.bytes, e.newEnd.bytes
	if !e.changesLength() {
		return "not-same-length"
	}
	if uint64(oldEnd) > uint64(len(base)) || uint64(newEnd) > uint64(len(src)) ||
		int64(len(src))-int64(len(base)) != int64(newEnd)-int64(oldEnd) {
		return "edit-mismatch"
	}
	if bytes.IndexByte(src[start:newEnd], '\n') >= 0 || bytes.IndexByte(src[start:newEnd], '\r') >= 0 {
		return "newline"
	}
	if len(patches) == 0 {
		if bytes.IndexByte(base[start:oldEnd], '\n') >= 0 || bytes.IndexByte(base[start:oldEnd], '\r') >= 0 {
			return "newline"
		}
		if !bytes.Equal(base[:start], src[:start]) || !bytes.Equal(base[oldEnd:], src[newEnd:]) {
			return "edit-mismatch"
		}
		return ""
	}
	if shortcutOverlayHasByte(base, patches, start, oldEnd, '\n') || shortcutOverlayHasByte(base, patches, start, oldEnd, '\r') {
		return "newline"
	}
	if !shortcutOverlayEqualRange(base, patches, src, 0, start) ||
		!shortcutOverlayEqualShiftedRange(base, patches, src, oldEnd, uint32(len(base)), newEnd) {
		return "edit-mismatch"
	}
	return ""
}

func shortcutOverlayEqualShiftedRange(base []byte, patches []shortcutPatch, src []byte, oldLo, oldHi, newLo uint32) bool {
	pos := oldLo
	for _, p := range patches {
		pStart := p.start
		pEnd := pStart + uint32(len(p.data))
		if pEnd <= pos {
			continue
		}
		if pStart >= oldHi {
			break
		}
		if pStart > pos {
			dstStart := newLo + (pos - oldLo)
			dstEnd := newLo + (pStart - oldLo)
			if !bytes.Equal(base[pos:pStart], src[dstStart:dstEnd]) {
				return false
			}
			pos = pStart
		}
		end := min(pEnd, oldHi)
		dstStart := newLo + (pos - oldLo)
		dstEnd := newLo + (end - oldLo)
		if !bytes.Equal(p.data[pos-pStart:end-pStart], src[dstStart:dstEnd]) {
			return false
		}
		pos = end
	}
	if pos < oldHi {
		dstStart := newLo + (pos - oldLo)
		dstEnd := newLo + (oldHi - oldLo)
		return bytes.Equal(base[pos:oldHi], src[dstStart:dstEnd])
	}
	return true
}

// shortcutEditReason checks the source and position requirements for one
// replacement. C's incremental parser assumes the edit describes the source;
// verify that assumption before considering reuse of the unedited tree.
func shortcutEditReason(old, src []byte, e editRange) string {
	return shortcutEditReasonOverlay(old, nil, src, e)
}

func shortcutEditReasonOverlay(base []byte, patches []shortcutPatch, src []byte, e editRange) string {
	start, oldEnd, newEnd := e.start.bytes, e.oldEnd.bytes, e.newEnd.bytes
	if !e.keepsLength() {
		return "not-same-length"
	}
	if uint64(oldEnd) > uint64(len(base)) || uint64(newEnd) > uint64(len(src)) || len(base) != len(src) {
		return "edit-mismatch"
	}
	if len(patches) == 0 {
		if bytes.IndexByte(base[start:oldEnd], '\n') >= 0 || bytes.IndexByte(src[start:newEnd], '\n') >= 0 {
			return "newline"
		}
		if !bytes.Equal(base[:start], src[:start]) || !bytes.Equal(base[oldEnd:], src[newEnd:]) {
			return "edit-mismatch"
		}
		return ""
	}
	if bytes.IndexByte(src[start:newEnd], '\n') >= 0 || shortcutOverlayHasByte(base, patches, start, oldEnd, '\n') {
		return "newline"
	}
	if !shortcutOverlayEqualRange(base, patches, src, 0, start) ||
		!shortcutOverlayEqualRange(base, patches, src, oldEnd, uint32(len(base))) {
		return "edit-mismatch"
	}
	return ""
}

func shortcutOverlayHasByte(base []byte, patches []shortcutPatch, lo, hi uint32, target byte) bool {
	pos := lo
	for _, p := range patches {
		pStart := p.start
		pEnd := pStart + uint32(len(p.data))
		if pEnd <= pos {
			continue
		}
		if pStart >= hi {
			break
		}
		if pStart > pos {
			if bytes.IndexByte(base[pos:pStart], target) >= 0 {
				return true
			}
			pos = pStart
		}
		end := min(pEnd, hi)
		if bytes.IndexByte(p.data[pos-pStart:end-pStart], target) >= 0 {
			return true
		}
		pos = end
	}
	if pos < hi {
		return bytes.IndexByte(base[pos:hi], target) >= 0
	}
	return false
}

func shortcutOverlayEqualRange(base []byte, patches []shortcutPatch, src []byte, lo, hi uint32) bool {
	pos := lo
	for _, p := range patches {
		pStart := p.start
		pEnd := pStart + uint32(len(p.data))
		if pEnd <= pos {
			continue
		}
		if pStart >= hi {
			break
		}
		if pStart > pos {
			if !bytes.Equal(base[pos:pStart], src[pos:pStart]) {
				return false
			}
			pos = pStart
		}
		end := min(pEnd, hi)
		if !bytes.Equal(p.data[pos-pStart:end-pStart], src[pos:end]) {
			return false
		}
		pos = end
	}
	if pos < hi {
		return bytes.Equal(base[pos:hi], src[pos:hi])
	}
	return true
}

// copyShortcutFragment copies a surviving patch fragment into a new exactly
// sized backing array so it does not retain the old patch's whole array.
func copyShortcutFragment(led *Ledger, fragment []byte) ([]byte, bool) {
	out, ok := Make[byte](led, len(fragment))
	if !ok {
		return nil, false
	}
	copy(out, fragment)
	return out, true
}

func shortcutMergePatches(led *Ledger, prev []shortcutPatch, start uint32, repl []byte) ([]shortcutPatch, int64, bool) {
	if len(prev) == 0 {
		out, ok := Make[shortcutPatch](led, 1)
		if !ok {
			return nil, 0, false
		}
		out[0] = shortcutPatch{start: start, data: repl}
		return out, int64(len(repl)), true
	}
	for i, p := range prev {
		if p.start == start && len(p.data) == len(repl) {
			out, ok := Make[shortcutPatch](led, len(prev))
			if !ok {
				return nil, 0, false
			}
			copy(out, prev)
			out[i] = shortcutPatch{start: start, data: repl}
			var total int64
			for _, q := range out {
				total += int64(len(q.data))
			}
			return out, total, true
		}
	}
	end := start + uint32(len(repl))
	out, ok := MakeCap[shortcutPatch](led, len(prev)+2)
	if !ok {
		return nil, 0, false
	}
	inserted := false
	var total int64
	for _, p := range prev {
		pStart := p.start
		pEnd := pStart + uint32(len(p.data))
		if pEnd <= start {
			out = push(led, out, p)
			total += int64(len(p.data))
			continue
		}
		if pStart >= end {
			if !inserted {
				out = push(led, out, shortcutPatch{start: start, data: repl})
				total += int64(len(repl))
				inserted = true
			}
			out = push(led, out, p)
			total += int64(len(p.data))
			continue
		}
		if pStart < start {
			leftData, ok := copyShortcutFragment(led, p.data[:start-pStart])
			if !ok {
				return nil, 0, false
			}
			left := shortcutPatch{start: pStart, data: leftData}
			out = push(led, out, left)
			total += int64(len(left.data))
		}
		if !inserted {
			out = push(led, out, shortcutPatch{start: start, data: repl})
			total += int64(len(repl))
			inserted = true
		}
		if pEnd > end {
			rightData, ok := copyShortcutFragment(led, p.data[end-pStart:])
			if !ok {
				return nil, 0, false
			}
			right := shortcutPatch{start: end, data: rightData}
			out = push(led, out, right)
			total += int64(len(right.data))
		}
	}
	if !inserted {
		out = push(led, out, shortcutPatch{start: start, data: repl})
		total += int64(len(repl))
	}
	return out, total, true
}

// shortcutMergedPatchCount counts the descriptors shortcutMergePatches would
// produce for a replacement of [start,end), without allocating. It mirrors
// the merger's ordering so buildNextShortcutMemo can compact before reserving
// overlay storage when the result would exceed shortcutMaxPatches.
func shortcutMergedPatchCount(prev []shortcutPatch, start, end uint32) int {
	count := 0
	inserted := false
	for _, p := range prev {
		pStart := p.start
		pEnd := pStart + uint32(len(p.data))
		if pEnd <= start {
			count++
			continue
		}
		if pStart >= end {
			if !inserted {
				count++
				inserted = true
			}
			count++
			continue
		}
		if pStart < start {
			count++
		}
		if !inserted {
			count++
			inserted = true
		}
		if pEnd > end {
			count++
		}
	}
	if !inserted {
		count++
	}
	return count
}

func (p *Parser) buildNextShortcutMemo(src []byte) (*shortcutMemo, bool) {
	if p.led.Active() && !p.led.Reserve(sizeOf[shortcutMemo]()) {
		return nil, false
	}
	if p.shortcutTaken && len(p.shortcutMemo.src) == len(src) {
		start, newEnd := p.shortcutMemo.edit.start.bytes, p.shortcutMemo.edit.newEnd.bytes
		if shortcutMergedPatchCount(p.shortcutMemo.patches, start, newEnd) <= shortcutMaxPatches {
			repl, ok := Make[byte](&p.led, int(newEnd-start))
			if !ok {
				return nil, false
			}
			copy(repl, src[start:newEnd])
			patches, patchBytes, ok := shortcutMergePatches(&p.led, p.shortcutMemo.patches, start, repl)
			if !ok {
				return nil, false
			}
			return &shortcutMemo{src: p.shortcutMemo.src, patches: patches, patchBytes: patchBytes, same: p.shortcutOn, lengths: p.lengthShortcutOn}, true
		}
	}
	copied, ok := Make[byte](&p.led, len(src))
	if !ok {
		return nil, false
	}
	copy(copied, src)
	return &shortcutMemo{src: copied, same: p.shortcutOn, lengths: p.lengthShortcutOn}, true
}
