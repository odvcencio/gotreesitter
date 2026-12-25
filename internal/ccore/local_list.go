package ccore

// Lists, for the local reparse (local.go).
//
// The parser makes a repetition as a chain: list → list part. C/subtree.c:333
// ts_subtree_compress then turns the chain into a balanced tree of nodes with the list's
// symbol, each of which joins two parts and the extras between them. A node that joins two
// parts is a fold here. A local reparse splits such a tree at the change and joins it again
// with new parts. This takes a number of steps that grows with the depth of the tree, not
// with the length of the list. join is the join of balanced (AVL) search trees, with the
// extras in place of the keys.

// isFold reports whether h joins two parts of a list. A production with an alias tells its
// children by their number, so such nodes stay as the parser makes them.
func (p *Parser) isFold(h Handle) bool {
	return p.childCount(h) >= 2 && p.repeatDepth(h) > 0 && !p.t.hasNonZeroAlias(p.recMeta(h).productionID)
}

// isBalanced reports whether h can be a list that is no chain: its last part can be a list
// too. A part with two children looks the same as a list of two parts, but its first child
// is no part by itself: it can be the comma before an item.
func (p *Parser) isBalanced(h Handle) bool {
	if !p.isFold(h) {
		return false
	}
	_, _, r := p.foldParts(h, h)
	return p.symbol(r) == p.symbol(h) && p.childCount(r) >= 2 && p.canBePart(p.symbol(h), p.symbol(p.children(r)[0]))
}

// partOf tells whether a symbol can be a part of a list by itself.
type partOf struct {
	list, part Symbol
	ok         bool
}

// canBePart reports whether a node with the symbol part can be a part of a list by itself: in
// some state, the parser goes on after it as after a list (see isPair). Tree-sitter's tables
// do that only for a symbol that no longer part of the list begins with. The parser keeps the
// answers.
func (p *Parser) canBePart(list, part Symbol) bool {
	l := &p.local
	for _, known := range l.parts {
		if known.list == list && known.part == part {
			return known.ok
		}
	}
	ok := false
	for state := uint32(1); state < p.t.StateCount && !ok; state++ {
		after := p.nextState(uint16(state), list)
		ok = after != 0 && after == p.nextState(uint16(state), part)
	}
	l.parts = push(&p.led, l.parts, partOf{list, part, ok})
	return ok
}

// foldParts takes the fold h of a list apart.
func (p *Parser) foldParts(like, h Handle) (l Handle, extras []Handle, r Handle) {
	p.sameFold(like, h)
	kids := p.children(h)
	last := len(kids) - 1
	return kids[0], kids[1:last], kids[last]
}

// sameFold gives the local run up if like and h, folds of one list, have different
// productions. Those of tree-sitter's tables have the same one: list → list list. Those of
// grammargen's older table builder can be list → list part, with the fields of the part.
func (p *Parser) sameFold(like, h Handle) {
	p.local.lost = p.local.lost || p.recMeta(like).productionID != p.recMeta(h).productionID
}

// newFold joins l and r. It takes the symbol and the production from the fold like.
func (p *Parser) newFold(like, l Handle, extras []Handle, r Handle) Handle {
	kids := push(&p.led, push(&p.led, push(&p.led, p.local.foldKids[:0], l), extras...), r)
	p.local.foldKids = kids
	h, f := p.newNodeRec(p.symbol(like), kids, p.recMeta(like).productionID)
	f.parseState = stateNone
	f.flags |= heapFragileLeft | heapFragileRight
	p.setHeight(f, l, r)
	return h
}

// height is the number of folds on the longest way down in h, a list with the symbol sym
// or a part of it.
func (p *Parser) height(sym Symbol, h Handle) uint32 {
	if !p.isFold(h) || p.symbol(h) != sym {
		return 0
	}
	return p.repeatDepth(h)
}

// setHeight sets the height of the fold f of l and r. C/subtree.c:514 leaves it at 0 if l
// is no list itself. Joined lists need the real height to stay balanced.
func (p *Parser) setHeight(f *rec, l, r Handle) {
	f.repeatDepth = uint16(min(1+max(p.height(f.symbol, l), p.height(f.symbol, r)), 1<<16-1))
}

// join makes one list of l, extras and r.
func (p *Parser) join(like, l Handle, extras []Handle, r Handle) Handle {
	sym := p.symbol(like)
	switch hl, hr := p.height(sym, l), p.height(sym, r); {
	case hl > hr+1:
		a, x, b := p.foldParts(like, l)
		b = p.join(like, b, extras, r)
		if p.height(sym, b) > p.height(sym, a)+1 {
			c, y, d := p.foldParts(like, b)
			if p.height(sym, c) > p.height(sym, d) {
				c1, z, c2 := p.foldParts(like, c)
				return p.newFold(like, p.newFold(like, a, x, c1), z, p.newFold(like, c2, y, d))
			}
			return p.newFold(like, p.newFold(like, a, x, c), y, d)
		}
		return p.newFold(like, a, x, b)
	case hr > hl+1:
		a, x, b := p.foldParts(like, r)
		a = p.join(like, l, extras, a)
		if p.height(sym, a) > p.height(sym, b)+1 {
			c, y, d := p.foldParts(like, a)
			if p.height(sym, d) > p.height(sym, c) {
				d1, z, d2 := p.foldParts(like, d)
				return p.newFold(like, p.newFold(like, c, y, d1), z, p.newFold(like, d2, x, b))
			}
			return p.newFold(like, c, y, p.newFold(like, d, x, b))
		}
		return p.newFold(like, a, x, b)
	}
	return p.newFold(like, l, extras, r)
}

// listBefore joins the parts to the left of the way down through a list. The extras are
// those between them and the way.
func (p *Parser) listBefore(steps []localStep) (left Handle, extras []Handle) {
	for i := len(steps) - 1; i >= 0; i-- {
		kids := p.children(steps[i].h)[:steps[i].slot]
		switch {
		case len(kids) == 0:
		case left == 0:
			left, extras = kids[0], kids[1:]
		default:
			p.sameFold(steps[len(steps)-1].h, steps[i].h)
			left = p.join(steps[i].h, kids[0], kids[1:], left)
		}
	}
	return left, extras
}

// rejoinList makes the new list for path[top] to path[i], a way down through an old list.
// The stack has the parts before the way in one node, and then extras, from the node n down
// to the node under. made is the new node for path[i+1], or 0.
func (p *Parser) rejoinList(path []reusableEntry, top, i int, n, under int32, made Handle) (list Handle, ok bool) {
	l, like := &p.local, path[top].tree
	extras := l.kids[:0]
	for ; p.onExtra(n); n = p.nodes[n].link0Node {
		extras = push(&p.led, extras, p.nodes[n].link0Sub)
	}
	for a, b := 0, len(extras)-1; a < b; a, b = a+1, b-1 {
		extras[a], extras[b] = extras[b], extras[a]
	}
	left, ok := p.finishNode(p.nodes[n].link0Sub, path[top].byteOffset)
	if !ok {
		return 0, false
	}
	// what the way leads to, and the parts after it
	right, between := Handle(0), l.listKids[:0]
	for j := i; j >= top; j-- {
		p.sameFold(like, path[j].tree)
		kids, slot := p.children(path[j].tree), path[j+1].childIndex
		if j < i {
			slot++
		}
		for _, kid := range kids[slot:] {
			if j == i && made != 0 {
				kid, made = made, 0
			} else {
				p.reusedNodes++
			}
			switch {
			case p.extra(kid) && right == 0:
				extras = push(&p.led, extras, kid)
			case p.extra(kid):
				between = push(&p.led, between, kid)
			case right == 0:
				right = kid
			default:
				right = p.join(like, right, between, kid)
				between = between[:0]
			}
		}
	}
	l.kids, l.listKids = extras, between
	list = p.join(like, left, extras, right)
	p.sameNode(p.rec(list), p.rec(like))
	return list, true
}

// listPart is a part of a list with the extras before it.
type listPart struct {
	h      Handle
	extras []Handle
}

// relist balances the list h, a new node at byte at. The parser has added new parts to an
// old list one by one, so the folds that hold them hang on the left.
func (p *Parser) relist(h Handle, at uint32) Handle {
	var parts []listPart
	left, end := h, at+p.totalSize(h).bytes
	for p.height(p.symbol(h), left) != 0 && p.isNew(left) {
		l, extras, r := p.foldParts(h, left)
		end -= p.totalSize(r).bytes
		parts = push(&p.led, parts, listPart{h: p.fixLists(r, end), extras: extras})
		for _, e := range extras {
			end -= p.totalSize(e).bytes
		}
		left = l
	}
	parts = push(&p.led, parts, listPart{h: p.fixLists(left, at)})
	for a, b := 0, len(parts)-1; a < b; a, b = a+1, b-1 {
		parts[a], parts[b] = parts[b], parts[a]
	}
	list := p.joinAll(h, parts)
	p.sameNode(p.rec(list), p.rec(h))
	return list
}

func (p *Parser) joinAll(like Handle, parts []listPart) Handle {
	if len(parts) == 1 {
		return parts[0].h
	}
	m := len(parts) / 2
	return p.join(like, p.joinAll(like, parts[:m]), parts[m].extras, p.joinAll(like, parts[m:]))
}

// fixLists balances the new lists in h, at byte at, that hold the place where the parser
// started: they begin with a list that can be much deeper than the parts after it. The
// other new lists are chains, which balance (C/parser.c:1919) takes care of.
func (p *Parser) fixLists(h Handle, at uint32) Handle {
	start := p.local.start
	if h&1 != 0 || !p.isNew(h) || p.childCount(h) == 0 || at > start || at+p.totalSize(h).bytes < start {
		return h
	}
	if p.isFold(h) {
		return p.relist(h, at)
	}
	kids := p.children(h)
	for i, kid := range kids {
		size := p.totalSize(kid).bytes
		kids[i] = p.fixLists(kid, at)
		at += size
	}
	return h
}
