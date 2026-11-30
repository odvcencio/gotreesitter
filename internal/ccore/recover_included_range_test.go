package ccore

import (
	"strings"
	"testing"
)

func missingRangeTestTables() *Tables {
	// Grammar:
	//   root  -> opt_a 'b'
	//   opt_a -> 'a'
	// Symbols: 0=end, 1='a', 2='b', 3=root, 4=opt_a.
	// States:
	//   0: error
	//   1: start: 'a'->shift 2, opt_a->goto 3, root->goto 4
	//   2: 'b'->reduce opt_a (1 child)
	//   3: 'b'->shift 5
	//   4: end->accept
	//   5: end->reduce root (2 children)
	actions := []ActionEntry{
		{}, // 0: empty
		{Actions: []Action{{Type: ActionShift, State: 2}}},                               // 1: shift 'a' -> 2
		{Actions: []Action{{Type: ActionReduce, Symbol: 4, ChildCount: 1}}},              // 2: reduce opt_a
		{Actions: []Action{{Type: ActionShift, State: 5}}},                               // 3: shift 'b' -> 5
		{Actions: []Action{{Type: ActionAccept}}},                                        // 4: accept
		{Actions: []Action{{Type: ActionReduce, Symbol: 3, ChildCount: 2}}},              // 5: reduce root
		{Actions: []Action{{Type: ActionRecover}}},                                       // 6: recover
	}
	dense := [][]uint16{
		{6, 6, 6, 0, 0}, // state 0 (error)
		{0, 1, 0, 4, 3}, // state 1 (start): 'a'->shift 2, root->goto 4, opt_a->goto 3
		{0, 0, 2, 0, 0}, // state 2: 'b'->reduce opt_a
		{0, 0, 3, 0, 0}, // state 3: 'b'->shift 5
		{4, 0, 0, 0, 0}, // state 4: end->accept
		{5, 0, 0, 0, 0}, // state 5: end->reduce root
	}
	lexStates := []LexDFAState{
		{
			Default: -1, EOF: -1,
			Trans: []LexTrans{
				{Lo: ' ', Hi: ' ', Next: 0, Skip: true},
				{Lo: '\n', Hi: '\n', Next: 0, Skip: true},
				{Lo: 'a', Hi: 'a', Next: 1},
				{Lo: 'b', Hi: 'b', Next: 2},
			},
			AcceptEOF: true,
		},
		{Default: -1, EOF: -1, AcceptToken: 1},
		{Default: -1, EOF: -1, AcceptToken: 2, Trans: []LexTrans{{Lo: 'b', Hi: 'b', Next: 2}}},
	}
	t := &Tables{
		TokenCount:   3,
		StateCount:   6,
		InitialState: 1,
		DenseLimit:   6,
		Dense:        dense,
		Actions:      actions,
		LexModes: []LexMode{
			{LexState: 0, Index: 0},
			{LexState: 0, Index: 0},
			{LexState: 0, Index: 0},
			{LexState: 0, Index: 0},
			{LexState: 0, Index: 0},
			{LexState: 0, Index: 0},
		},
		Meta: []SymbolMeta{
			{Visible: false, Named: false}, // 0 end
			{Visible: true, Named: false},  // 1 'a'
			{Visible: true, Named: false},  // 2 'b'
			{Visible: true, Named: true},   // 3 root
			{Visible: true, Named: true},   // 4 opt_a
		},
		Names:     []string{"end", "a", "b", "root", "opt_a"},
		LexStates: lexStates,
	}
	t.Prepare()
	return t
}

func TestMissingTokenPaddingInIncludedRanges(t *testing.T) {
	tbl := missingRangeTestTables()
	p, err := NewParser(Config{Tables: tbl})
	if err != nil {
		t.Fatalf("NewParser: %v", err)
	}

	// First non-empty included range starts at byte 11 (row 1, col 3), after
	// excluded text. Make 'b' long enough that inserting MISSING 'a' has lower
	// error cost than skipping 'b', so handleError picks recover_with_missing
	// and snaps the missing token's padding to byte 11 (C/parser.c:1524-1526).
	bs := strings.Repeat("b", 700)
	src := []byte("ignored\n   " + bs)
	ranges := []Range{{
		StartByte: 11, StartRow: 1, StartCol: 3,
		EndByte: uint32(len(src)), EndRow: 1, EndCol: uint32(3 + len(bs)),
	}}
	tree, stop := p.ParseIncluded(src, ranges)
	if tree == nil || stop != "" {
		t.Fatalf("ParseIncluded: tree=%v stop=%q", tree, stop)
	}
	defer tree.Release()

	rd := tree.Reader()
	root := tree.Root()
	wantStart := NewLength(11, 1, 3)
	if got := rd.Padding(root); got != wantStart {
		t.Fatalf("root padding = %+v, want %+v", got, wantStart)
	}
	if got, want := rd.Size(root), NewLength(uint32(len(bs)), 0, uint32(len(bs))); got != want {
		t.Fatalf("root size = %+v, want %+v", got, want)
	}

	// Verify the leading child carries the MISSING 'a' at the snapped range start.
	// accept() appends the end leaf, so root has 3 children: opt_a, 'b', end.
	kids := rd.Children(root)
	if len(kids) != 3 || rd.Symbol(root) != 3 || rd.Symbol(kids[0]) != 4 {
		t.Fatalf("root sym=%d children=%d, want root(3) with 3 children starting with opt_a(4)", rd.Symbol(root), len(kids))
	}
	optKids := rd.Children(kids[0])
	if len(optKids) != 1 || !rd.Missing(optKids[0]) || rd.Symbol(optKids[0]) != 1 {
		t.Fatalf("expected MISSING 'a' under opt_a, got rootSym=%d child0Sym=%d optKids=%d child0=%d missing=%v",
			rd.Symbol(root), rd.Symbol(kids[0]), len(optKids), rd.Symbol(optKids[0]), rd.Missing(optKids[0]))
	}
	if got := rd.Padding(optKids[0]); got != wantStart {
		t.Fatalf("missing leaf padding = %+v, want %+v", got, wantStart)
	}
}
