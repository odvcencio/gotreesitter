package ccore

import "testing"

func TestChangedRangesExternalScannerStateComparison(t *testing.T) {
	p := newTestParser(t)
	s := &p.Store
	stateA := addStateLeaf(s, 20, 12)
	stateB := addStateLeaf(s, 21, 12)
	root := addStateLeaf(s, 3, 12)
	s.rec(root).flags |= heapVisible | heapNamed
	var a, b crIter
	a.reset(s, p.t, root)
	b.reset(s, p.t, root)
	a.prevExternalTok = stateA
	b.prevExternalTok = stateB
	if extStateEqual(s, s, stateA, stateB) {
		t.Fatal("different scanner states compared equal")
	}
	if got := crCompare(&a, &b); got != iterMayDiffer {
		t.Fatalf("different states: got %v", got)
	}
	b.prevExternalTok = stateA
	if !extStateEqual(s, s, stateA, stateA) {
		t.Fatal("identical states differ")
	}
	if got := crCompare(&a, &b); got != iterMatches {
		t.Fatalf("same state: got %v", got)
	}
}
func TestChangedRangesAliasDifference(t *testing.T) {
	p := newTestParser(t)
	s := &p.Store
	leaf := p.newLeaf(1, Length{}, Length{bytes: 1, col: 1}, 0, 0, false, false, false)
	kids := s.addKids([]Handle{leaf})
	parentA := s.add(rec{symbol: 5, childrenStart: kids, childCount: 1, flags: heapVisible, size: Length{bytes: 1, col: 1}})
	s.recMeta(parentA).productionID = 1
	parentB := s.add(rec{symbol: 5, childrenStart: kids, childCount: 1, flags: heapVisible, size: Length{bytes: 1, col: 1}})
	s.recMeta(parentB).productionID = 2
	tab := &Tables{Alias: [][]Symbol{nil, {7}, {8}}}
	a := crIter{s: s, tab: tab, visibleDepth: 2, stack: []crEntry{{h: parentA}, {h: leaf}}}
	b := crIter{s: s, tab: tab, visibleDepth: 2, stack: []crEntry{{h: parentB}, {h: leaf}}}
	if got := crCompare(&a, &b); got != iterDiffers {
		t.Fatalf("different aliases: got %v", got)
	}
	b.stack[0].h = parentA
	if got := crCompare(&a, &b); got != iterMatches {
		t.Fatalf("same alias: got %v", got)
	}
}
func TestChangedRangesVisibleZeroWidthAndMissingTerminate(t *testing.T) {
	leaf := func(missing bool) *Tree {
		h := Handle(inlInline | inlVisible | inlNamed | (uint64(1) << 8))
		if missing {
			h |= Handle(inlMissing)
		}
		c := &cell{}
		c.root.Store(uint64(h))
		return &Tree{c: c}
	}
	normal, missing := leaf(false), leaf(true)
	for _, pair := range [][2]*Tree{{normal, missing}, {missing, normal}} {
		if _, ok := ChangedRanges(pair[0], pair[1], &Tables{}, nil, nil); !ok {
			t.Fatal("visible zero-width comparison declined")
		}
	}
}

func TestScanIncludedDFAAcceptEndMatchesScanDFA(t *testing.T) {
	states := []LexDFAState{
		{
			AcceptEnd: true,
			Default:   -1,
			EOF:       -1,
		},
		{
			Skip:    true,
			Default: -1,
			EOF:     -1,
			Trans: []LexTrans{
				{Lo: ' ', Hi: ' ', Next: 1, Skip: true},
				{Lo: 'a', Hi: 'z', Next: 0},
			},
		},
	}
	ascii := BuildLexAscii(states)
	ascii16 := BuildLexAscii16(states)

	cases := []struct {
		name   string
		src    []byte
		ranges []Range
		state  uint32
		pos    Length
	}{
		{
			name:   "non_eof_accept_end",
			src:    []byte("abc"),
			ranges: []Range{{StartByte: 0, EndByte: 3, EndCol: 3}},
			state:  0,
		},
		{
			name:   "empty_input_accept_end",
			src:    nil,
			ranges: []Range{{StartByte: 0, EndByte: 0}},
			state:  0,
		},
		{
			name:   "no_final_newline_split_ranges",
			src:    []byte("foo\nbar"),
			ranges: []Range{{StartByte: 0, EndByte: 3, EndCol: 3}, {StartByte: 4, EndByte: 7, StartRow: 1, EndRow: 1, EndCol: 3}},
			state:  0,
		},
		{
			name:   "skip_then_accept_end",
			src:    []byte("  a"),
			ranges: []Range{{StartByte: 0, EndByte: 3, EndCol: 3}},
			state:  1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var incTok Token
			var incFail [2]Length
			cur := newIncludedCursor(tc.src, tc.ranges, tc.pos)
			ok, atEnd := scanIncludedDFA(states, ascii, ascii16, &cur, tc.state, &incTok, &incFail)
			if !ok || !atEnd || !incTok.BuiltinEnd || incTok.Symbol != 0 {
				t.Fatalf("scanIncludedDFA = (ok=%t, atEnd=%t, tok=%+v), want ok=true atEnd=true BuiltinEnd=true Symbol=0", ok, atEnd, incTok)
			}
			if len(tc.ranges) == 1 && tc.ranges[0].StartByte == 0 && int(tc.ranges[0].EndByte) == len(tc.src) {
				var dfaTok Token
				var dfaFail [2]Length
				dfaOK := scanDFA(states, ascii, tc.src, tc.state, int(tc.pos.bytes), tc.pos.row, tc.pos.col, &dfaTok, &dfaFail)
				if dfaOK != ok || dfaTok != incTok {
					t.Fatalf("mismatch vs scanDFA: included=(%t %+v) dfa=(%t %+v)", ok, incTok, dfaOK, dfaTok)
				}
			}
		})
	}
}
