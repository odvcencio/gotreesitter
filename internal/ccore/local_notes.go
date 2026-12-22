package ccore

import (
	"sort"
	"unsafe"
)

// Notes on how the parser came to a tree, for the local reparse (local.go). C has no
// counterpart.
//
// A place in the text is sure if no text after it had a say in how the parser came there.
// It is unsure if there were several versions when the parser was there, or if a version
// that is gone since had looked beyond it: with other text there, that version could have
// won. A parser that starts or stops at an unsure place could miss that.
//
// Where versions meet, the stack node has several links. The versions share what comes
// after it, up to the reduction that takes children from both sides of it. So the places
// after it are sure again, but the tree has only one of the ways that lead there.
//
// A tree keeps both kinds of places. Notes do not change once a tree has them.

// place is a moment of the parse. Each byte b has two: 2*b, before the parser reads the
// token there, and 2*b+1, after the reductions that this token causes.
type place uint32

const (
	maxByte   = ^uint32(0)
	lastPlace = ^place(0)
)

func placeAt(b uint32) place { return 2 * place(b) }

// placeSpan is the places from from up to, but without, to.
type placeSpan struct{ from, to place }

// notes has two lists of spans. Each is in order, with other places between its spans.
type notes struct {
	unsure []placeSpan
	met    []placeSpan // where versions had met between two children of a node
}

var noNotes notes // of a tree without such places

func (n *notes) bytes() int64 {
	if n == nil || n == &noNotes {
		return 0
	}
	return int64(unsafe.Sizeof(*n)) + int64(cap(n.unsure)+cap(n.met))*int64(unsafe.Sizeof(placeSpan{}))
}

// byteEdit is an edit of the text, in bytes.
type byteEdit struct{ start, oldEnd, newEnd uint32 }

var noEdit = byteEdit{maxByte, maxByte, maxByte}

// shift is what a place after the edit is ahead of the same place before it.
func (e *byteEdit) shift(after bool) place {
	if !after {
		return 0
	}
	return placeAt(e.newEnd) - placeAt(e.oldEnd)
}

// moveStart returns where a span that starts at from does so after the edit. If that is in
// the changed text, the span grows over all of it. Without new text, the places before and
// after the changed text become one.
func (e *byteEdit) moveStart(from place) place {
	switch b := uint32(from / 2); {
	case from <= placeAt(e.start) || b == e.start && e.newEnd > b:
		return from
	case b >= e.oldEnd:
		return from + e.shift(true)
	}
	return placeAt(e.start)
}

// moveEnd is moveStart for the end of a span.
func (e *byteEdit) moveEnd(to place) place {
	switch b := uint32((to - 1) / 2); { // the byte of the last place in the span
	case b < e.start || to == lastPlace:
		return to
	case b >= e.oldEnd:
		return to + e.shift(true)
	}
	return placeAt(e.newEnd) + 2
}

// edited returns the notes after the edit e.
func (n *notes) edited(e *byteEdit) *notes {
	if n == &noNotes {
		return n
	}
	move := func(spans []placeSpan) []placeSpan {
		if len(spans) == 0 {
			return nil
		}
		moved := make([]placeSpan, 0, len(spans))
		for _, s := range spans {
			moved = joinSpan(moved, placeSpan{e.moveStart(s.from), e.moveEnd(s.to)})
		}
		return moved
	}
	return &notes{unsure: move(n.unsure), met: move(n.met)}
}

// joinSpan appends s, which does not start before the last span. The list has room for it.
func joinSpan(spans []placeSpan, s placeSpan) []placeSpan {
	if n := len(spans); n > 0 && s.from <= spans[n-1].to {
		spans[n-1].to = max(spans[n-1].to, s.to)
		return spans
	}
	return append(spans, s)
}

// spanAfter returns the index of the first span that ends after the place x.
func spanAfter(spans []placeSpan, x place) int {
	return sort.Search(len(spans), func(i int) bool { return spans[i].to > x })
}

func hasPlace(spans []placeSpan, x place) bool {
	i := spanAfter(spans, x)
	return i < len(spans) && spans[i].from <= x
}

// noteTaker takes the notes of a parse while it runs.
type noteTaker struct {
	on     bool // this parse takes notes
	unsure []placeSpan
	met    []placeSpan

	several bool   // there are several versions
	since   place  // from this place on
	reach   uint32 // the byte up to which the lexer has looked since then

	// for compareStack: how far it has come, and where the first node ends whose number of
	// children it has looked at, in bytes from the start of the two trees
	shapeAt, shapeEnd uint32

	was       *notes   // of the old tree, or nil
	edit      byteEdit // of the old tree after those notes
	wasUnsure int      // the span of was.unsure that keepNotes looks at next
	wasMet    int      // the same for was.met
	end       place    // where the notes of a local reparse end, in the old text

	made  *notes  // of the new tree
	stack []int32 // scratch for noteMet
}

func (t *noteTaker) bytes() int {
	return (cap(t.unsure)+cap(t.met))*int(unsafe.Sizeof(placeSpan{})) + cap(t.stack)*4
}

// startNotes begins the notes of a parse that starts at byte at.
func (p *Parser) startNotes(at uint32) {
	t := &p.notes
	t.several, t.unsure, t.met, t.end = false, t.unsure[:0], t.met[:0], lastPlace
	if t.was != nil {
		t.wasUnsure, t.wasMet = spanAfter(t.was.unsure, placeAt(at)), spanAfter(t.was.met, placeAt(at))
	}
}

// addSpan puts a span into a list. Most come in the order of the text.
func (p *Parser) addSpan(spans []placeSpan, from, to place) []placeSpan {
	if from >= to {
		return spans
	}
	i, j := len(spans), len(spans)
	for i > 0 && spans[i-1].to >= from {
		i--
		if spans[i].from > to {
			j = i
		}
	}
	if i == j { // no other span meets it
		spans = push(&p.led, spans, placeSpan{})
		copy(spans[i+1:], spans[i:])
		spans[i] = placeSpan{from, to}
		return spans
	}
	spans[i] = placeSpan{min(from, spans[i].from), max(to, spans[j-1].to)}
	copy(spans[i+1:], spans[j:])
	return spans[:len(spans)-(j-i-1)]
}

// severalActions reports whether the parser goes on in more than one way.
func severalActions(actions []Action) bool {
	n := 0
	for i := range actions {
		if actions[i].Type != ActionShift || !actions[i].Repetition {
			n++
		}
	}
	return n > 1
}

// noteSeveral notes that there are several versions after the reductions that the token
// tok at byte at causes. An empty token has the same byte before and after it.
func (p *Parser) noteSeveral(at uint32, tok Handle) {
	t := &p.notes
	t.several, t.since, t.reach = true, placeAt(at), at
	if tok != 0 && p.totalSize(tok).bytes != 0 {
		t.since++
	}
	p.noteReach(at, tok)
}

// noteVersions is called when the number of versions has become one, or more than one.
func (p *Parser) noteVersions() {
	t := &p.notes
	if t.several {
		t.several = false
		t.unsure = p.addSpan(t.unsure, t.since, placeAt(t.reach))
		return
	}
	at := maxByte
	for i := range p.heads {
		at = min(at, p.nodes[p.heads[i].node].position.bytes)
	}
	p.noteSeveral(at, 0)
	p.noteReach(p.cacheAt, p.cacheTok)
}

// noteReach notes how far the lexer has looked to read the token tok at byte at. The
// version that takes the token can still die.
func (p *Parser) noteReach(at uint32, tok Handle) {
	if tok != 0 {
		p.notes.reach = max(p.notes.reach, at+p.totalSize(tok).bytes+p.lookaheadBytes(tok))
	}
}

// noteMet notes the places between kids where versions had met. The parser has popped kids
// from the stack node n.
func (p *Parser) noteMet(n int32, kids []Handle) {
	t := &p.notes
	if !t.on {
		return
	}
	stack := push(&p.led, t.stack[:0], n)
	for last := len(kids) - 1; last > 0; last-- {
		from := len(stack) // the nodes before kids[last]
		for _, n := range stack[:from] {
			for i := 0; i < int(p.nodes[n].linkCount); i++ {
				l := p.nodeLink(n, i)
				if l.sub != kids[last] || has(stack[from:], l.node) {
					continue
				}
				stack = push(&p.led, stack, l.node)
			}
		}
		stack = stack[:copy(stack, stack[from:])]
		for _, n := range stack {
			if nd := &p.nodes[n]; nd.linkCount > 1 {
				x := p.placeAfter(kids[:last], nd.position.bytes)
				t.met = p.addSpan(t.met, x, x+1)
				break // they are all at the same byte
			}
		}
	}
	t.stack = stack[:0]
}

func has(nodes []int32, n int32) bool {
	for _, m := range nodes {
		if m == n {
			return true
		}
	}
	return false
}

// noteShape notes the places at which the shape of h, a new node at byte at, decides: the
// parser has preferred h to another tree, and has compared the number of children of nodes
// in both. If text in or after the first such node changes, the other tree can win.
func (p *Parser) noteShape(h Handle, at uint32) {
	from, end := at, at+p.notes.shapeEnd
	for _, kid := range p.children(h) {
		next := from + p.totalSize(kid).bytes
		if next >= end {
			break
		}
		from = next
	}
	p.notes.unsure = p.addSpan(p.notes.unsure, placeAt(from)+1, placeAt(at+p.totalSize(h).bytes)+1)
}

// keepNotes takes over the notes for the old node from byte at to byte end, which the
// parser takes whole. A version that died in it can have looked beyond its end.
func (p *Parser) keepNotes(at, end uint32) {
	t := &p.notes
	after := end > t.edit.start
	shift := t.edit.shift(after)
	from, to := placeAt(at)+1-shift, placeAt(end)+2-shift
	keep := func(old, spans []placeSpan, next *int) []placeSpan {
		i := *next
		for i < len(old) && old[i].to <= from {
			i++
		}
		*next = i
		for ; i < len(old) && old[i].from < to; i++ {
			end := old[i].to
			if !after {
				end = t.edit.moveEnd(end)
			} else if end != lastPlace {
				end += shift
			}
			spans = p.addSpan(spans, max(old[i].from, from)+shift, end)
		}
		return spans
	}
	t.unsure = keep(t.was.unsure, t.unsure, &t.wasUnsure)
	t.met = keep(t.was.met, t.met, &t.wasMet)
}

// placeAfter returns the first place at which the stack had kids, which end at byte b.
func (p *Parser) placeAfter(kids []Handle, b uint32) place {
	i := len(kids) - 1
	for i >= 0 && p.extra(kids[i]) {
		i-- // not the extra but the token after it ends the node before it
	}
	if i >= 0 && p.endsLate(kids[i]) {
		return placeAt(b) + 1
	}
	return placeAt(b)
}

// endsLate reports whether the parser needed the token after h to end h.
func (p *Parser) endsLate(h Handle) bool {
	return p.childCount(h) != 0 || p.totalSize(h).bytes == 0
}

// unsureGap reports whether the place at byte b, before the child of the old node h at
// slot, was unsure. after tells whether it is after the edit.
func (p *Parser) unsureGap(h Handle, slot, b uint32, after bool) bool {
	if slot == 0 {
		return true
	}
	t := &p.notes
	x := p.placeAfter(p.children(h)[:slot], b) - t.edit.shift(after)
	return hasPlace(t.was.unsure, x) || p.isFold(h) && x&1 == 0 && hasPlace(t.was.unsure, x+1)
}

// takeNotes returns the notes for the new tree. A local reparse has made only those from
// where it started to t.end. The others are still those of the old tree.
func (p *Parser) takeNotes() *notes {
	t := &p.notes
	if !t.on {
		return nil
	}
	if t.several {
		t.several = false
		t.unsure = p.addSpan(t.unsure, t.since, lastPlace)
	}
	n := &notes{}
	if p.local.done {
		start := placeAt(p.local.start)
		n.unsure, n.met = p.splice(t.was.unsure, t.unsure, start), p.splice(t.was.met, t.met, start+1)
	} else {
		n.unsure, n.met = mk[placeSpan](&p.led, len(t.unsure)), mk[placeSpan](&p.led, len(t.met))
		copy(n.unsure, t.unsure)
		copy(n.met, t.met)
	}
	if len(n.unsure)+len(n.met) == 0 {
		return &noNotes
	}
	return n
}

// splice puts spans between those of old that begin up to the place start and those that
// end after the place t.end.
func (p *Parser) splice(old, spans []placeSpan, start place) []placeSpan {
	t := &p.notes
	i := sort.Search(len(old), func(i int) bool { return old[i].from > start })
	j := len(old)
	if t.end != lastPlace {
		j = max(i, spanAfter(old, t.end))
	}
	made := mkCap[placeSpan](&p.led, i+len(spans)+len(old)-j)[:i]
	if copy(made, old); i > 0 {
		made[i-1].to = t.edit.moveEnd(made[i-1].to)
	}
	for _, s := range spans {
		made = joinSpan(made, s)
	}
	for _, s := range old[j:] {
		if s.from += t.edit.shift(true); s.to != lastPlace {
			s.to += t.edit.shift(true)
		}
		made = joinSpan(made, s)
	}
	return made
}
