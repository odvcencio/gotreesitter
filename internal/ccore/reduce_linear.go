package ccore

// SetReduceCheck switches the cross-check of the linear reduction against the
// general walk on or off for this parser. Set it before parsing; it is off in
// normal use. The cross-check compares the pop (endpoint, version number and
// subtrees) before the parent is built.
func (p *Parser) SetReduceCheck(on bool) { p.reduceCheck = on }

// FastReductions returns the number of reductions that took the linear path
// since the parser was made.
func (p *Parser) FastReductions() int { return p.fastReductions }

// reduceLinear is C/parser.c:937 ts_parser__reduce for the case that one version is live and
// the pop walks a chain of stack nodes that each have one link. It gives the
// stack the state that the general path (iter, addSlice, addVersion) gives,
// and returns the same value (the index of the new version). ok is false when
// the chain is not linear; nothing has changed then, and the caller takes the
// general path. The walk is the specialisation of C/stack.c:324 stack__iter with
// the callback of C/stack.c:525 pop_count_callback, as ts_stack_pop_count
// (C/stack.c:534) runs it: every subtree on the way is collected, only
// non-extra subtrees count, and the walk stops right after the requested count.
func (p *Parser) reduceLinear(version int, sym Symbol, count uint32, dynPrec int32, productionID uint16, isFragile, endOfNonTerminalExtra bool) (int, bool) {
	if count == 0 {
		return 0, false
	}
	subs := p.getBuf()
	node := p.heads[version].node
	for n := uint32(0); n < count; {
		nd := &p.nodes[node]
		if nd.linkCount != 1 || nd.link0Sub == 0 {
			p.putBuf(subs)
			return 0, false
		}
		sub := nd.link0Sub
		if len(subs) == cap(subs) {
			subs = grow(&p.led, subs, 1)
		}
		subs = append(subs, sub)
		if !p.extra(sub) {
			n++
		}
		node = nd.link0Node
	}
	for a, b := 0, len(subs)-1; a < b; a, b = a+1, b-1 {
		subs[a], subs[b] = subs[b], subs[a]
	}
	if p.reduceCheck {
		p.checkLinear(version, count, node, subs)
	}
	// With one version and one slice the new version is index 1, and no merge
	// is tried (the only earlier index is the original version). The check of
	// the version cap cannot fire for index 1.
	p.fastReductions++
	sliceVersion := p.addVersion(version, node)
	var children []Handle
	children, p.trailing = p.removeTrailingExtras(subs, p.trailing)
	parent := p.newNode(sym, children, productionID)
	p.putBuf(subs)
	state := p.nodes[node].state
	next := p.nextState(state, sym)
	r := p.rec(parent)
	if endOfNonTerminalExtra && next == state {
		r.flags |= heapExtra
		p.local.extras = true
	}
	if isFragile {
		r.flags |= heapFragileLeft | heapFragileRight
		r.parseState = stateNone
	} else {
		r.parseState = state
	}
	r.dynamicPrecedence += dynPrec
	p.push(sliceVersion, parent, false, next)
	for _, t := range p.trailing {
		p.push(sliceVersion, t, false, next)
	}
	return 1, true
}

// reduceLinearInPlace is the fast path of reduceLinear when only one parser
// head is live and the table entry executes a single reduce action (either an
// unambiguous reduce or a repeat reduce paired with an ignored repetition
// shift). Because version 0 is the only head, it pops the linear chain and
// pushes the reduced parent directly on head 0 instead of creating a temporary
// version 1 (addVersion) and immediately collapsing it back into head 0
// (renumber). Returns false with no state changes when the chain is not linear.
func (p *Parser) reduceLinearInPlace(sym Symbol, count uint32, dynPrec int32, productionID uint16, isFragile, endOfNonTerminalExtra bool) bool {
	if count == 0 {
		return false
	}
	oldHead := p.heads[0].node
	node := oldHead
	var subsBuf [8]Handle
	nSubs := 0
	var buf []Handle
	for n := uint32(0); n < count; {
		nd := &p.nodes[node]
		if nd.linkCount != 1 || nd.link0Sub == 0 {
			if nd.linkCount == 0 && p.local.on && p.growStack() {
				continue
			}
			if buf != nil {
				p.putBuf(buf)
			}
			return false
		}
		sub := nd.link0Sub
		if buf == nil && nSubs < len(subsBuf) {
			subsBuf[nSubs] = sub
			nSubs++
		} else {
			if buf == nil {
				buf = p.getBuf()
				prefix := subsBuf[:nSubs]
				if len(prefix) > cap(buf)-len(buf) {
					buf = grow(&p.led, buf, len(prefix))
				}
				buf = append(buf, prefix...)
			}
			if len(buf) == cap(buf) {
				buf = grow(&p.led, buf, 1)
			}
			buf = append(buf, sub)
		}
		if !p.extra(sub) {
			n++
		}
		node = nd.link0Node
	}
	var subs []Handle
	if buf != nil {
		subs = buf
	} else {
		subs = subsBuf[:nSubs]
	}
	for a, b := 0, len(subs)-1; a < b; a, b = a+1, b-1 {
		subs[a], subs[b] = subs[b], subs[a]
	}
	if p.logf != nil {
		p.log("reduce sym:%s, child_count:%d", p.symName(sym), count)
	}
	p.reductions++
	p.fastReductions++
	var children []Handle
	if len(subs) > 0 && p.extra(subs[len(subs)-1]) {
		children, p.trailing = p.removeTrailingExtras(subs, p.trailing)
	} else {
		children = subs
		p.trailing = p.trailing[:0]
	}
	parent, r := p.newNodeRec(sym, children, productionID)
	if buf != nil {
		p.putBuf(buf)
	}
	state := p.nodes[node].state
	next := p.nextState(state, sym)
	if endOfNonTerminalExtra && next == state {
		r.flags |= heapExtra
		p.local.extras = true
	}
	if isFragile {
		r.flags |= heapFragileLeft | heapFragileRight
		r.parseState = stateNone
	} else {
		r.parseState = state
	}
	r.dynamicPrecedence += dynPrec

	// Release the popped linear chain back to p.free, transferring its reference
	// on node directly to head 0 (unless a popped node is shared, in which case
	// we stop releasing and retain node for head 0). When oldHead has a single
	// owner, overwrite it in place as the new head node to skip freeing and
	// immediately reallocating a stackNode and re-fetching parent's rec.
	h := &p.heads[0]
	h.status = headActive
	h.lookaheadWhenPaused = 0
	if p.nodes[oldHead].refCount == 1 {
		id := p.nodes[oldHead].link0Node
		for id != node {
			nd := &p.nodes[id]
			if nd.refCount > 1 {
				nd.refCount--
				p.nodes[node].refCount++
				break
			}
			nextID := nd.link0Node
			if len(p.free) == cap(p.free) {
				p.free = grow(&p.led, p.free, 1)
			}
			p.free = append(p.free, id)
			id = nextID
		}
		pn := &p.nodes[node]
		dst := &p.nodes[oldHead]
		dst.state = next
		dst.link0Sub, dst.link0Node, dst.link0Pend = parent, node, false
		dst.position = lenAdd(pn.position, lenAdd(r.padding, r.size))
		dst.errorCost = pn.errorCost + r.errorCost
		c := uint32(0)
		dp := pn.dynPrec
		if r.childCount != 0 {
			c = r.visibleDescendantCount
			dp += r.dynamicPrecedence
		}
		if r.flags&heapVisible != 0 {
			c++
		}
		if r.symbol == symErrorRepeat {
			c++
		}
		dst.nodeCount = pn.nodeCount + c
		dst.dynPrec = dp
	} else {
		p.nodes[oldHead].refCount--
		p.nodes[node].refCount++
		h.node = node
		p.push(0, parent, false, next)
	}
	for _, t := range p.trailing {
		p.push(0, t, false, next)
	}
	return true
}

// checkLinear runs the general walk on the same stack and compares: one slice,
// the same subtrees, the same node. It then undoes the walk's changes.
func (p *Parser) checkLinear(version int, count uint32, node int32, subs []Handle) {
	heads, refs := len(p.heads), p.nodes[node].refCount
	pop := p.iter(version, popCount, count)
	ok := len(pop) == 1 && pop[0].version == heads && p.heads[heads].node == node && len(pop[0].subtrees) == len(subs)
	if ok {
		for i := range subs {
			if subs[i] != pop[0].subtrees[i] {
				ok = false
			}
		}
	}
	if !ok {
		panic("ccore: the linear reduction differs from the general walk")
	}
	p.putBuf(pop[0].subtrees)
	p.heads = p.heads[:heads]
	p.nodes[node].refCount = refs
}
