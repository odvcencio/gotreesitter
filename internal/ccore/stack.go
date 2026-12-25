package ccore

// The parse stack: a graph-structured stack in an index arena with a free list,
// C's reference counts and caps (C/stack.c).

import "unsafe"

type stackLink struct { // C StackLink
	sub     Handle
	node    int32
	pending bool
}

// linkOverflow holds links[1..maxLinkCount-1] for stack nodes with more than
// one link. Over 99% of stack nodes have linkCount <= 1 and keep their single
// link inline in stackNode, shrinking stackNode from 224 bytes to 48 bytes.
type linkOverflow [maxLinkCount - 1]stackLink

const (
	stackNodeBytes    = int(unsafe.Sizeof(stackNode{}))
	linkOverflowBytes = int(unsafe.Sizeof(linkOverflow{}))
)

type stackNode struct { // C StackNode
	link0Sub   Handle // links[0].sub
	position   Length
	link0Node  int32 // links[0].node
	refCount   uint32
	errorCost  uint32
	nodeCount  uint32
	dynPrec    int32
	extraLinks int32 // 0 = none; >0 = 1-based index into Parser.linkPool
	state      uint16
	linkCount  uint8
	link0Pend  bool // links[0].pending
}

func (p *Parser) nodeLink(id int32, i int) stackLink {
	n := &p.nodes[id]
	if i == 0 {
		return stackLink{sub: n.link0Sub, node: n.link0Node, pending: n.link0Pend}
	}
	return p.linkPool[n.extraLinks-1][i-1]
}

func (p *Parser) allocLinkOverflow() int32 {
	var idx int32
	if n := len(p.linkFree); n > 0 {
		idx = p.linkFree[n-1]
		p.linkFree = p.linkFree[:n-1]
	} else {
		if len(p.linkPool) == cap(p.linkPool) {
			p.linkPool = grow(&p.led, p.linkPool, 1)
		}
		p.linkPool = append(p.linkPool, linkOverflow{})
		idx = int32(len(p.linkPool) - 1)
	}
	return idx + 1
}

const (
	headActive uint8 = iota
	headPaused
	headHalted
	headDominated    // retire at the next ordinary condensation
	headAwaitingSkip // lookaheadWhenPaused holds an inline skip until the next sibling lex
	headShifted      // forked shift already at the next token position; resumes at condense
)

type stackHead struct { // C StackHead
	node                 int32
	nodeCountAtLastError uint32
	lastExternal         Handle
	lookaheadWhenPaused  Handle
	status               uint8
	streamCursor         uint32         // token index in Parser.streamProv; fits in existing alignment padding
	summary              []summaryEntry // recovery (stack_summary.go)
}

type stackSlice struct { // C StackSlice
	subtrees []Handle
	version  int
}

type stackIter struct { // C StackIterator
	node         int32
	subtrees     []Handle
	subtreeCount uint32
	pending      bool
}

func (p *Parser) nodeNew(prev int32, sub Handle, pending bool, state uint16) int32 { // C/stack.c stack_node_new
	var id int32
	if n := len(p.free); n > 0 {
		id = p.free[n-1]
		p.free = p.free[:n-1]
	} else {
		if len(p.nodes) == cap(p.nodes) {
			p.nodes = grow(&p.led, p.nodes, 1)
		}
		p.nodes = append(p.nodes, stackNode{})
		id = int32(len(p.nodes) - 1)
	}
	node := &p.nodes[id]
	// Write the scalar fields and link 0 only. extraLinks starts at 0 (no
	// overflow block); every reader of links[i] for i >= 1 is bounded by
	// linkCount. The one reader of link 0 on a node that may have no link is
	// errorCostOf (state 0 and link0Sub == 0); link 0 is written in both
	// branches below.
	node.refCount, node.state, node.extraLinks = 1, state, 0
	if prev < 0 {
		node.linkCount = 0
		node.link0Sub, node.link0Node, node.link0Pend = 0, 0, false
		node.position, node.errorCost, node.dynPrec, node.nodeCount = Length{}, 0, 0, 0
	} else {
		pn := &p.nodes[prev]
		node.linkCount = 1
		node.link0Sub, node.link0Node, node.link0Pend = sub, prev, pending
		node.position, node.errorCost, node.dynPrec, node.nodeCount = pn.position, pn.errorCost, pn.dynPrec, pn.nodeCount
		if sub&1 == 0 && sub != 0 { // a heap record: one lookup serves the five accessors below
			r := p.rec(sub)
			if r.flags&heapMissing != 0 { // errorCost
				node.errorCost += costPerMissingTree + costPerRecovery
			} else {
				node.errorCost += r.errorCost
			}
			node.position = lenAdd(node.position, lenAdd(r.padding, r.size)) // totalSize
			c := uint32(0)                                                   // subtreeNodeCount: visibleDescendants, visible, symbol
			if r.childCount != 0 {
				c = r.visibleDescendantCount
				node.dynPrec += r.dynamicPrecedence // dynPrec
			}
			if r.flags&heapVisible != 0 {
				c++
			}
			if r.symbol == symErrorRepeat {
				c++
			}
			node.nodeCount += c
		} else if sub != 0 { // inline leaf: all fields live in the handle
			u := uint64(sub)
			if u&inlMissing != 0 {
				node.errorCost += costPerMissingTree + costPerRecovery
			}
			sb := uint32(u>>56) & 0xff
			padRow := uint32(u>>40) & 0xf
			col := (uint32(u>>32) & 0xff) + sb
			node.position.bytes += (uint32(u>>48) & 0xff) + sb
			if padRow == 0 {
				node.position.col += col
			} else {
				node.position.row += padRow
				node.position.col = col
			}
			if u&inlVisible != 0 {
				node.nodeCount++
			}
		}
	}
	return id
}

func (p *Parser) subtreeNodeCount(sub Handle) uint32 { // C/stack.c stack__subtree_node_count
	c := p.visibleDescendants(sub)
	if p.visible(sub) {
		c++
	}
	if p.symbol(sub) == symErrorRepeat {
		c++
	}
	return c
}

func (p *Parser) nodeRetain(id int32) {
	if id >= 0 {
		p.nodes[id].refCount++
	}
}

func (p *Parser) nodeRelease(id int32) { // C/stack.c stack_node_release
	for id >= 0 {
		node := &p.nodes[id]
		node.refCount--
		if node.refCount > 0 {
			return
		}
		first := int32(-1)
		if lc := int(node.linkCount); lc > 0 {
			if lc > 1 {
				ov := node.extraLinks - 1
				for i := lc - 1; i > 0; i-- {
					p.nodeRelease(p.linkPool[ov][i-1].node)
				}
				node = &p.nodes[id]
				node.extraLinks = 0
				if len(p.linkFree) == cap(p.linkFree) {
					p.linkFree = grow(&p.led, p.linkFree, 1)
				}
				p.linkFree = append(p.linkFree, ov)
			}
			first = node.link0Node
		}
		if len(p.free) == cap(p.free) {
			p.free = grow(&p.led, p.free, 1)
		}
		p.free = append(p.free, id)
		id = first
	}
}

func (p *Parser) decodeEquiv(h Handle) (r *rec, sym Symbol, errPos bool, padBytes, sizeBytes, childCount uint32, isExtra, hasExtState bool) {
	if h&1 != 0 {
		u := uint64(h)
		return nil, Symbol((u >> 8) & 0xff), u&inlMissing != 0, uint32(u>>48) & 0xff, uint32(u>>56) & 0xff, 0, u&inlExtra != 0, false
	}
	r = p.rec(h)
	return r, r.symbol, r.flags&heapMissing != 0 || r.errorCost > 0, r.padding.bytes, r.size.bytes, r.childCount, r.flags&heapExtra != 0, r.flags&heapHasExternalTokens != 0 && r.childCount == 0
}

func (p *Parser) subtreeEquivalent(left, right Handle) bool { // C/stack.c stack__subtree_is_equivalent
	if left == right {
		return true
	}
	if left == 0 || right == 0 {
		return false
	}
	_, lSym, lErr, lPad, lSize, lKids, lExtra, lExt := p.decodeEquiv(left)
	_, rSym, rErr, rPad, rSize, rKids, rExtra, rExt := p.decodeEquiv(right)
	if lSym != rSym {
		return false
	}
	if lErr && rErr {
		return true
	}
	return lPad == rPad && lSize == rSize && lKids == rKids && lExtra == rExtra &&
		(!p.ext.active || (!lExt && !rExt) || p.extStateEq(left, right))
}

func (p *Parser) equivAndNoteLinks(existing, link Handle, at uint32) bool {
	if existing == link {
		return true
	}
	if existing == 0 || link == 0 {
		return false
	}
	ra, lSym, lErr, lPad, lSize, lKids, lExtra, lExt := p.decodeEquiv(existing)
	rb, rSym, rErr, rPad, rSize, rKids, rExtra, rExt := p.decodeEquiv(link)
	if lSym != rSym {
		return false
	}
	if p.notes.on && ra != nil && rb != nil && lKids != 0 && rKids != 0 && lPad+lSize == rPad+rSize {
		p.noteCount(p.kidSpan(ra.childrenStart, lKids), p.kidSpan(rb.childrenStart, rKids), at)
	}
	if lErr && rErr {
		return true
	}
	return lPad == rPad && lSize == rSize && lKids == rKids && lExtra == rExtra &&
		(!p.ext.active || (!lExt && !rExt) || p.extStateEq(existing, link))
}

func (p *Parser) addLink(self int32, link stackLink) { // C/stack.c stack_node_add_link
	if link.node == self {
		return
	}
	node := &p.nodes[self]
	lc := int(node.linkCount)
	for i := 0; i < lc; i++ {
		existing := p.nodeLink(self, i)
		equiv := false
		if p.notes.on {
			equiv = p.equivAndNoteLinks(existing.sub, link.sub, p.nodes[link.node].position.bytes)
		} else {
			equiv = p.subtreeEquivalent(existing.sub, link.sub)
		}
		if equiv {
			if existing.node == link.node {
				if p.dynPrec(link.sub) > p.dynPrec(existing.sub) {
					node = &p.nodes[self]
					if i == 0 {
						node.link0Sub = link.sub
					} else {
						p.linkPool[node.extraLinks-1][i-1].sub = link.sub
					}
					node.dynPrec = p.nodes[link.node].dynPrec + p.dynPrec(link.sub)
				}
				return
			}
			en, ln := &p.nodes[existing.node], &p.nodes[link.node]
			if en.state == ln.state && en.position.bytes == ln.position.bytes && en.errorCost == ln.errorCost {
				target := existing.node
				targetLC := int(ln.linkCount)
				for j := 0; j < targetLC; j++ {
					p.addLink(target, p.nodeLink(link.node, j))
				}
				dp := p.nodes[link.node].dynPrec
				if link.sub != 0 {
					dp += p.dynPrec(link.sub)
				}
				node = &p.nodes[self]
				if dp > node.dynPrec {
					node.dynPrec = dp
				}
				return
			}
		}
	}
	node = &p.nodes[self]
	if node.linkCount == maxLinkCount {
		return
	}
	p.nodeRetain(link.node)
	nodeCount := p.nodes[link.node].nodeCount
	dp := p.nodes[link.node].dynPrec
	node = &p.nodes[self]
	if node.linkCount == 0 {
		node.link0Sub, node.link0Node, node.link0Pend = link.sub, link.node, link.pending
	} else {
		if node.extraLinks == 0 {
			ov := p.allocLinkOverflow()
			node = &p.nodes[self]
			node.extraLinks = ov
		}
		p.linkPool[node.extraLinks-1][node.linkCount-1] = link
	}
	node.linkCount++
	if link.sub != 0 {
		nodeCount += p.subtreeNodeCount(link.sub)
		dp += p.dynPrec(link.sub)
	}
	if nodeCount > node.nodeCount {
		node.nodeCount = nodeCount
	}
	if dp > node.dynPrec {
		node.dynPrec = dp
	}
}

func (p *Parser) headDelete(h *stackHead) { // C/stack.c stack_head_delete
	if h.node >= 0 {
		p.nodeRelease(h.node)
	}
}

func (p *Parser) addVersion(original int, node int32) int { // C/stack.c ts_stack__add_version
	o := &p.heads[original]
	if len(p.heads) == cap(p.heads) {
		p.heads = grow(&p.led, p.heads, 1)
	}
	p.heads = append(p.heads, stackHead{node: node, nodeCountAtLastError: o.nodeCountAtLastError, lastExternal: o.lastExternal, status: headActive, streamCursor: o.streamCursor})
	p.nodeRetain(node)
	return len(p.heads) - 1
}

func (p *Parser) addSlice(original int, node int32, subtrees []Handle) { // C/stack.c ts_stack__add_slice
	for i := len(p.slices) - 1; i >= 0; i-- {
		v := p.slices[i].version
		if p.heads[v].node == node {
			if len(p.slices) == cap(p.slices) {
				p.slices = grow(&p.led, p.slices, 1)
			}
			p.slices = append(p.slices, stackSlice{})
			copy(p.slices[i+2:], p.slices[i+1:])
			p.slices[i+1] = stackSlice{subtrees: subtrees, version: v}
			return
		}
	}
	v := p.addVersion(original, node)
	if len(p.slices) == cap(p.slices) {
		p.slices = grow(&p.led, p.slices, 1)
	}
	p.slices = append(p.slices, stackSlice{subtrees: subtrees, version: v})
}

func (p *Parser) getBuf() []Handle {
	if n := len(p.bufs); n > 0 {
		b := p.bufs[n-1]
		p.bufs[n-1] = nil
		p.bufs = p.bufs[:n-1]
		return b[:0]
	}
	return mkCap[Handle](&p.led, 16)
}

func (p *Parser) putBuf(b []Handle) {
	if cap(b) != 0 {
		if len(p.bufs) == cap(p.bufs) {
			p.bufs = grow(&p.led, p.bufs, 1)
		}
		p.bufs = append(p.bufs, b[:0])
	}
}

const (
	popCount = iota
	popAll
)

// C/stack.c stack__iter with pop_count_callback or pop_all_callback.
func (p *Parser) iter(version int, mode int, goal uint32) []stackSlice {
	clear(p.slices)
	p.slices = p.slices[:0]
	p.iters = p.iters[:0]
	if len(p.iters) == cap(p.iters) {
		p.iters = grow(&p.led, p.iters, 1)
	}
	p.iters = append(p.iters, stackIter{node: p.heads[version].node, subtrees: p.getBuf(), pending: true})
	for len(p.iters) > 0 {
		size := len(p.iters)
		for i := 0; i < size; i++ {
			it := &p.iters[i]
			node := it.node
			lc := int(p.nodes[node].linkCount)
			var pop, stop bool
			if mode == popCount {
				pop = it.subtreeCount == goal
				stop = pop
			} else {
				pop = lc == 0
			}
			if lc == 0 && !pop && p.local.on {
				if !p.growStack() {
					p.local.lost = true
				}
				lc = int(p.nodes[node].linkCount)
			}
			stop = stop || lc == 0
			if pop {
				subs := it.subtrees
				if !stop {
					{
						nextBuf := p.getBuf()
						values := subs
						subs = nextBuf
						if len(values) > cap(subs)-len(subs) {
							subs = grow(&p.led, subs, len(values))
						}
						subs = append(subs, values...)
					}
				}
				for a, b := 0, len(subs)-1; a < b; a, b = a+1, b-1 {
					subs[a], subs[b] = subs[b], subs[a]
				}
				p.addSlice(version, node, subs)
			}
			if stop {
				if !pop {
					p.putBuf(it.subtrees)
				}
				p.iters = deleteAt(p.iters, i)
				i--
				size--
				continue
			}
			for j := 1; j <= lc; j++ {
				var next *stackIter
				var link stackLink
				if j == lc {
					nd := &p.nodes[node]
					link = stackLink{sub: nd.link0Sub, node: nd.link0Node, pending: nd.link0Pend}
					next = &p.iters[i]
				} else {
					if len(p.iters) >= maxIteratorCount {
						continue
					}
					link = p.linkPool[p.nodes[node].extraLinks-1][j-1]
					cur := p.iters[i]
					{
						nextBuf := p.getBuf()
						values := cur.subtrees
						cur.subtrees = nextBuf
						if len(values) > cap(cur.subtrees)-len(cur.subtrees) {
							cur.subtrees = grow(&p.led, cur.subtrees, len(values))
						}
						cur.subtrees = append(cur.subtrees, values...)
					}
					if len(p.iters) == cap(p.iters) {
						p.iters = grow(&p.led, p.iters, 1)
					}
					p.iters = append(p.iters, cur)
					next = &p.iters[len(p.iters)-1]
				}
				next.node = link.node
				if link.sub != 0 {
					if len(next.subtrees) == cap(next.subtrees) {
						next.subtrees = grow(&p.led, next.subtrees, 1)
					}
					next.subtrees = append(next.subtrees, link.sub)
					if !p.extra(link.sub) {
						next.subtreeCount++
						if !link.pending {
							next.pending = false
						}
					}
				} else {
					next.subtreeCount++
					next.pending = false
				}
			}
		}
	}
	return p.slices
}

func (p *Parser) push(version int, sub Handle, pending bool, state uint16) { // C/stack.c ts_stack_push
	h := &p.heads[version]
	n := p.nodeNew(h.node, sub, pending, state)
	h = &p.heads[version]
	if sub == 0 {
		h.nodeCountAtLastError = p.nodes[n].nodeCount
	}
	h.node = n
}

func (p *Parser) removeVersion(v int) { // C/stack.c ts_stack_remove_version
	p.headDelete(&p.heads[v])
	p.heads = deleteAt(p.heads, v)
}

func (p *Parser) renumber(v1, v2 int) { // C/stack.c ts_stack_renumber_version
	if v1 == v2 {
		return
	}
	if p.heads[v2].summary != nil && p.heads[v1].summary == nil {
		p.heads[v1].summary = p.heads[v2].summary
	}
	p.headDelete(&p.heads[v2])
	p.heads[v2] = p.heads[v1]
	p.heads = deleteAt(p.heads, v1)
}

func (p *Parser) canMerge(v1, v2 int) bool { // C/stack.c ts_stack_can_merge
	h1, h2 := &p.heads[v1], &p.heads[v2]
	n1, n2 := &p.nodes[h1.node], &p.nodes[h2.node]
	return h1.status == headActive && h2.status == headActive && n1.state == n2.state &&
		n1.position.bytes == n2.position.bytes && n1.errorCost == n2.errorCost &&
		h1.streamCursor == h2.streamCursor &&
		p.extStateEq(h1.lastExternal, h2.lastExternal)
}

func (p *Parser) merge(v1, v2 int) bool { // C/stack.c ts_stack_merge
	if !p.canMerge(v1, v2) {
		return false
	}
	n1, n2 := p.heads[v1].node, p.heads[v2].node
	for i := 0; i < int(p.nodes[n2].linkCount); i++ {
		p.addLink(n1, p.nodeLink(n2, i))
	}
	if p.nodes[n1].state == 0 {
		p.heads[v1].nodeCountAtLastError = p.nodes[n1].nodeCount
	}
	p.removeVersion(v2)
	return true
}

func (p *Parser) haltedCount() int { // C/stack.c ts_stack_halted_version_count
	c := p.halted
	for i := p.turns; i < len(p.heads); i++ {
		if p.heads[i].status == headHalted {
			c++
		}
	}
	return c
}

// manyVersions is the length of the list of versions above which endTurns is worth its time. An
// ordinary parse stays far below: C keeps six versions after a round (C/parser.c MAX_VERSION_COUNT).
const manyVersions = 16

// endTurns notes that the versions up to this one have had their turn in this round. One that is
// halted or paused now stays in the list until condense, as in C, but no merge can meet it any
// more, so mergeCandidate passes over it. That matters when one version has run ahead, for example
// to the end of an open string: the others catch up in one round, one after another merges into a
// version that is there already, and thousands of halted ones stay behind. C goes through all of
// them for each reduction (C/parser.c:1043), so its time grows with the square of the text.
func (p *Parser) endTurns(version int) {
	for v := p.turns; v <= version; v++ {
		switch p.heads[v].status {
		case headHalted:
			p.halted++
		case headPaused:
		default:
			for len(p.nextAlive) <= v {
				p.nextAlive = push(&p.led, p.nextAlive, int32(v))
			}
		}
	}
	p.turns = version + 1
}

// endRound forgets the turns: condense removes the halted versions and wakes a paused one.
func (p *Parser) endRound() {
	p.turns, p.halted, p.nextAlive = 0, 0, p.nextAlive[:0]
}

// mergeCandidate returns the first version from j on that a merge can meet.
func (p *Parser) mergeCandidate(j int) int {
	switch {
	case j >= p.turns:
		return j
	case j < len(p.nextAlive):
		return int(p.nextAlive[j])
	}
	return p.turns
}

func (p *Parser) errorCostOf(v int) uint32 { // C/stack.c ts_stack_error_cost
	h := &p.heads[v]
	n := &p.nodes[h.node]
	r := n.errorCost
	if h.status == headPaused || (n.state == 0 && n.link0Sub == 0) {
		r += costPerRecovery
	}
	return r
}

func (p *Parser) nodeCountSinceError(v int) uint32 { // C/stack.c ts_stack_node_count_since_error
	h := &p.heads[v]
	n := &p.nodes[h.node]
	if n.nodeCount < h.nodeCountAtLastError {
		h.nodeCountAtLastError = n.nodeCount
	}
	return n.nodeCount - h.nodeCountAtLastError
}
