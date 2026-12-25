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
// That reduction prefers one of two trees. What changes in a part that both have in common
// changes both. But an extra there can be a child of one node in one tree, and of another
// node in the other tree. So it can matter how many extras there are. An extra can also
// change the order of the versions, which decides between two equal trees, and whether two
// trees count as one when versions meet.
//
// A tree keeps these three kinds of places. Notes do not change once a tree has them. Only a
// tree without an error has notes, and only if it comes from a parse without an old tree or
// from a local reparse.

// place is a moment of the parse. Each byte b has two: 2*b, before the parser reads the
// token there, and 2*b+1, after the reductions that this token causes.
type place uint32

const (
	maxByte   = ^uint32(0)
	lastPlace = ^place(0)

	choiceDepth = 64 // the levels that noteChoice goes down

	// The notes of a parse may take minNoteWork steps, and noteWork more for each byte of the
	// text. A step takes about 4 ns. Without a limit, the notes can take most of the time in a
	// text that has several meanings over a long way, because the parser goes back over it again
	// and again. One of 2,210 files from public projects needs more than this, and none of
	// 26,520 random edits in them does.
	noteWork    = 16
	minNoteWork = 1 << 12
)

func noteLimit(src []byte) int64 { return minNoteWork + noteWork*int64(len(src)) }

func placeAt(b uint32) place { return 2 * place(b) }

// placeSpan is the places from from up to, but without, to.
type placeSpan struct{ from, to place }

// notes has a list of spans for each kind of places. Each list is in order, with other
// places between its spans.
type notes [noteKinds][]placeSpan

const (
	unsurePlaces = iota
	metPlaces    // where versions had met between two children of a node
	extraPlaces  // where the parser may not stop if it has met an extra
	noteKinds
)

var noNotes notes // of a tree without such places

func (n *notes) bytes() int64 {
	if n == nil || n == &noNotes {
		return 0
	}
	return int64(unsafe.Sizeof(*n)) + n.spanBytes()
}

func (n *notes) spanBytes() (b int64) {
	for i := range n {
		b += int64(cap(n[i])) * int64(unsafe.Sizeof(placeSpan{}))
	}
	return b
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
	moved := &notes{}
	for i, spans := range n {
		if len(spans) == 0 {
			continue
		}
		moved[i] = make([]placeSpan, 0, len(spans))
		for _, s := range spans {
			moved[i] = joinSpan(moved[i], placeSpan{e.moveStart(s.from), e.moveEnd(s.to)})
		}
	}
	return moved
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

func hasPlace(spans []placeSpan, x place) bool { return hasSpan(spans, x, x) }

// hasSpan reports whether there is one of the places from from to to, both included.
func hasSpan(spans []placeSpan, from, to place) bool {
	i := spanAfter(spans, from)
	return i < len(spans) && spans[i].from <= to
}

// noteTaker takes the notes of a parse while it runs.
type noteTaker struct {
	on   bool  // this parse takes notes
	now  notes // the notes so far
	left int64 // the steps that it may still take for them (noteCost)

	several bool   // there are several versions
	since   place  // from this place on
	reach   uint32 // the byte up to which the lexer has looked since then

	was  *notes         // of the old tree, or nil
	edit byteEdit       // of the old tree after those notes
	next [noteKinds]int // the spans of was that keepNotes looks at next
	end  place          // where the notes of a local reparse end, in the old text

	made  *notes  // of the new tree
	stack []int32 // scratch for noteMet
}

func (t *noteTaker) bytes() int { return int(t.now.spanBytes()) + cap(t.stack)*4 }

// startNotes begins the notes of a parse that starts at byte at.
func (p *Parser) startNotes(at uint32) {
	t := &p.notes
	t.several, t.end = false, lastPlace
	for i := range t.now {
		if t.now[i] = t.now[i][:0]; t.was != nil {
			t.next[i] = spanAfter(t.was[i], placeAt(at))
		}
	}
}

// noteCost takes n of the steps that the parse may use for its notes. If there are none left,
// it goes on without notes. No local reparse starts from its tree then.
func (p *Parser) noteCost(n int) {
	if p.notes.left -= int64(n); p.notes.left < 0 {
		p.notes.on = false
	}
}

// note adds the places from from up to, but without, to.
func (p *Parser) note(kind int, from, to place) {
	p.notes.now[kind] = p.addSpan(p.notes.now[kind], from, to)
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
	// To go back over 16 spans takes about as long as one step elsewhere.
	p.noteCost(1 + (len(spans)-i)/16)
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

// noteSeveral notes that there are several versions after the reductions that the first token
// of next, at byte at, causes. An empty token has the same byte before and after it.
//
// next can be an old node. Several versions do not take it whole (takesWhole), so none of them
// has read more of it than its first token yet.
func (p *Parser) noteSeveral(at uint32, next Handle) {
	t := &p.notes
	t.several, t.since, t.reach = true, placeAt(at), at
	if next == 0 {
		return
	}
	tok := p.firstLeaf(next)
	if p.totalSize(tok).bytes != 0 {
		t.since++
	}
	p.noteReach(at, tok)
}

// noteVersions is called when the number of versions has become one, or more than one. If it
// is one again, it notes the places since there were several.
func (p *Parser) noteVersions() {
	if t := &p.notes; t.several {
		p.note(unsurePlaces, t.since, placeAt(t.reach))
		t.several = false
		return
	}
	at := maxByte
	for i := range p.heads {
		at = min(at, p.nodes[p.heads[i].node].position.bytes)
	}
	p.noteSeveral(at, 0)
	p.noteReach(p.cacheAt, p.cacheTok)
}

// noWayOn reports whether the tree will have an error: version gets one now, and all others
// have one.
func (p *Parser) noWayOn(version int) bool {
	for i := range p.heads {
		if n := &p.nodes[p.heads[i].node]; i != version && n.errorCost == 0 && n.state != 0 && p.heads[i].status != headPaused {
			return false
		}
	}
	return p.finished == 0
}

// noteReach notes how far the lexer has looked to read the token tok at byte at. The
// version that takes the token can still die.
func (p *Parser) noteReach(at uint32, tok Handle) {
	if tok != 0 {
		p.notes.reach = max(p.notes.reach, min(at+p.totalSize(tok).bytes+p.lookaheadBytes(tok), maxByte/2))
	}
}

// noteWord notes that the parser had read the token at byte at as a keyword and has then
// taken it as a word. The reductions before that are those of the keyword, which the tree
// does not tell.
func (p *Parser) noteWord(at uint32) {
	if p.notes.on {
		p.note(unsurePlaces, placeAt(at)+1, placeAt(at)+2)
	}
}

// wasKeyword reports whether the old tree has that note for the unchanged token at byte at.
func (p *Parser) wasKeyword(at uint32) bool {
	t := &p.notes
	return hasPlace(t.was[unsurePlaces], placeAt(at)+1-t.edit.shift(at >= t.edit.newEnd))
}

// noteMet notes the places between kids where versions had met. The parser has popped kids
// from the stack node n.
func (p *Parser) noteMet(n int32, kids []Handle) {
	t := &p.notes
	if !t.on {
		return
	}
	stack := push(&p.led, t.stack[:0], n)
	for last := len(kids) - 1; last > 0 && len(stack) != 0; last-- {
		if nd := &p.nodes[stack[0]]; len(stack) == 1 && nd.linkCount == 1 && nd.link0Sub == kids[last] {
			stack[0] = nd.link0Node
		} else {
			stack = p.nodesBefore(stack, kids[last])
		}
		for _, n := range stack {
			if nd := &p.nodes[n]; nd.linkCount > 1 {
				x := p.placeAfter(kids[:last], nd.position.bytes)
				p.note(metPlaces, x, x+1)
				break // they are all at the same byte
			}
		}
	}
	t.stack = stack[:0]
}

// nodesBefore returns the nodes from which kid leads to one of stack.
func (p *Parser) nodesBefore(stack []int32, kid Handle) []int32 {
	from := len(stack)
	for _, n := range stack[:from] {
		for i := 0; i < int(p.nodes[n].linkCount); i++ {
			if l := p.nodeLink(n, i); l.sub == kid && !has(stack[from:], l.node) {
				stack = push(&p.led, stack, l.node)
			}
		}
	}
	return stack[:copy(stack, stack[from:])]
}

func has(nodes []int32, n int32) bool {
	for _, m := range nodes {
		if m == n {
			return true
		}
	}
	return false
}

// noteChoice notes the places that have a say in which of two trees of the same text the
// parser prefers. kids and others are their children, from byte at on.
func (p *Parser) noteChoice(kids, others []Handle, at uint32) {
	switch {
	case !p.notes.on || p.dynPrecs(kids) != p.dynPrecs(others):
		return // what changes in both trees adds the same to both sums
	case len(kids) != len(others):
		p.noteCount(kids, others, at)
	default: // the parser goes by the shape of the nodes below
		p.note(unsurePlaces, placeAt(at+p.inCommon(kids, others, false))+1, p.lastDifference(kids, others, at))
	}
}

// noteCount notes the places at which an extra can change by how much the numbers of
// children of two nodes at byte at differ.
func (p *Parser) noteCount(kids, others []Handle, at uint32) {
	if p.t.noExtras {
		return
	}
	if x := p.firstApart(kids, at, others, at); p.notes.on && x != maxByte {
		p.note(extraPlaces, placeAt(x), p.lastDifference(kids, others, at))
	}
}

// noteLinks notes the places at which an extra can change whether the parser takes two trees
// at byte at for equivalent (addLink): it goes by their size and the number of their children.
func (p *Parser) noteLinks(a, b Handle, at uint32) {
	if a != b && a != 0 && b != 0 && p.symbol(a) == p.symbol(b) && p.childCount(a) != 0 && p.childCount(b) != 0 &&
		p.totalSize(a).bytes == p.totalSize(b).bytes {
		p.noteCount(p.children(a), p.children(b), at)
	}
}

// noteOrder notes the places at which an extra can change the order of the versions after a
// reduction that takes its children off the stack in several ways. The parser goes all ways
// at once, one node at a time. With one more extra on it, a way takes longer.
func (p *Parser) noteOrder(ways []stackSlice, end uint32) {
	if !p.notes.on || len(ways) < 2 || p.t.noExtras {
		return
	}
	kids, i := ways[0].subtrees, 1
	for i < len(ways) && p.alike(kids, ways[i].subtrees) {
		i++
	}
	if i == len(ways) {
		return
	}
	first, common := maxByte, end
	at := end - p.totalBytes(kids)
	for i := range ways[1:] {
		others := ways[i+1].subtrees
		first = min(first, p.firstApart(kids, at, others, end-p.totalBytes(others)))
		common = min(common, p.inCommon(kids, others, true))
	}
	if first != maxByte {
		p.note(extraPlaces, placeAt(first), placeAt(end-common)+1)
	}
}

// alike reports whether two lists have equally many nodes, each as long as its counterpart.
func (p *Parser) alike(kids, others []Handle) bool {
	if len(kids) != len(others) {
		return false
	}
	for i, kid := range kids {
		if kid != others[i] && p.totalSize(kid).bytes != p.totalSize(others[i]).bytes {
			return false
		}
	}
	return true
}

// firstApart returns the first byte at which an extra would be a child in one of two lists
// of children, but not in the other, or maxByte. kids start at byte a, and others at byte b.
func (p *Parser) firstApart(kids []Handle, a uint32, others []Handle, b uint32) uint32 {
	if a == b && p.alike(kids, others) {
		return maxByte
	}
	for i := 0; ; i++ {
		switch {
		case i == len(kids) && i == len(others):
			return maxByte
		case i == len(kids) || i == len(others): // one ends where the other goes on
			return min(a, b)
		}
		a, b = a+p.totalSize(kids[i]).bytes, b+p.totalSize(others[i]).bytes
		if a != b {
			return min(a, b)
		}
	}
}

func (p *Parser) totalBytes(kids []Handle) (n uint32) {
	for _, kid := range kids {
		n += p.totalSize(kid).bytes
	}
	return n
}

func (p *Parser) dynPrecs(kids []Handle) (n int32) {
	for _, kid := range kids {
		n += p.dynPrec(kid)
	}
	return n
}

// lastDifference returns the first place after the last difference of two trees.
func (p *Parser) lastDifference(kids, others []Handle, at uint32) place {
	a, b := p.totalBytes(kids), p.totalBytes(others)
	if a != b { // an extra at the end belongs to one of them
		return placeAt(at+max(a, b)) + 1
	}
	return placeAt(at+a-p.inCommon(kids, others, true)) + 1
}

// inCommon returns how many bytes there are in the nodes that two lists of children share at
// their start, or at their end. It goes down where they differ.
func (p *Parser) inCommon(kids, others []Handle, end bool) (n uint32) {
	for range choiceDepth {
		i, last := 0, min(len(kids), len(others))
		var a, b Handle
		for ; i < last; i++ {
			if a, b = kids[i], others[i]; end {
				a, b = kids[len(kids)-1-i], others[len(others)-1-i]
			}
			if a != b {
				break
			}
			n += p.totalSize(a).bytes
		}
		p.noteCost(1 + i)
		if i == last || p.childCount(a) == 0 || p.childCount(b) == 0 {
			break
		}
		kids, others = p.children(a), p.children(b)
	}
	return n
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
	for i := range t.now {
		t.now[i] = keep(t.was[i], t.now[i], &t.next[i])
	}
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

// noted reports whether the old tree has a note of that kind for the place at byte b, before
// the child of the node h at slot. after tells whether it is after the edit.
func (p *Parser) noted(kind int, h Handle, slot, b uint32, after bool) bool {
	spans := p.notes.was[kind]
	x := p.placeAfter(p.children(h)[:slot], b) - p.notes.edit.shift(after)
	return hasPlace(spans, x) || p.isFold(h) && x&1 == 0 && hasPlace(spans, x+1)
}

// takeNotes returns the notes for the new tree. A local reparse has made only those from
// where it started to t.end. The others are still those of the old tree.
//
// There are none if a scanner did not save all of its state. A local reparse does not call it
// for the tokens that it takes, so it would not have that state after them.
func (p *Parser) takeNotes() *notes {
	t := &p.notes
	if !t.on || p.ext.stateLost || p.errorCost(p.finished) != 0 {
		return nil
	}
	if p.local.done && p.finished == p.local.old {
		return t.was
	}
	if t.several {
		t.several = false
		p.note(unsurePlaces, t.since, lastPlace)
	}
	n, some := &notes{}, false
	for i, spans := range t.now {
		switch start := placeAt(p.local.start); {
		case !p.local.done:
			n[i] = mk[placeSpan](&p.led, len(spans))
			copy(n[i], spans)
		case i == metPlaces:
			n[i] = p.splice(t.was[i], spans, start+1)
		default:
			n[i] = p.splice(t.was[i], spans, start)
		}
		some = some || len(n[i]) != 0
	}
	if !some {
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
	for _, s := range spans { // a choice can begin before the place start
		made = p.addSpan(made, s.from, s.to)
	}
	for _, s := range old[j:] {
		if s.from < t.end { // these places are sure, and s goes on after the end
			s.from = t.edit.moveStart(s.from)
		} else {
			s.from += t.edit.shift(true)
		}
		made = p.addSpan(made, s.from, t.edit.moveEnd(s.to))
	}
	return made
}
