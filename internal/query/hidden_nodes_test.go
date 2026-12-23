package query

import (
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

// countingCursor counts the steps that the matching loop asks for.
type countingCursor struct {
	ccoreTreeCursor
	steps int
}

func (tc *countingCursor) Down(v *NodeView, through bool) TreeStep {
	tc.steps++
	return tc.ccoreTreeCursor.Down(v, through)
}

func (tc *countingCursor) Next(v *NodeView, through bool) TreeStep {
	tc.steps++
	return tc.ccoreTreeCursor.Next(v, through)
}

// parseNumberList parses count numbers with the grammar `document: repeat1(number)`. As in
// every grammar, the repetition is a balanced tree of hidden nodes, and here each number has
// another hidden node of its own.
func parseNumberList(t *testing.T, count int) (*Language, *ccore.NodeTables, *ccore.Tree) {
	t.Helper()
	const number, document, repeat = 1, 6, 10
	lang := minimalTestLanguage()
	lang.SymbolCount = repeat + 1
	lang.SymbolNames = append(lang.SymbolNames, "document_repeat1")
	lang.SymbolMetadata = append(lang.SymbolMetadata, SymbolMetadata{})
	meta := make([]ccore.SymbolMeta, len(lang.SymbolMetadata))
	for i, m := range lang.SymbolMetadata {
		meta[i] = ccore.SymbolMeta{Visible: m.Visible, Named: m.Named}
	}
	dense := make([][]uint16, 6)
	for i := range dense {
		dense[i] = make([]uint16, len(lang.SymbolNames))
	}
	dense[1][number], dense[1][document], dense[1][repeat] = 1, 3, 4 // the start
	dense[2][0], dense[2][number] = 2, 2                             // number .
	dense[3][0] = 3                                                  // document .
	dense[4][0], dense[4][number], dense[4][repeat] = 4, 1, 5        // repeat . or repeat . repeat
	dense[5][0], dense[5][number] = 5, 5                             // repeat repeat .
	act := func(a ccore.Action) ccore.ActionEntry {
		return ccore.ActionEntry{Reusable: true, Actions: []ccore.Action{a}}
	}
	tables := &ccore.Tables{
		TokenCount: lang.TokenCount, StateCount: uint32(len(dense)), InitialState: 1, DenseLimit: len(dense), Dense: dense,
		Actions: []ccore.ActionEntry{
			{},
			act(ccore.Action{Type: ccore.ActionShift, State: 2}),
			act(ccore.Action{Type: ccore.ActionReduce, Symbol: repeat, ChildCount: 1}),
			act(ccore.Action{Type: ccore.ActionAccept}),
			act(ccore.Action{Type: ccore.ActionReduce, Symbol: document, ChildCount: 1}),
			act(ccore.Action{Type: ccore.ActionReduce, Symbol: repeat, ChildCount: 2}),
		},
		LexModes: make([]ccore.LexMode, len(dense)),
		Meta:     meta,
		Names:    lang.SymbolNames,
		LexStates: []ccore.LexDFAState{
			{Default: -1, EOF: -1, AcceptEOF: true, Trans: []ccore.LexTrans{{Lo: ' ', Hi: ' ', Next: 0, Skip: true}, {Lo: '0', Hi: '9', Next: 1}}},
			{Default: -1, EOF: -1, AcceptToken: number, Trans: []ccore.LexTrans{{Lo: '0', Hi: '9', Next: 1}}},
		},
	}
	tables.Prepare()
	p, err := ccore.NewParser(ccore.Config{Tables: tables})
	if err != nil {
		t.Fatal(err)
	}
	tree, stop := p.Parse([]byte(strings.TrimSuffix(strings.Repeat("7 ", count), " ")))
	if stop != "" || tree == nil {
		t.Fatalf("the parse stopped: %q", stop)
	}
	return lang, &ccore.NodeTables{SymbolCount: lang.SymbolCount, Base: tables}, tree
}

// TestStepsThroughHiddenNodes: most hidden nodes hold a part of a long list, and no pattern can
// match one. A query must not spend a step on each of them. But it must stop at them where
// that saves the steps below: a range or a start depth leaves most of a list out.
func TestStepsThroughHiddenNodes(t *testing.T) {
	const count = 2000
	lang, nodes, tree := parseNumberList(t, count)
	defer tree.Release()
	reader := ccore.NewNodeReader(tree.Reader(), nodes)
	run := func(source string, set func(*GenericCursor[NodeRef, *countingCursor])) (matches, steps int) {
		t.Helper()
		q, err := Compile(lang, source)
		if err != nil {
			t.Fatal(err)
		}
		tc := &countingCursor{}
		tc.reset(reader, lang, reader.RootNode(tree.Root()))
		cur := NewGenericCursor[NodeRef, *countingCursor]()
		set(cur)
		cur.Exec(q, tc, false)
		for {
			if _, ok := cur.NextMatch(); !ok {
				return matches, tc.steps
			}
			matches++
		}
	}
	const all, first = "(number) @n", "(document . (number) @n)"
	for _, c := range []struct {
		name, query string
		set         func(*GenericCursor[NodeRef, *countingCursor])
		matches     int
		least, most int // steps
	}{
		// One step to each number, one from the last to the root, and one from there.
		{"all", all, func(*GenericCursor[NodeRef, *countingCursor]) {}, count, count + 2, count + 2},
		{"a range", all, func(c *GenericCursor[NodeRef, *countingCursor]) { c.SetByteRange(2000, 2005) }, 3, 3, 100},
		{"a point range", all, func(c *GenericCursor[NodeRef, *countingCursor]) {
			c.SetPointRange(Point{Column: 2000}, Point{Column: 2005})
		}, 3, 3, 100},
		{"a start depth", first, func(c *GenericCursor[NodeRef, *countingCursor]) { c.SetMaxStartDepth(0) }, 1, 1, 100},
		// Each hidden node uses up a part of the budget, as it always did.
		{"a work budget", all, func(c *GenericCursor[NodeRef, *countingCursor]) { c.SetWorkBudget(math.MaxUint64) }, count, 2 * count, 4 * count},
	} {
		if matches, steps := run(c.query, c.set); matches != c.matches || steps < c.least || steps > c.most {
			t.Errorf("%s: %d matches in %d steps, want %d in %d to %d", c.name, matches, steps, c.matches, c.least, c.most)
		}
	}
}

// TestStopsAtOddHiddenNode: an edit without points gives the hidden node over the first three
// numbers an end in row 0 and column 0. To C such a node is in no range, so it does not find
// those numbers: TestQueryEngineParityLimits compares such an edit of a JSON list with C.
func TestStopsAtOddHiddenNode(t *testing.T) {
	lang, nodes, tree := parseNumberList(t, 8)
	defer tree.Release()
	tree.Edit(ccore.Edit{StartByte: 4, OldEndByte: 5, NewEndByte: 6})
	q, err := Compile(lang, "(number) @n")
	if err != nil {
		t.Fatal(err)
	}
	reader := ccore.NewNodeReader(tree.Reader(), nodes)
	cur := NewCursor()
	cur.Exec(q, reader, reader.RootNode(tree.Root()))
	var found []uint32
	for {
		m, ok := cur.NextMatch()
		if !ok {
			break
		}
		found = append(found, m.Captures[0].StartByte)
	}
	if want := []uint32{7, 9, 11, 13, 15}; !slices.Equal(found, want) {
		t.Fatalf("numbers at %v, want %v", found, want)
	}
}
