package query

import (
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
)

// A match of a pattern of one node takes no state (see startKind). With a match limit
// below math.MaxUint32, however high, every match takes one, as in C. So the tests here
// run each query both ways.
const stateForEachMatch = math.MaxUint32 - 1

// oneNodePatterns has patterns of one node, choices between such patterns, and patterns
// that compete with them for a place in the order of matches.
var oneNodePatterns = []string{
	`(number) @a`,
	`(string) @a @b @c`,
	`"," @comma`,
	`(number)`,
	`(document) @root`,
	`(ERROR) @error`,
	`(MISSING) @missing`,
	`(MISSING number) @missing.number`,
	`(_) @named`,
	`_ @any`,
	`(value) @value`,
	`(value/number) @value.number`,
	`(array !key) @no.key`,
	`(pair !key !val) @no.fields`,
	`key: (_) @key`,
	`[(number) (string)] @choice`,
	`[(number) @one "," (string) @two]`,
	`[(array) @choice.array (pair)]`,
	`[(number) (_)] @choice.wildcard`,
	`[(number) @x (number) @y]`,
	`[(number) @same (number) @same]`,
	`[(string) (string)]`,
	`[(number) @short (array (number) @long)]`,
	`[(array) @short (array (string) @long)]`,
	`[(array (number) @long) (string) @short]`,
	`(array (number) @child)`,
	`(array (number) @first . (string)? @second)`,
	`(array (_)* @many)`,
	`(pair key: (_) @k val: (_) @v) @pair`,
	`(document (_) @child) @parent`,
	`((number) @x . (number) @y)`,
	`((number)+ @run)`,
	`((number) @x "," @y)`,
}

// randomTree makes a tree of at most depth levels below its root, and sets the bytes of
// each node. Its symbols are those of minimalTestLanguage.
func randomTree(rng *rand.Rand, depth int, id *int, at *uint32) *synthNode {
	n := &synthNode{id: *id, sym: uint16(1 + rng.IntN(5)), field: uint16(max(0, rng.IntN(5)-2)), startByte: *at}
	*id++
	children := 0
	if depth > 0 && rng.IntN(3) != 0 {
		n.sym = uint16(6 + rng.IntN(3))
		children = rng.IntN(5)
		if rng.IntN(12) == 0 {
			n.sym = symError
		}
	}
	for range children {
		n.children = append(n.children, randomTree(rng, depth-1, id, at))
	}
	n.missing = len(n.children) == 0 && rng.IntN(12) == 0
	if len(n.children) == 0 && !n.missing {
		*at += uint32(rng.IntN(3))
	}
	n.named = n.sym != 3 && n.sym != 4 && n.sym != 5
	if n.sym == 1 || n.sym == 2 || n.sym == 7 {
		n.supertypes = []uint16{9}
	}
	n.endByte = *at
	return n
}

// queryRun is how a test reads the matches of a cursor.
type queryRun struct {
	setup  func(*GenericCursor[*synthNode, *synthCursor])
	next   func(step int) bool // whether to call NextCapture and not NextMatch
	remove func(step int) bool // whether to call RemoveMatch for the match just read
	drop   func(step int) bool // whether to call RemoveStartedMatches first
	limit  func(step int) bool // whether to set the limit stateForEachMatch first
}

func (r queryRun) matches(t *testing.T, q *Query, root *synthNode, limit uint32) (out []string, stateless int) {
	t.Helper()
	cur := NewGenericCursor[*synthNode, *synthCursor]()
	cur.SetMatchLimit(limit)
	if r.setup != nil {
		r.setup(cur)
	}
	cur.Exec(q, newSynthCursor(minimalTestLanguage(), root), false)
	for step := 0; ; step++ {
		if step > 100_000 {
			t.Fatal("the cursor does not stop")
		}
		if r.drop != nil && r.drop(step) {
			cur.RemoveStartedMatches()
		}
		if r.limit != nil && r.limit(step) {
			cur.SetMatchLimit(stateForEachMatch)
		}
		var m GenericMatch[*synthNode]
		var ok bool
		var b strings.Builder
		if r.next != nil && r.next(step) {
			var index uint32
			if m, index, ok = cur.NextCapture(); ok {
				fmt.Fprintf(&b, "capture %d of ", index)
			}
		} else {
			m, ok = cur.NextMatch()
		}
		if !ok {
			break
		}
		fmt.Fprintf(&b, "match %d pattern %d:", m.ID, m.PatternIndex)
		for _, c := range m.Captures {
			fmt.Fprintf(&b, " %s=%d[%d:%d]", q.CaptureNameForID(uint32(c.Index)), c.Node.id, c.StartByte, c.EndByte)
		}
		out = append(out, b.String())
		if len(m.Captures) != 0 && m.StateSerial == 0 {
			stateless++
		}
		if r.remove != nil && r.remove(step) {
			cur.RemoveMatch(m.ID)
		}
	}
	if cur.DidExceedMatchLimit() {
		t.Fatal("the cursor exceeded its match limit")
	}
	return out, stateless
}

// TestOneNodeMatchesWithoutState checks that a match without a state comes at the same
// place, with the same id and captures, as a match with one.
func TestOneNodeMatchesWithoutState(t *testing.T) {
	lang := minimalTestLanguage()
	odd := func(step int) bool { return step%2 == 1 }
	third := func(step int) bool { return step%3 == 2 }
	always := func(int) bool { return true }
	runs := map[string]queryRun{
		"NextMatch":             {},
		"NextCapture":           {next: always},
		"both":                  {next: odd},
		"both, removing":        {next: third, remove: odd},
		"NextMatch, removing":   {remove: odd},
		"NextCapture, removing": {next: always, remove: third},
	}
	setups := map[string]func(*GenericCursor[*synthNode, *synthCursor]){
		"":                         nil,
		" of a byte range":         func(c *GenericCursor[*synthNode, *synthCursor]) { c.SetByteRange(2, 5) },
		" of a containing range":   func(c *GenericCursor[*synthNode, *synthCursor]) { c.SetContainingByteRange(1, 6) },
		" that start at the root":  func(c *GenericCursor[*synthNode, *synthCursor]) { c.SetMaxStartDepth(0) },
		" that start below by two": func(c *GenericCursor[*synthNode, *synthCursor]) { c.SetMaxStartDepth(2) },
	}
	stateless := make(map[string]int)
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range 1500 {
		var patterns []string
		for _, p := range rng.Perm(len(oneNodePatterns))[:1+rng.IntN(8)] {
			patterns = append(patterns, oneNodePatterns[p])
		}
		source := strings.Join(patterns, "\n")
		q, err := Compile(lang, source)
		if err != nil {
			t.Fatalf("%s: %v", source, err)
		}
		if i%5 == 4 {
			q.DisablePattern(uint32(rng.IntN(len(patterns))))
		}
		id, at := 0, uint32(0)
		root := randomTree(rng, 4, &id, &at)
		for setup, set := range setups {
			for name, run := range runs {
				run.setup = set
				want, none := run.matches(t, q, root, stateForEachMatch)
				if none != 0 {
					t.Fatalf("%d matches have no state under a match limit", none)
				}
				got, n := run.matches(t, q, root, math.MaxUint32)
				stateless[name] += n
				if g, w := strings.Join(got, "\n"), strings.Join(want, "\n"); g != w {
					t.Fatalf("tree %d, %s%s:\n%s\n\nwithout states:\n%s\n\nwith states:\n%s", i, name, setup, source, g, w)
				}
			}
		}
	}
	for name := range runs {
		if (stateless[name] == 0) != (name == "NextCapture" || name == "NextCapture, removing") {
			t.Errorf("%s: %d matches had no state; NextCapture always needs one, and NextMatch does not", name, stateless[name])
		}
	}
	t.Log("matches without a state:", stateless)
}

// TestStartKinds checks which patterns need a state.
func TestStartKinds(t *testing.T) {
	lang := minimalTestLanguage()
	for _, tc := range []struct {
		source string
		want   []startKind // for each entry of the pattern map
	}{
		{`(number) @a`, []startKind{matchSymbol}},
		{`(number)`, []startKind{matchSymbol}},
		{`"," @a @b`, []startKind{matchSymbol}},
		{`(_) @a`, []startKind{matchNode}},
		{`_ @a`, []startKind{matchNode}},
		{`(value) @a`, []startKind{matchNode}},
		{`(value/number) @a`, []startKind{matchNode}},
		{`(MISSING number) @a`, []startKind{matchNode}},
		{`(array !key) @a`, []startKind{matchNode}},
		{`key: (number) @a`, []startKind{matchNode}},
		{`[(number) (string)] @a`, []startKind{matchSymbol, matchSymbol}},
		{`[(number) @a ","]`, []startKind{matchSymbol, matchSymbol}},
		// Two entries accept one node, so the states have to be compared.
		{`[(number) @a (number) @b]`, []startKind{startState, startState}},
		{`[(number) (_)] @a`, []startKind{startState, startState}},
		// One arm goes on, and can hold back a match of the other.
		{`[(number) @a (array (string) @b)]`, []startKind{startState, startState}},
		{`(array (number)) @a`, []startKind{startState}},
		{`(number)+ @a`, []startKind{startState}},
		{`((number) (string)) @a`, []startKind{startState}},
	} {
		q, err := Compile(lang, tc.source)
		if err != nil {
			t.Fatalf("%s: %v", tc.source, err)
		}
		var got []startKind
		for _, entry := range q.patternMap {
			got = append(got, entry.start)
		}
		if fmt.Sprint(got) != fmt.Sprint(tc.want) {
			t.Errorf("%s: starts %v, want %v", tc.source, got, tc.want)
		}
	}
}

// TestSetMatchLimitKeepsReturnedCaptures checks that a new limit leaves the captures of
// the match that a caller has just read alone, and does not drop the next one.
func TestSetMatchLimitKeepsReturnedCaptures(t *testing.T) {
	lang := minimalTestLanguage()
	q, err := Compile(lang, "(number) @a\n(_) @b")
	if err != nil {
		t.Fatal(err)
	}
	cur := NewGenericCursor[*synthNode, *synthCursor]()
	cur.Exec(q, newSynthCursor(lang, &synthNode{sym: 1, named: true, endByte: 1}), false)
	first, ok := cur.NextMatch()
	cur.SetMatchLimit(1)
	if !ok || len(first.Captures) != 1 || first.Captures[0].Index != 0 {
		t.Fatalf("after SetMatchLimit the first match is %+v, %v", first, ok)
	}
	if second, ok := cur.NextMatch(); !ok || second.PatternIndex != 1 || len(second.Captures) != 1 || second.Captures[0].Index != 1 {
		t.Fatalf("the second match is %+v, %v", second, ok)
	}
	if m, ok := cur.NextMatch(); ok || cur.DidExceedMatchLimit() {
		t.Fatalf("a third match %+v, or the limit was exceeded", m)
	}
}

// TestOneNodeMatchesCountAsWork checks that patterns of one node use up the work budget.
func TestOneNodeMatchesCountAsWork(t *testing.T) {
	lang := minimalTestLanguage()
	q, err := Compile(lang, "(number) @a\n(_) @b")
	if err != nil {
		t.Fatal(err)
	}
	root := &synthNode{sym: 6, named: true, endByte: 1}
	for i := range 100 {
		root.children = append(root.children, &synthNode{id: i + 1, sym: 1, named: true, startByte: 0, endByte: 1})
	}
	count := func(budget uint64) (n int) {
		cur := NewGenericCursor[*synthNode, *synthCursor]()
		cur.SetWorkBudget(budget)
		cur.Exec(q, newSynthCursor(lang, root), false)
		for {
			if _, ok := cur.NextMatch(); !ok {
				return n
			}
			n++
		}
	}
	if n := count(0); n != 201 { // no limit
		t.Fatalf("%d matches, want 201", n)
	}
	if n := count(50); n == 0 || n > 50 {
		t.Fatalf("%d matches in a budget of 50", n)
	}
}
