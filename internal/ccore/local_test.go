package ccore

import (
	"fmt"
	"math/bits"
	"math/rand"
	"slices"
	"strings"
	"testing"
)

// The notes and the lists of a local reparse, held against plain models. What a local
// reparse answers is tested with whole grammars in internal/engine/local_reparse_test.go.

// places is a list of spans written out: one entry for each place of a text.
type places []bool

func (m places) set(from, to place) {
	for x := from; x < to && int(x) < len(m); x++ {
		m[x] = true
	}
}

func (m places) any(from, to place) bool {
	for x := from; x < to && int(x) < len(m); x++ {
		if m[x] {
			return true
		}
	}
	return false
}

// placesOf writes spans out and checks that they are in order with a gap between them.
func placesOf(t *testing.T, what string, spans []placeSpan, n int) places {
	t.Helper()
	m := make(places, n)
	for i, s := range spans {
		if s.from >= s.to || i > 0 && s.from <= spans[i-1].to {
			t.Fatalf("%s: span %d of %v is empty or meets the one before", what, i, spans)
		}
		m.set(s.from, s.to)
	}
	return m
}

// someSpans makes a random list for a text of n places. The last span can go on for ever.
func someSpans(t *testing.T, rng *rand.Rand, p *Parser, n int) ([]placeSpan, places) {
	t.Helper()
	var spans []placeSpan
	want := make(places, n)
	for i := rng.Intn(6); i > 0; i-- {
		from := place(rng.Intn(n))
		to := from + place(rng.Intn(6))
		if to = min(to, place(n)); rng.Intn(20) == 0 {
			to = lastPlace
		}
		spans = p.addSpan(spans, from, to)
		want.set(from, to)
	}
	if got := placesOf(t, "addSpan", spans, n); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("addSpan made %v, want the places %v", spans, want)
	}
	return spans, want
}

// A note costs more if it lies far behind the last ones (minNoteWork).
func TestNoteStepsGrowWithTheWayBack(t *testing.T) {
	p := &Parser{}
	var spans []placeSpan
	for i := place(0); i < 1600; i++ {
		before := p.notes.left
		if spans = p.addSpan(spans, 4*i, 4*i+1); before-p.notes.left != 1 {
			t.Fatalf("a note at the end took %d steps, want 1", before-p.notes.left)
		}
	}
	before := p.notes.left
	if p.addSpan(spans, 0, 1); before-p.notes.left != 101 {
		t.Errorf("a note 1600 spans back took %d steps, want 101", before-p.notes.left)
	}
}

func TestNotesFollowAnEdit(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	p := &Parser{}
	for round := 0; round < 20000; round++ {
		size := 1 + rng.Intn(15)
		spans, old := someSpans(t, rng, p, 2*size+2)
		e := byteEdit{start: uint32(rng.Intn(size + 1))}
		e.oldEnd = e.start + uint32(rng.Intn(size+1-int(e.start)))
		e.newEnd = e.start + uint32(rng.Intn(5))
		after := int(e.newEnd) - int(e.oldEnd)
		moved := (&notes{unsurePlaces: spans}).edited(&e)[unsurePlaces]
		got := placesOf(t, "edited", moved, 2*(size+after)+2)
		changed := old.any(placeAt(e.start), placeAt(e.oldEnd))
		for x := range got {
			b, start := uint32(x/2), placeAt(e.start)
			least := place(x) <= start && old[x] || b >= e.newEnd && old[x-2*after]
			if place(x) > start && b < e.newEnd {
				least = changed
			}
			most := least || b >= e.start && b <= e.newEnd
			if least && !got[x] || got[x] && !most {
				t.Fatalf("round %d: %v after the edit %v is %v: place %d is unsure: %v", round, spans, e, moved, x, got[x])
			}
		}
	}
}

func TestNotesOfAKeptNode(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	p := &Parser{}
	for round := 0; round < 20000; round++ {
		size := 2 + rng.Intn(15)
		spans, old := someSpans(t, rng, p, 2*size+2)
		e := byteEdit{start: uint32(rng.Intn(size + 1))}
		e.oldEnd = e.start + uint32(rng.Intn(size+1-int(e.start)))
		e.newEnd = e.start + uint32(rng.Intn(5))
		p.notes = noteTaker{was: &notes{unsurePlaces: spans}, edit: e}
		n := 2*(size+int(e.newEnd)-int(e.oldEnd)) + 2
		least := make(places, n)
		// The parser takes some nodes in the order of the text, none of them changed.
		for at := uint32(0); int(at) < size; {
			end := at + uint32(1+rng.Intn(size-int(at)))
			if rng.Intn(3) != 0 && (end <= e.start || at >= e.oldEnd) {
				shift := place(0)
				if end > e.start {
					shift = e.shift(true)
				}
				p.keepNotes(at+uint32(shift)/2, end+uint32(shift)/2)
				for x := placeAt(at) + 1; x < placeAt(end)+2; x++ {
					if old[x] && x != placeAt(e.start)+1 { // the parser reads another token there
						least[x+shift] = true
					}
				}
			}
			at = end
		}
		got := placesOf(t, "keepNotes", p.notes.now[unsurePlaces], n)
		for x := range got {
			if least[x] && !got[x] {
				t.Fatalf("round %d: %v with the edit %v: the new notes %v lack the place %d", round, spans, e, p.notes.now[unsurePlaces], x)
			}
		}
	}
}

func TestNotesOfALocalReparse(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	p := &Parser{}
	for round, done := 0, 0; done < 20000; round++ {
		size := 3 + rng.Intn(15)
		spans, old := someSpans(t, rng, p, 2*size+2)
		e := byteEdit{start: uint32(rng.Intn(size + 1))}
		e.oldEnd = e.start + uint32(rng.Intn(size+1-int(e.start)))
		e.newEnd = e.start + uint32(rng.Intn(5))
		// The parser started and stopped before and after the change. The spans of sure
		// places can go on there.
		start := place(rng.Intn(int(placeAt(e.start)) + 1))
		end := placeAt(e.oldEnd) + place(rng.Intn(2*size+2-int(placeAt(e.oldEnd))))
		across := old[start] || old[end]
		if across && done%2 == 0 || end < start {
			continue
		}
		done++
		shift := e.shift(true)
		n := 2*(size+int(e.newEnd)-int(e.oldEnd)) + 2
		want := make(places, n)
		copy(want[:start], old)
		var made []placeSpan
		for i := rng.Intn(3); i > 0; i-- {
			from := start + place(rng.Intn(int(end+shift-start)+1))
			to := min(from+place(rng.Intn(5)), end+shift)
			made = p.addSpan(made, from, to)
			want.set(from, max(from, to))
		}
		for x := end; int(x) < len(old); x++ {
			want[x+shift] = old[x]
		}
		p.notes = noteTaker{edit: e, end: end}
		joined := p.splice(spans, made, start)
		got := placesOf(t, "splice", joined, n)
		for x := start; across && x < max(end+shift, placeAt(e.newEnd)+2); x++ {
			got[x] = got[x] && want[x] // it can have more in the new text
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("round %d: %v with the edit %v, new notes %v from place %d to %d of the old text: %v, want the places %v", round, spans, e, made, start, end, joined, want)
		}
	}
}

// listParser returns a parser with a new store and the symbol of a list.
func listParser(t *testing.T) (p *Parser, list Symbol) {
	t.Helper()
	tb := linTables(t)
	p = linBuild(t, tb, nil)
	for i, name := range tb.Names {
		if name == "array_repeat1" {
			return p, Symbol(i)
		}
	}
	t.Fatal("the tables have no array_repeat1")
	return nil, 0
}

// checkList checks the balance of a list, and returns its parts and extras by their sizes.
func checkList(t *testing.T, p *Parser, sym Symbol, h Handle) (order []uint32) {
	t.Helper()
	var walk func(h Handle) uint32
	walk = func(h Handle) uint32 {
		if p.childCount(h) == 0 {
			order = append(order, p.size(h).bytes)
			return 0
		}
		l, extras, r := p.foldParts(h, h)
		a := walk(l)
		for _, e := range extras {
			order = append(order, p.size(e).bytes)
		}
		b := walk(r)
		if a > b+1 || b > a+1 {
			t.Fatalf("a list joins parts of the heights %d and %d", a, b)
		}
		if got := p.height(sym, h); got != 1+max(a, b) {
			t.Fatalf("a list of the height %d says %d", 1+max(a, b), got)
		}
		return 1 + max(a, b)
	}
	walk(h)
	return order
}

func TestJoinKeepsListsInOrderAndBalanced(t *testing.T) {
	p, sym := listParser(t)
	rng := rand.New(rand.NewSource(4))
	like := p.newNode(sym, []Handle{p.newLeaf(3, Length{}, Length{bytes: 1, col: 1}, 1, 2, false, false, false)}, 0)
	next := uint32(0)
	leaf := func() Handle { // each has a size of its own
		next++
		return p.newLeaf(3, Length{}, Length{bytes: next, col: next}, 1, 2, false, false, false)
	}
	var some func(n int) (Handle, []uint32)
	some = func(n int) (Handle, []uint32) {
		if n == 1 {
			h := leaf()
			return h, []uint32{next}
		}
		k := 1 + rng.Intn(n-1)
		if rng.Intn(3) == 0 {
			k = 1 // very different heights
		}
		l, a := some(k)
		var extras []Handle
		for i := rng.Intn(3); i > 0; i-- {
			extras = append(extras, p.setExtra(leaf(), true))
			a = append(a, next)
		}
		r, b := some(n - k)
		return p.join(like, l, extras, r), append(a, b...)
	}
	for round := 0; round < 300; round++ {
		h, want := some(2 + rng.Intn(200))
		if got := checkList(t, p, sym, h); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("round %d: the list has the parts %v, want %v", round, got, want)
		}
	}
}

// TestRelistBalancesNewParts hangs new parts on an old list as the parser does, one by one.
func TestRelistBalancesNewParts(t *testing.T) {
	p, sym := listParser(t)
	leaf := func() Handle {
		return p.newLeaf(3, Length{}, Length{bytes: 1, col: 1}, 1, 2, false, false, false)
	}
	for _, old := range []int{1, 2, 7, 1000} {
		for _, added := range []int{1, 2, 3, 50, 1000} {
			p.local.start = uint32(old) // the parser started after the old list
			like := p.newNode(sym, []Handle{leaf()}, 0)
			parts := make([]listPart, old)
			for i := range parts {
				parts[i].h = leaf()
			}
			h := p.joinAll(like, parts)
			for i := 0; i < added; i++ {
				var f *rec
				h, f = p.newNodeRec(sym, []Handle{h, leaf()}, 0)
				p.setHeight(f, p.children(h)[0], p.children(h)[1])
			}
			got := p.relist(h, 0)
			if n := len(checkList(t, p, sym, got)); n != old+added {
				t.Fatalf("%d old and %d new parts: the list has %d", old, added, n)
			}
		}
	}
}

// TestLocalReparseOfALongList changes a long list many times. The work of a reparse and the
// depth of the list must not grow with the number of changes, and the root must keep the
// right precedence.
func TestLocalReparseOfALongList(t *testing.T) {
	const items, changes = 5000, 3000
	tables := linTables(t)
	object := Symbol(slices.Index(tables.Names, "object"))
	for _, entry := range tables.Actions {
		for i := range entry.Actions {
			if a := &entry.Actions[i]; a.Type == ActionReduce && a.Symbol == object {
				a.DynamicPrecedence = 3
			}
		}
	}
	p, err := NewParser(Config{Tables: tables})
	if err != nil {
		t.Fatal(err)
	}
	p.SetLocal(true)
	parse := func(src string, old *Tree) *Tree {
		t.Helper()
		tree, stop := p.ParseWith([]byte(src), old)
		if tree == nil || stop != "" {
			t.Fatalf("the parse stopped: %q", stop)
		}
		return tree
	}
	src := "[" + strings.Repeat("10,", items-1) + "10]"
	tree := parse(src, nil)
	rng := rand.New(rand.NewSource(5))
	most := 0
	for i := 0; i < changes; i++ {
		// at is the start of an item. A third of the changes are at one place, and every other
		// 500 changes are at the end of the list, as if somebody typed there.
		at := rng.Intn(len(src) - 200)
		if i%3 == 0 {
			at = len(src) / 2
		}
		at += strings.IndexByte(src[at:], ',') + 1
		end := at + strings.IndexAny(src[at:], ",]")
		start, oldEnd, text := at, at, "7,"
		kind := rng.Intn(5)
		if i/500%2 == 1 {
			end, kind = len(src)-1, 3
		}
		switch kind {
		case 0:
			start, oldEnd, text = at, end, `{"a":1}`
		case 1:
			start, oldEnd, text = at-1, end, "" // an item goes
		case 2:
			text = strings.Repeat("8,", 40)
		case 3:
			start, oldEnd, text = end, end, ",5"
		}
		next := src[:start] + text + src[oldEnd:]
		tree.Edit(Edit{StartByte: uint32(start), OldEndByte: uint32(oldEnd), NewEndByte: uint32(start + len(text)),
			StartCol: uint32(start), OldEndCol: uint32(oldEnd), NewEndCol: uint32(start + len(text))})
		got := parse(next, tree)
		if done, why := p.LocalReparse(); !done {
			t.Fatalf("change %d: no local reparse: %s", i, why)
		}
		most = max(most, p.Operations())
		if got, want := got.rd.dynPrec(got.Root()), int32(3*strings.Count(next, "{")); got != want {
			t.Fatalf("change %d: the root has the precedence %d, want %d", i, got, want)
		}
		tree.Release()
		tree, src = got, next
		if i%500 == 499 {
			fresh := parse(src, nil)
			if p.Digest(tree) != p.Digest(fresh) {
				t.Fatalf("change %d: the tree is not that of a fresh parse", i)
			}
			fresh.Release()
			depth := listDepth(p, tree)
			if least, most := uint32(bits.Len(items)-1), uint32(2*bits.Len(uint(len(src)))); depth < least || depth > most {
				t.Fatalf("change %d: the list is %d nodes deep, want %d to %d", i, depth, least, most)
			}
		}
	}
	// 40 new items take three steps each: the number, the comma, and what they become.
	if most > 200 {
		t.Errorf("a change took %d parser steps", most)
	}
	tree.Release()
}

// TestLocalReparseOfANewList puts a list into another one. The new list has no old parts, so
// it is a chain when the parser stops, and has to be balanced as after a fresh parse.
func TestLocalReparseOfANewList(t *testing.T) {
	const items = 100
	p, err := NewParser(Config{Tables: linTables(t)})
	if err != nil {
		t.Fatal(err)
	}
	p.SetLocal(true)
	old, _ := p.ParseWith([]byte("[1,2,3]"), nil)
	list := "[" + strings.Repeat("9,", items-1) + "9],"
	end := uint32(3 + len(list))
	old.Edit(Edit{StartByte: 3, OldEndByte: 3, NewEndByte: end, StartCol: 3, OldEndCol: 3, NewEndCol: end})
	tree, stop := p.ParseWith([]byte("[1,"+list+"2,3]"), old)
	if done, why := p.LocalReparse(); !done {
		t.Fatalf("no local reparse: %s %s", why, stop)
	}
	if depth, most := listDepth(p, tree), uint32(2*bits.Len(items)); depth > most {
		t.Errorf("the list is %d nodes deep, want at most %d", depth, most)
	}
	old.Release()
	tree.Release()
}

// TestReparseChargesTheNotesOfTheOldTree: a request holds the old tree, and so its notes. They
// count for its budget, also when included ranges rule a local reparse out. A request that is
// refused for them leaves the old tree as it was.
func TestReparseChargesTheNotesOfTheOldTree(t *testing.T) {
	tables := linTables(t)
	parser := func() *Parser {
		p, err := NewParser(Config{Tables: tables})
		if err != nil {
			t.Fatal(err)
		}
		p.SetLocal(true)
		return p
	}
	src := []byte("[1,2,3]")
	p := parser()
	old, stop := p.Parse(src)
	if old == nil || stop != "" {
		t.Fatalf("parse: %q", stop)
	}
	defer old.Release()
	want := p.Digest(old)
	old.c.notes = &notes{metPlaces: make([]placeSpan, LedgerGranularity/4)}
	size := old.c.notes.bytes()
	all := []Range{{EndByte: uint32(len(src)), EndCol: uint32(len(src))}}
	for _, ranges := range [][]Range{nil, all} {
		for _, enough := range []bool{false, true} {
			q := parser()
			most := int64(0)
			q.Ledger().SetPoll(func(total int64, _ bool) bool {
				most = max(most, total-q.Ledger().Base)
				return enough || most < size
			})
			tree, stop := q.ParseWithIncluded(src, old, ranges)
			if most < size {
				t.Errorf("%d ranges: the request counted %d bytes, and the notes have %d", len(ranges), most, size)
			}
			if !enough {
				if tree != nil || stop != stopProgress || !q.LeaseFree() {
					t.Errorf("%d ranges: a refused request returned the tree %v with %q", len(ranges), tree, stop)
				}
				continue
			}
			if tree == nil || stop != "" || q.Digest(tree) != want {
				t.Fatalf("%d ranges: the reparse returned the tree %v with %q", len(ranges), tree, stop)
			}
			tree.Release()
		}
	}
}

// TestLocalReparseCountsItsOwnWork: the first parse balances a long list, and a reparse of one
// token has nothing of that in its counters.
func TestLocalReparseCountsItsOwnWork(t *testing.T) {
	p, err := NewParser(Config{Tables: linTables(t)})
	if err != nil {
		t.Fatal(err)
	}
	p.SetLocal(true)
	src := []byte("[" + strings.Repeat("11,", 400) + "11]")
	for _, tc := range []struct {
		name          string
		at            uint32
		tokens, steps int
	}{
		{"the parser runs, for the lexer had looked at this byte after the bracket", 1, 3, 3},
		{"the new token replaces the old one", 2, 1, 0},
	} {
		old, _ := p.Parse(src)
		if s := p.Stats(); s.Compressions == 0 || s.Shifts < 100 || s.Reductions < 100 {
			t.Fatalf("the first parse did too little for this test: %+v", s)
		}
		next := slices.Clone(src)
		next[tc.at] = '9'
		old.Edit(Edit{StartByte: tc.at, OldEndByte: tc.at + 1, NewEndByte: tc.at + 1, StartCol: tc.at, OldEndCol: tc.at + 1, NewEndCol: tc.at + 1})
		tree, stop := p.ParseWith(next, old)
		if done, why := p.LocalReparse(); !done {
			t.Fatalf("%s: no local reparse: %s %s", tc.name, why, stop)
		}
		if s := p.Stats(); s.Compressions != 0 || s.Shifts+s.Reductions != tc.steps || s.Tokens != tc.tokens || s.LexerCalls != tc.tokens {
			t.Errorf("%s: counted %+v, want %d tokens and %d shifts and reductions", tc.name, s, tc.tokens, tc.steps)
		}
		tree.Release()
		old.Release()
	}
}

// TestRefusedLocalReparse lets the parser ask at every step whether it can go on, and says no
// once: at the first step, at the second, and so on. The request ends there, the old tree stays
// as it was, and the next reparse of it is local.
func TestRefusedLocalReparse(t *testing.T) {
	tables := linTables(t)
	src := "[" + strings.Repeat("10,", 400) + "10]"
	const at, text = 601, "[7,8],"
	next := []byte(src[:at] + text + src[at:])
	p, err := NewParser(Config{Tables: tables})
	if err != nil {
		t.Fatal(err)
	}
	p.SetLocal(true)
	old, stop := p.Parse([]byte(src))
	if old == nil || stop != "" {
		t.Fatalf("parse: %q", stop)
	}
	defer old.Release()
	fresh, _ := p.Parse(next)
	defer fresh.Release()
	end := uint32(at + len(text))
	old.Edit(Edit{StartByte: at, OldEndByte: at, NewEndByte: end, StartCol: at, OldEndCol: at, NewEndCol: end})
	root := old.Root()
	inside := 0
	for allowed := 0; ; allowed++ {
		asked := 0
		p.Ledger().SetPoll(func(int64, bool) bool {
			asked++
			p.opCount = operationsPerCheck - 1 // ask again at the next step
			return asked != allowed+1
		})
		tree, stop := p.ParseWith(next, old)
		p.Ledger().SetPoll(nil)
		done, why := p.LocalReparse()
		if why == "stopped" {
			inside++
		}
		if asked <= allowed {
			if tree == nil || stop != "" || !done || p.Digest(tree) != p.Digest(fresh) {
				t.Fatalf("after %d questions: tree %v, stop %q, local %t %q", asked, tree, stop, done, why)
			}
			tree.Release()
			break
		}
		if tree != nil || stop != stopProgress || !p.LeaseFree() || old.Root() != root || old.StoreFailure() != "" {
			t.Fatalf("refused at question %d: tree %v, stop %q, failure %q", asked, tree, stop, old.StoreFailure())
		}
	}
	if inside < 5 {
		t.Errorf("only %d refusals were in the local reparse", inside)
	}
}

// listDepth returns the depth of the deepest list in a tree.
func listDepth(p *Parser, tree *Tree) (depth uint32) {
	s := &tree.rd
	var walk func(h Handle, d uint32)
	walk = func(h Handle, d uint32) {
		depth = max(depth, d)
		if s.childCount(h) == 0 {
			return
		}
		for _, kid := range s.children(h) {
			if s.symbol(kid) == s.symbol(h) && s.childCount(kid) != 0 {
				walk(kid, d+1)
			} else {
				walk(kid, 0)
			}
		}
	}
	walk(tree.Root(), 0)
	return depth
}

// TestNotesAtTheEndOfTheLongestText: the lexer looks one byte beyond the end of the text, and
// that byte has no place.
func TestNotesAtTheEndOfTheLongestText(t *testing.T) {
	const size, last = 1<<31 - 1, 1<<31 - 10
	p := nodeTestParser(t, make([]SymbolMeta, 16), nil)
	p.notes = noteTaker{on: true, left: 100}
	p.noteSeveral(last, p.newLeaf(1, Length{}, Length{bytes: size - last}, 1, 0, false, false, false))
	if p.notes.reach != size {
		t.Fatalf("the lexer has looked up to byte %d, want %d", p.notes.reach, size)
	}
	p.noteVersions()
	spans := p.notes.now[unsurePlaces]
	if len(spans) != 1 || spans[0] != (placeSpan{placeAt(last) + 1, placeAt(size)}) || p.notes.several {
		t.Fatalf("%v (several versions: %t), want [{%d %d}]", spans, p.notes.several, placeAt(last)+1, placeAt(size))
	}
}
