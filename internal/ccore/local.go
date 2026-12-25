package ccore

import (
	"bytes"
	"unsafe"
)

// Local reparse. C has no counterpart.
//
// C's parser goes from the first byte to the last after every edit. It takes whole nodes
// from the old tree, but it has to take every list apart that holds the edit, so a changed
// byte costs the more, the longer those lists are.
//
// The old tree tells what was on the parser's stack at any place: the nodes to the left of
// the way down to that place. So the parser can start at the changed text with an empty
// stack. When a reduction needs more than the stack has, growStack puts the nodes to the
// left of the start under it. And the parser can stop: when it is about to take an old node
// after the changed text, and its stack is the one that the old parser had there, the rest
// of the old tree is what it would build next. rejoin (local_tree.go) then copies the nodes
// on the way down to the changed text. The new tree shares all others with the old one.
//
// The new tree has to be the one that a parse without an old tree makes. These rules see to
// that. internal/engine/local_grammar_test.go has examples for them.
//
//   - The parser starts and stops only at sure places (local_notes.go): no text after them
//     had a say in how the old parser came there.
//   - Where versions of the old parser had met, the old tree has only one of the ways to
//     that place. If the stack has to grow past it, the parser starts again before it.
//   - The parser takes an inner node only if a parse without an old tree makes it
//     (takesWhole). C takes more. The extras after that node come with it (takeExtras).
//   - The parser takes a token only if the lexer would read it in the same mode, or if a parse
//     without an old tree reads it in the state in which the old parser did.
//   - The parser stops only at a place that one way leads to, for it and for the old parser.
//     If it has met an extra, such as a comment, it does not stop where one had a say.
//   - A list can be split and joined again only if all its folds come from one production,
//     and no choice between two trees may look at the order of the folds (local_list.go).
//
// In all other cases the parser goes C's way through the whole text (parseWith): if the new
// text has an error, if the included ranges are others than those of the old tree, and for a
// source of tokens. If the text before the edits had an error, it goes that way too as soon as
// the change needs more than localWork steps, because most of these texts still have the error.
//
// C's way can take nodes and tokens from the old tree that a parse without one does not make. So
// its result stands only if it has an error. For a text without an error the parser tries the
// local reparse once more and gives it more steps. If that fails too, the engine parses the text
// without an old tree (Exact).
//
// A local reparse starts from a tree without an error. A tree with one keeps the last tree
// without one beside it (Tree.lastValid), so the edit that repairs the text starts from there.
//
// One fault of C stays. Because of what it takes from the old tree, C's way can find an error in
// a text that has none. The parser does not notice that if the local reparse before has given up,
// or if there was none: if a scanner had not saved all of its state, if the included ranges have
// changed, or if no tree since the first one was without an error.

const (
	localWork = 512     // the parser steps after which a local reparse gives up, see parseWith
	noLimit   = 1 << 30 // more steps than a text can need
	localLook = 64      // the tokens before the changed one that it looks at for a sure place

	tooFar = "far" // why it gives up after that many steps
)

// localRun is what a local reparse keeps.
type localRun struct {
	allowed bool // SetLocal
	on      bool // the parser is in a local reparse
	done    bool // the last parse was one
	lost    bool // the stack could not grow
	empty   bool // the last changed token is empty
	extras  bool // the parser has met an extra in the old tree or in the new text

	old   Handle // the root of the tree that it starts from
	why   string // what stood against it
	limit int    // the number of parser steps at which it gives up
	start uint32 // where it began
	from  uint32 // where the last changed token ends
	known uint32 // where the old parser read the next token in the same state, or maxByte
	first Handle // the first token, if it was read again
	made  Handle // the new root

	steps []localStep // the way down to the start
	base  int32       // the bottom of the stack
	up    int         // steps[up] is the largest node that begins at the bottom of the stack
	level int         // the last step that the reuse cursor is in
	met   int         // the step at which versions had met, if the stack has to grow past it

	cuts                     []localCut
	kids, foldKids, listKids []Handle // scratch
	parts                    []partOf // see canBePart
}

func (l *localRun) bytes() int {
	return cap(l.steps)*int(unsafe.Sizeof(localStep{})) + cap(l.cuts)*int(unsafe.Sizeof(localCut{})) + cap(l.parts)*int(unsafe.Sizeof(partOf{})) +
		(cap(l.kids)+cap(l.foldKids)+cap(l.listKids))*int(unsafe.Sizeof(Handle(0)))
}

// localStep is a node on the way down to the place where the parser starts.
type localStep struct {
	h     Handle
	at    Length     // where h starts
	nodes uint32     // the nodes before h, as the stack counts them
	ext   Handle     // the last external token before h
	slot  uint32     // the child on the way down
	state uint16     // the parser state before h
	list  bool       // see kidInList
	late  bool       // see enter
	last  tokenPlace // the last child before slot that holds a token and is not an extra
}

// tokenPlace is a child with the parser state before it.
type tokenPlace struct {
	h     Handle
	slot  uint32
	state uint16
	list  bool
}

// SetLocal lets the parser answer an edit with a local reparse. A new parser does not.
func (p *Parser) SetLocal(on bool) { p.local.allowed = on }

// LocalReparse reports whether the last parse was a local reparse. If it was not, why tells
// what stood against it, or is empty if there was no try.
func (p *Parser) LocalReparse() (done bool, why string) { return p.local.done, p.local.why }

// Exact reports whether the last parse gave the tree of a parse without an old tree. That is
// certain only if there was no old tree, or after a local reparse.
func (p *Parser) Exact() bool { return p.local.done || !p.reuseActive }

func (p *Parser) notLocal(why string) bool {
	p.local.why = why
	return false
}

// tryLocal parses src, the text after the edits of the tree l.old. It gives up after limit steps.
// If it returns false, the parser has to go through the whole text.
func (p *Parser) tryLocal(src []byte, limit int) bool {
	l := &p.local
	old := l.old
	p.clearCounts()
	switch {
	case p.totalSize(old).bytes != textEnd(p.includedRanges, src):
		return p.notLocal("length")
	case p.childCount(old) == 0:
		return p.notLocal("no children")
	case bytes.HasPrefix(src, []byte("\ufeff")) && p.padding(p.firstLeaf(old)).bytes < 3:
		return p.notLocal("byte order mark") // the lexer skips it only at the start of the text
	}
	p.src, p.stop, p.includedLexValid = src, "", false
	p.extReset(false)
	defer p.extFinish()

	if !p.hasChanges(old) { // the edits lie behind the last included range
		l.start, p.notes.end = p.totalSize(old).bytes, lastPlace
		p.reusedNodes++
		return p.finishLocal(old, true)
	}

	// the way down to the first changed token
	steps := push(&p.led, l.steps[:0], localStep{h: old, state: 1})
	for p.childCount(steps[len(steps)-1].h) != 0 {
		kid, ok := p.enter(&steps[len(steps)-1], -1)
		if !ok {
			break
		}
		steps = push(&p.led, steps, kid)
	}
	l.steps = steps
	l.from, l.empty = p.lastChange(old)
	l.limit = p.ops + limit

	// The parser starts at that token if it is still the same symbol, or before it.
	tok := Handle(0)
	if p.childCount(steps[len(steps)-1].h) == 0 {
		if tok = p.firstToken(steps); tok != 0 && p.replaceToken(steps, tok) {
			return true
		}
	}
	if tok == 0 || p.tokenBefore(steps) < 0 || !p.sureStep(steps, len(steps)-1) {
		steps, tok = p.sureSteps(p.stepsBefore(steps)), 0
	}
	p.runLocal(steps, tok)
	for l.met >= 0 {
		steps = p.sureSteps(steps[:l.met+1])
		p.runLocal(steps, 0)
	}
	return l.done
}

// clearCounts begins the counters of a run.
func (p *Parser) clearCounts() {
	p.reusedNodes, p.reusedBytes, p.largestReuse = 0, 0, 0
	p.shifts, p.reductions, p.maxVersions, p.multiTokens = 0, 0, 0, 0
	p.maxProcessed, p.selectCandidates, p.compressions = 0, 0, 0
}

// enter finds the child of st at slot, or its first changed child if slot is negative.
//
// An extra does not end what is before it: the parser does that when it reads the next
// token that is not an extra. So if an extra comes after an inner node, there is no place
// in it where the stack had what the tree has. The step into it is late. The same goes for a
// part of a list if the parser has not folded the parts before it yet.
func (p *Parser) enter(st *localStep, slot int) (kid localStep, ok bool) {
	kid.at, kid.nodes, kid.ext, kid.state, kid.late = st.at, st.nodes, st.ext, st.state, st.late
	st.last = tokenPlace{}
	left, ext := Handle(0), Handle(0) // left is the last child that is not an extra
	for i, h := range p.children(st.h) {
		if i == slot || slot < 0 && p.hasChanges(h) {
			if ext != 0 {
				kid.ext = p.lastExternalToken(ext)
			}
			st.slot = uint32(i)
			kid.h, kid.list = h, p.kidInList(st.h, st.list || left != 0, h)
			if left != 0 {
				parts := st.list || p.height(p.symbol(st.h), left) != 0 // there are two or more before h
				kid.late = kid.late || p.extra(h) && p.endsLate(left) || parts && !p.foldsAt(p.symbol(st.h), kid.state, h)
			}
			return kid, true
		}
		kid.at = lenAdd(kid.at, p.totalSize(h))
		kid.nodes += p.subtreeNodeCount(h)
		if p.ext.active && p.hasExternalTokens(h) {
			ext = h
		}
		if !p.extra(h) {
			if p.holdsToken(h) {
				st.last = tokenPlace{h: h, slot: uint32(i), state: kid.state, list: p.kidInList(st.h, st.list || left != 0, h)}
			}
			kid.state, left = p.stateAfterKid(st.h, st.list, kid.state, h), h
		}
	}
	return kid, false
}

// kidInList reports whether kid is a later part of the list to which node belongs. before
// tells whether parts of that list come before it: the parser had folded them into one node
// when it came to kid.
func (p *Parser) kidInList(node Handle, before bool, kid Handle) bool {
	return before && p.symbol(kid) == p.symbol(node) && p.childCount(kid) != 0 && !p.visible(node) && !p.named(node)
}

// foldsAt reports whether the parser folds two parts of a list into one node when it has read
// the first token of the node next. state is the one after a part of the list. The tables of
// tree-sitter fold them at once. Those of grammargen's older table builder can leave both on
// the stack.
func (p *Parser) foldsAt(list Symbol, state uint16, next Handle) bool {
	tok := p.symbol(p.firstLeaf(next))
	if uint32(tok) >= p.t.TokenCount {
		return true
	}
	for _, a := range p.tableEntry(p.nextState(state, list), tok).Actions {
		if a.Type == ActionReduce && a.Symbol == list && a.ChildCount == 2 {
			return true
		}
	}
	return false
}

// stateAfterKid is the parser state after kid, a child of node that is not an extra. state
// is the one before kid.
func (p *Parser) stateAfterKid(node Handle, list bool, state uint16, kid Handle) uint16 {
	next := p.nextState(state, p.symbol(kid))
	if list && next == p.nextState(state, p.symbol(node)) && p.isPair(node, state) {
		return state // kid is a part of the list: the parser folds it into the parts before
	}
	return next
}

// isPair reports whether h joins two parts of a list. state is the one after a part of that
// list. isFold does not tell this if the first part is no list itself. But the parser is in
// the same state after such a part and after a list.
func (p *Parser) isPair(h Handle, state uint16) bool {
	last := int(p.childCount(h)) - 1
	if last < 1 || p.visible(h) || p.named(h) {
		return false
	}
	kids := p.children(h)
	for _, kid := range kids[1:last] {
		if !p.extra(kid) {
			return false
		}
	}
	next := p.nextState(state, p.symbol(h))
	return next != 0 && p.nextState(state, p.symbol(kids[0])) == next && p.nextState(state, p.symbol(kids[last])) == next
}

// holdsToken reports whether there is a token in h. A reduction of no children has none.
func (p *Parser) holdsToken(h Handle) bool {
	if p.childCount(h) == 0 {
		return uint32(p.symbol(h)) < p.t.TokenCount
	}
	if p.totalSize(h).bytes != 0 {
		return true
	}
	for _, kid := range p.children(h) {
		if p.holdsToken(kid) {
			return true
		}
	}
	return false
}

// hasExtra reports whether h or a node in it is an extra.
func (p *Parser) hasExtra(h Handle) bool {
	if p.extra(h) {
		return true
	}
	if p.childCount(h) != 0 {
		for _, kid := range p.children(h) {
			if p.hasExtra(kid) {
				return true
			}
		}
	}
	return false
}

func (p *Parser) firstLeaf(h Handle) Handle {
	for p.childCount(h) != 0 {
		h = p.children(h)[0]
	}
	return h
}

// lastChange returns where the last changed token of old ends, and whether it is empty.
func (p *Parser) lastChange(old Handle) (end uint32, empty bool) {
	h, end := old, p.totalSize(old).bytes
	for p.childCount(h) != 0 {
		kids, e := p.children(h), end
		i := len(kids) - 1
		for ; i >= 0 && !p.hasChanges(kids[i]); i-- {
			e -= p.totalSize(kids[i]).bytes
		}
		if i < 0 {
			break
		}
		h, end = kids[i], e
	}
	return end, p.totalSize(h).bytes == 0
}

// tokenBefore returns the last step that has a token before the way down, or -1.
func (p *Parser) tokenBefore(steps []localStep) int {
	i := len(steps) - 1
	for i >= 0 && steps[i].last.h == 0 {
		i--
	}
	return i
}

// stepsBefore turns the way down to a token into the way to the token before it, or to the
// root if there is none.
func (p *Parser) stepsBefore(steps []localStep) []localStep {
	i := p.tokenBefore(steps)
	if i < 0 {
		return steps[:1]
	}
	for steps = steps[:i+1]; ; {
		st := &steps[len(steps)-1]
		kid, _ := p.enter(st, int(st.last.slot))
		steps = push(&p.led, steps, kid)
		if p.childCount(kid.h) == 0 {
			return steps
		}
		p.enter(&steps[len(steps)-1], int(p.childCount(kid.h)))
	}
}

// sureStep reports whether steps[i] starts at a sure place.
func (p *Parser) sureStep(steps []localStep, i int) bool {
	if steps[i].late {
		return false
	}
	for i > 0 && steps[i-1].slot == 0 {
		i--
	}
	return i == 0 || !p.noted(unsurePlaces, steps[i-1].h, steps[i-1].slot, steps[i].at.bytes, false)
}

// sureSteps turns the way down to a step into the way to the last sure place that is not
// after it.
func (p *Parser) sureSteps(steps []localStep) []localStep {
	for n := 0; len(steps) > 1 && !p.sureStep(steps, len(steps)-1); n++ {
		if n < localLook {
			for i := len(steps) - 2; steps[i].late; i-- {
				steps = steps[:i+1] // no place in a late step is sure
				steps[i].last = tokenPlace{}
			}
			steps = p.stepsBefore(steps)
		} else {
			steps = steps[:len(steps)-1]
		}
	}
	return steps
}

// stateBefore is the state in which a parse without an old tree reads the token after the
// steps: the one after the token before it that is not an extra. A parse that takes the
// node with that token from an old tree reads in the state after the node instead.
func (p *Parser) stateBefore(steps []localStep) uint16 {
	i := p.tokenBefore(steps)
	if i < 0 {
		return 1
	}
	at := steps[i].last
	for p.childCount(at.h) != 0 {
		st := localStep{h: at.h, state: at.state, list: at.list}
		p.enter(&st, int(p.childCount(at.h)))
		at = st.last
	}
	return p.nextState(at.state, p.symbol(at.h))
}

// firstToken reads the first token of the last step. It returns 0 if the symbol is another
// one now: only the same symbol ends the same nodes before it.
func (p *Parser) firstToken(steps []localStep) Handle {
	first := &steps[len(steps)-1]
	state := p.stateBefore(steps[:len(steps)-1])
	if state == 0 || int(state) >= len(p.t.LexModes) {
		return 0
	}
	p.nodes, p.free, p.linkPool, p.linkFree = p.nodes[:0], p.free[:0], p.linkPool[:0], p.linkFree[:0]
	n := p.nodeNew(-1, 0, false, state)
	p.nodes[n].position = first.at
	p.heads = push(&p.led, p.heads[:0], stackHead{node: n, lastExternal: first.ext, status: headActive})
	p.cacheTok, p.cacheAt = 0, 0
	p.tokens++
	tok, ok := p.lex(0, state)
	was := p.firstLeaf(first.h)
	if !ok || tok == 0 || p.stop != "" || p.symbol(tok) != p.symbol(was) {
		return 0
	}
	return tok
}

// replaceToken puts tok, the new reading of the last step, into a copy of the old tree. This
// makes the new tree if no other token has changed and tok ends where the old one does: the
// parser then goes the same way. No version that is gone may have looked at the changed text.
func (p *Parser) replaceToken(steps []localStep, tok Handle) bool {
	l := &p.local
	first := &steps[len(steps)-1]
	old, b := first.h, first.at.bytes
	if l.empty || b+p.totalSize(old).bytes != l.from || p.totalSize(tok).bytes != p.totalSize(old).bytes ||
		p.hasExternalTokens(tok) != p.hasExternalTokens(old) || !p.extStateEq(tok, old) ||
		hasSpan(p.notes.was[unsurePlaces], placeAt(b), placeAt(b)+1) {
		return false
	}
	if p.extra(old) {
		tok = p.setExtra(tok, true)
	}
	for i := len(steps) - 2; i >= 0; i-- {
		tok = p.withKid(steps[i].h, steps[i].slot, tok)
	}
	p.startNotes(b)
	l.start, p.notes.end = b, placeAt(l.from)-p.notes.edit.shift(true)
	return p.finishLocal(tok, true)
}

// runLocal parses from the start of the last step on. tok is the first token if the caller
// has read it. If the stack has to grow past a place where versions had met, l.met is the
// step at which the parser has to start instead.
func (p *Parser) runLocal(steps []localStep, tok Handle) bool {
	l := &p.local
	last := len(steps) - 1
	first := &steps[last]
	at := first.at.bytes
	l.steps, l.up, l.level, l.start = steps, last, last, at
	l.first, l.known, l.made, l.lost, l.extras, l.met = 0, maxByte, 0, false, false, -1
	if tok == 0 && p.tokens != 0 {
		p.extFinish() // the scanner has read ahead, and some do not forget what they have seen
	}
	if last > 0 {
		// The old parser read the first token in the state after the token before it. It then
		// ended the nodes that this token ends, and was in the state before the first step.
		if !p.hasChanges(p.firstLeaf(first.h)) {
			l.known = at
		} else {
			if tok == 0 {
				tok = p.firstToken(steps)
			}
			if tok == 0 {
				return p.notLocal("first token")
			}
			l.first = tok
		}
	}

	p.clearCounts()
	p.startNotes(at)
	p.hasError, p.curByte = false, at
	p.finished, p.accepts = 0, 0
	p.cacheTok, p.cacheAt, p.ext.cacheLast, p.cacheStreamCursor = l.first, at, first.ext, 0
	p.nodes, p.free, p.linkPool, p.linkFree, p.heads = p.nodes[:0], p.free[:0], p.linkPool[:0], p.linkFree[:0], p.heads[:0]
	l.base = p.bottomNode(first)
	p.sinkBase()
	p.heads = push(&p.led, p.heads, stackHead{node: l.base, status: headActive, lastExternal: first.ext})
	p.reuseActive = true
	p.rn, p.rnLastExt = p.rn[:0], first.ext
	child := uint32(0)
	for i := range steps {
		p.rn = push(&p.led, p.rn, reusableEntry{tree: steps[i].h, childIndex: child, byteOffset: steps[i].at.bytes})
		child = steps[i].slot
	}

	// the loop of parseWith, for a text without errors
	l.on = true
	defer func() { l.on, l.first = false, 0 }()
	position, lastPosition := at, at
	for {
		for version := 0; version < len(p.heads); version++ {
			versions := len(p.heads)
			p.maxVersions = max(p.maxVersions, versions)
			for p.heads[version].status == headActive {
				if !p.advance(version, versions == 1, lastPosition) {
					return p.notLocal("stopped")
				}
				if l.made != 0 {
					return p.finishLocal(l.made, !l.lost)
				}
				if l.lost {
					return p.notLocal("lost")
				}
				position = p.nodes[p.heads[version].node].position.bytes
				if position > lastPosition || (version > 0 && position == lastPosition) {
					lastPosition = position
					break
				}
			}
		}
		active := false
		for i := range p.heads {
			active = active || p.heads[i].status == headActive || p.heads[i].status == headShifted
		}
		switch {
		case !active && p.finished != 0 && p.errorCost(p.finished) == 0:
			root, ok := p.finishNode(p.finished, 0)
			return p.finishLocal(root, ok)
		case !active || p.hasError:
			return p.notLocal("no way on")
		case p.ops >= l.limit:
			return p.notLocal(tooFar)
		}
		if len(p.heads) > 1 {
			p.condense()
		}
	}
}

// bottomNode makes the lowest node of the stack, at the start of the step st. The more nodes a
// version has, the sooner the parser drops another one that has an error.
func (p *Parser) bottomNode(st *localStep) int32 {
	n := p.nodeNew(-1, 0, false, st.state)
	p.nodes[n].position, p.nodes[n].nodeCount = st.at, st.nodes
	p.nodes[n].refCount++
	return n
}

// sinkBase makes l.up the largest node that begins at the bottom of the stack.
func (p *Parser) sinkBase() {
	l := &p.local
	for l.up > 0 && l.steps[l.up-1].slot == 0 {
		l.up--
	}
}

// growStack puts the nodes to the left of the bottom of the stack under it. It returns
// false if there are none, or if the old tree does not have all that the stack had.
func (p *Parser) growStack() bool {
	l := &p.local
	if l.up == 0 || l.lost {
		return false
	}
	steps, top := l.steps, l.up-1
	kids := l.kids[:0]
	if st := &steps[top]; p.isFold(st.h) || st.list && p.isPair(st.h, st.state) {
		// The parser had folded the parts of the list before the bottom into one node.
		for top > 0 && p.height(p.symbol(steps[top].h), steps[top-1].h) != 0 {
			top--
		}
		left, extras := p.listBefore(steps[top:l.up])
		kids = push(&p.led, push(&p.led, kids, left), extras...)
	} else {
		kids = push(&p.led, kids, p.children(steps[top].h)[:steps[top].slot]...)
	}
	for i := range steps[top:l.up] {
		p.reusedNodes += int(steps[top+i].slot)
	}
	l.kids = kids
	at := steps[top].at.bytes
	for i, kid := range kids {
		at += p.totalSize(kid).bytes
		if hasPlace(p.notes.was[metPlaces], p.placeAfter(kids[:i+1], at)) {
			l.lost, l.met = true, top
			return false
		}
		l.extras = l.extras || p.extra(kid)
	}
	bottom := p.bottomNode(&steps[top])
	n, state := bottom, steps[top].state
	last := len(kids) - 1
	for _, kid := range kids[:last] {
		if !p.extra(kid) {
			state = p.nextState(state, p.symbol(kid))
		}
		n = p.nodeNew(n, kid, false, state)
	}
	base := &p.nodes[l.base]
	base.link0Sub, base.link0Node, base.linkCount = kids[last], n, 1
	base.refCount--
	// The stack nodes above the old bottom have sums that start there. Give the new ones the
	// sums that lead to the same.
	for d := base.dynPrec - p.dynPrec(kids[last]) - p.nodes[n].dynPrec; d != 0; n = p.nodes[n].link0Node {
		p.nodes[n].dynPrec += d
		if n == bottom {
			break
		}
	}
	l.base, l.up = bottom, top
	p.sinkBase()
	return true
}

// takesWhole reports whether a parse without an old tree makes the old node that the reuse
// cursor is at: the token that ended it is still there, and there was one version from the
// start of the node to the end of what that token has caused. Another version could have used
// what is before the node, and the stack can have something else there now. Or it could have
// read the token again in another state, and the old tree does not tell what the token was
// before that.
func (p *Parser) takesWhole() bool {
	t := &p.notes
	last := &p.rn[len(p.rn)-1]
	size := p.totalSize(last.tree).bytes
	if len(p.heads) > 1 || size == 0 {
		return false
	}
	end := last.byteOffset + size
	shift := t.edit.shift(end > t.edit.start)
	next, kept := p.nextKept(end)
	return kept && !hasSpan(t.was[unsurePlaces], placeAt(last.byteOffset)+1-shift, placeAt(next)+1-shift)
}

// takeExtras puts the extras after h on the stack, if h is an old node that version has taken
// whole. A parse without an old tree reads them before it ends that node. In the state after the
// node, they could be something else, and so could the token after them. nextKept has seen that
// none of them has changed.
func (p *Parser) takeExtras(version int, h Handle) {
	if !p.local.on || p.childCount(h) == 0 {
		return
	}
	for len(p.rn) != 0 {
		next := p.rn[len(p.rn)-1]
		if !p.extra(next.tree) || p.symbol(next.tree) == 0 { // the end of the text is an extra too
			p.local.known = next.byteOffset
			return
		}
		p.ops++
		p.shift(version, p.nodes[p.heads[version].node].state, next.tree, true)
		p.rnAdvanceAfterShift(version, next.tree)
	}
}

// nextKept returns where the first token after the node is that the reuse cursor is at, which
// can come after extras. The node ends at end. kept tells that neither the token nor an extra
// before it has changed.
func (p *Parser) nextKept(end uint32) (next uint32, kept bool) {
	next = end
	for i := len(p.rn) - 1; i > 0; i-- {
		for _, h := range p.children(p.rn[i-1].tree)[p.rn[i].childIndex+1:] {
			if kept, last := p.firstKept(h); last {
				return next, kept
			}
			next += p.totalSize(h).bytes
		}
	}
	return next, true
}

// firstKept is nextKept for the tokens in h. last tells that there is a changed token or extra
// in h, or a token that is not an extra.
func (p *Parser) firstKept(h Handle) (kept, last bool) {
	switch {
	case !p.hasChanges(h):
		return true, !p.extra(h) && p.holdsToken(h)
	case p.extra(h) || p.childCount(h) == 0:
		return false, true
	}
	for _, kid := range p.children(h) {
		if kept, last = p.firstKept(kid); last {
			break
		}
	}
	return kept, last
}
