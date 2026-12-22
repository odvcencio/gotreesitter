package ccore

// The end of a local reparse (local.go): where the parser stops, and the new tree.

// localDone reports whether the parser is, before the old node that it is about to take,
// where the old parser was. It then makes the new tree.
func (p *Parser) localDone() bool {
	l := &p.local
	x := p.nodes[p.heads[0].node].position.bytes
	if len(p.heads) > 1 || x < l.from || x == l.from && l.empty {
		return false
	}
	// k is the last step that the old node is in. rn[m] is the largest node that it begins.
	rn, k, m := p.rn, l.level, len(p.rn)-1
	for k > 0 && (k >= m || rn[k].tree != l.steps[k].h) {
		k--
	}
	l.level = k
	if k >= m || rn[m].byteOffset != x {
		return false
	}
	for m > k+1 && rn[m].childIndex == 0 {
		m--
	}
	path, parent, slot := rn[:m+1], rn[m-1].tree, rn[m].childIndex
	at := p.placeAfter(p.children(parent)[:slot], x)
	switch {
	case slot == 0,
		p.extra(rn[m].tree) && at != placeAt(x), // the old parser had yet to end the node before it
		p.noted(unsurePlaces, parent, slot, x, true),
		l.extras && p.noted(extraPlaces, parent, slot, x, true),
		!p.oneWay(path),
		!p.sameStack(path, k):
		return false
	}
	p.notes.end = at - p.notes.edit.shift(true)
	p.rejoin(path, k)
	return true
}

// oneWay reports whether there is one way to the last node of path, on the stack and on that
// of the old parser. If versions had met since the start, there are more until the parser
// takes one of them.
func (p *Parser) oneWay(path []reusableEntry) bool {
	for n := p.heads[0].node; n != p.local.base; n = p.nodes[n].link0Node {
		if p.nodes[n].linkCount > 1 {
			return false
		}
	}
	met, start := p.notes.was[metPlaces], p.local.start
	i, b := len(path)-1, path[len(path)-1].byteOffset
	if next := spanAfter(met, placeAt(start)); next == len(met) || met[next].from > placeAt(b)+1-p.notes.edit.shift(true) {
		return true
	}
	for i--; i >= 0 && path[i+1].byteOffset > start; i-- {
		h, b := path[i].tree, path[i+1].byteOffset
		for slot := path[i+1].childIndex; slot > 0 && b > start; slot-- {
			if p.noted(metPlaces, h, slot, b, b > p.notes.edit.start) {
				return false
			}
			b -= p.totalSize(p.children(h)[slot-1]).bytes
		}
	}
	return true
}

// localCut tells what the stack has for the node path[level]: all above the stack node
// under. If list is set, that is for all nodes of a list from path[level] on.
type localCut struct {
	level int
	under int32
	from  uint32 // the children before this one are still those of the old node
	list  bool
}

// sameStack reports whether the stack is the one that the old parser had before the last
// node of path: for each node of path, the children before the way. Extras may differ. The
// nodes up to path[k] are steps. It leaves in l.cuts what the stack has for each node.
func (p *Parser) sameStack(path []reusableEntry, k int) bool {
	l := &p.local
	n, cuts := p.heads[0].node, l.cuts[:0]
	defer func() { l.cuts = cuts }()
	for i := len(path) - 2; ; {
		h, slot := path[i].tree, path[i+1].childIndex
		if (p.isFold(h) || slot > 0 && p.foldedPair(h, n)) && !(i == k && l.up == k+1 && p.onlyExtras(h, slot)) {
			// The parser had folded the parts of the list before the way into one node.
			top, sym, some := p.partsBefore(path, i)
			if some {
				if top <= k && l.up > top || p.t.hasNonZeroAlias(p.recMeta(h).productionID) {
					return false
				}
				for p.onExtra(n) {
					n = p.nodes[n].link0Node
				}
				if !p.onSymbol(n, sym) || sym == p.symbol(h) && !p.foldsAt(sym, p.nodes[n].state, path[i+1].tree) {
					return false
				}
				n = p.nodes[n].link0Node
				cuts = push(&p.led, cuts, localCut{level: top, under: n, list: true})
			} else {
				for j := i; j >= top; j-- {
					cuts = push(&p.led, cuts, localCut{level: j, under: n})
				}
			}
			if top <= k {
				return some && p.nodes[n].position.bytes == path[top].byteOffset && p.nodes[n].state == l.steps[top].state
			}
			i = top - 1
			continue
		}
		cut := localCut{level: i}
		if i == k {
			if l.up > k+1 {
				return false
			}
			if l.up == k+1 { // the stack begins at the child on the way down
				cut.from = l.steps[k].slot
			}
		}
		kids := p.children(h)[cut.from:slot]
		for j := len(kids); ; j-- {
			for j > 0 && p.extra(kids[j-1]) {
				j--
			}
			if j == 0 {
				break
			}
			for p.onExtra(n) {
				n = p.nodes[n].link0Node
			}
			if !p.onSymbol(n, p.symbol(kids[j-1])) {
				return false
			}
			n = p.nodes[n].link0Node
		}
		if i == k && (k == 0 || l.up == k+1) {
			for n != l.base && p.onExtra(n) {
				n = p.nodes[n].link0Node
			}
		}
		cut.under = n
		cuts = push(&p.led, cuts, cut)
		if i == k {
			if k == 0 || l.up == k+1 {
				return n == l.base
			}
			return p.nodes[n].position.bytes == path[k].byteOffset && p.nodes[n].state == l.steps[k].state
		}
		i--
	}
}

// onlyExtras reports whether there are only extras on the stack, and between the place
// where the parser started, in the old node h, and its child at slot.
func (p *Parser) onlyExtras(h Handle, slot uint32) bool {
	n := p.heads[0].node
	for n != p.local.base && p.onExtra(n) {
		n = p.nodes[n].link0Node
	}
	if n != p.local.base {
		return false
	}
	for _, kid := range p.children(h)[p.local.steps[p.local.up-1].slot:slot] {
		if !p.extra(kid) {
			return false
		}
	}
	return true
}

// onExtra reports whether the stack node n has an extra under it.
func (p *Parser) onExtra(n int32) bool {
	nd := &p.nodes[n]
	return nd.linkCount == 1 && nd.link0Sub != 0 && p.extra(nd.link0Sub)
}

// onSymbol reports whether the parser is in the state that it would have if the stack node
// n had the symbol sym under it.
func (p *Parser) onSymbol(n int32, sym Symbol) bool {
	nd := &p.nodes[n]
	if nd.linkCount != 1 || nd.link0Sub == 0 || p.errorCost(nd.link0Sub) != 0 {
		return false
	}
	return p.symbol(nd.link0Sub) == sym || p.nextState(p.nodes[nd.link0Node].state, sym) == nd.state
}

// foldedPair reports whether h joins two parts of a list that are no lists themselves, and
// the parser has folded the first one into the parts before. The stack node n is the one
// before the second part.
func (p *Parser) foldedPair(h Handle, n int32) bool {
	for p.onExtra(n) {
		n = p.nodes[n].link0Node
	}
	nd := &p.nodes[n]
	return nd.linkCount == 1 && nd.link0Sub != 0 && p.symbol(nd.link0Sub) != p.symbol(p.children(h)[0]) && p.isPair(h, nd.state)
}

// partsBefore finds path[top], the first node of the list to which path[i] belongs. If some
// parts of the list come before the way, sym is the symbol of the one node that the parser
// had for them.
func (p *Parser) partsBefore(path []reusableEntry, i int) (top int, sym Symbol, some bool) {
	list := p.symbol(path[i].tree)
	for ; ; i-- {
		if path[i+1].childIndex > 0 {
			first := p.children(path[i].tree)[0]
			if sym = list; !some && p.height(list, first) == 0 {
				sym = p.symbol(first)
			}
			some = true
		}
		if i == 0 || p.height(list, path[i-1].tree) == 0 {
			return i, sym, some
		}
	}
}

// rejoin makes the new root, l.made, after sameStack: it copies the nodes of path with what
// is on the stack in place of their children before the way.
func (p *Parser) rejoin(path []reusableEntry, k int) {
	l := &p.local
	n, i, made := p.heads[0].node, len(path)-2, Handle(0) // made is the new node for path[i+1]
	for _, cut := range l.cuts {
		h, slot, ok := path[i].tree, path[i+1].childIndex, false
		if cut.list {
			made, ok = p.rejoinList(path, cut.level, i, n, cut.under, made)
		} else {
			old := p.children(h)
			kids := push(&p.led, l.kids[:0], old[:cut.from]...)
			if kids, ok = p.unstack(kids, n, cut.under); ok {
				if made != 0 {
					kids, slot = push(&p.led, kids, made), slot+1
				}
				end := uint32(len(kids))
				l.kids = push(&p.led, kids, old[slot:]...)
				made = p.remake(h, l.kids, cut.from, slot, end)
			}
		}
		if !ok {
			l.lost, l.made = true, path[0].tree
			return
		}
		n, i = cut.under, cut.level-1
	}
	for ; i >= 0; i-- {
		made = p.withKid(path[i].tree, path[i+1].childIndex, made)
	}
	l.made = made
}

// unstack appends to kids what the stack has from the node n down to the node under, and
// finishes the nodes that the parser has made. It returns false if the parser has to stop.
func (p *Parser) unstack(kids []Handle, n, under int32) (_ []Handle, ok bool) {
	from := len(kids)
	for ; n != under; n = p.nodes[n].link0Node {
		kids = push(&p.led, kids, p.nodes[n].link0Sub)
	}
	made := kids[from:]
	for a, b := 0, len(made)-1; a < b; a, b = a+1, b-1 {
		made[a], made[b] = made[b], made[a]
	}
	at := p.nodes[under].position.bytes
	for i, kid := range made {
		size := p.totalSize(kid).bytes
		if made[i], ok = p.finishNode(kid, at); !ok {
			made[i] = kid
			return kids, false
		}
		at += size
	}
	return kids, true
}

// withKid is a copy of the node h with another child at slot.
func (p *Parser) withKid(h Handle, slot uint32, kid Handle) Handle {
	p.local.kids = push(&p.led, p.local.kids[:0], p.children(h)...)
	p.local.kids[slot] = kid
	return p.remake(h, p.local.kids, slot, slot+1, slot+1)
}

// remake is a copy of the node o with other children: those from a to oldEnd are now those
// from a to newEnd.
func (p *Parser) remake(o Handle, kids []Handle, a, oldEnd, newEnd uint32) Handle {
	was := *p.rec(o)
	dyn := was.dynamicPrecedence
	for _, kid := range p.kidSpan(was.childrenStart, was.childCount)[a:oldEnd] {
		dyn -= p.dynPrec(kid)
	}
	for _, kid := range kids[a:newEnd] {
		dyn += p.dynPrec(kid)
	}
	h, r := p.newNodeRec(was.symbol, kids, p.recMeta(o).productionID)
	p.sameNode(r, &was)
	r.dynamicPrecedence = dyn
	if p.isFold(o) {
		p.setHeight(r, kids[0], kids[len(kids)-1])
	}
	return h
}

// sameNode gives r what a node keeps when its children change.
func (p *Parser) sameNode(r, was *rec) {
	r.parseState = was.parseState
	r.flags = r.flags&^(heapFragileLeft|heapFragileRight) | was.flags&heapExtra
	if was.parseState == stateNone {
		r.flags |= heapFragileLeft | heapFragileRight
	}
}

// finishNode balances the lists in h, a node at byte at that the parser has made. It
// returns false if the parser has to stop.
func (p *Parser) finishNode(h Handle, at uint32) (Handle, bool) {
	if h&1 != 0 || !p.isNew(h) || p.childCount(h) == 0 {
		return h, true
	}
	p.finished = p.fixLists(h, at)
	return p.finished, p.balance()
}

// finishLocal ends the parse with the new root. ok is false if the parser has to stop.
func (p *Parser) finishLocal(root Handle, ok bool) bool {
	if !ok {
		p.finished = 0
		return p.notLocal("stopped")
	}
	p.finished, p.stop = root, ""
	p.local.done = true
	// The new tree keeps what is before the start and after the end.
	p.keepBytes(p.local.start)
	if p.notes.end != lastPlace {
		p.keepBytes(p.totalSize(root).bytes - uint32((p.notes.end+p.notes.edit.shift(true))/2))
	}
	return true
}

// keepBytes counts n bytes of old nodes as one reused node.
func (p *Parser) keepBytes(n uint32) {
	if n != 0 {
		p.reusedNodes, p.reusedBytes, p.largestReuse = p.reusedNodes+1, p.reusedBytes+uint64(n), max(p.largestReuse, n)
	}
}
