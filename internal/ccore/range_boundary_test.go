package ccore

import (
	"testing"
	"time"
)

// rangeBoundaryScanner is a stateless ranged external scanner over two
// bytes: it advances over the first byte, records whether the cursor is
// then at a range start, advances over the second byte and returns symbol
// B when the recorded answer was true, A otherwise.
type rangeBoundaryScanner struct{ calls int }

func (s *rangeBoundaryScanner) Scan(src []byte, pos int, row, col uint32, prev []byte, valid []bool, buf []byte, out *ExtScan) bool {
	s.calls++
	if len(valid) < 2 || !(valid[0] || valid[1]) || pos+2 > len(src) {
		out.LookaheadEnd = uint32(pos) + 1
		return false
	}
	end := uint32(pos + 2)
	out.LookaheadEnd = end + 1
	out.Token = Token{Symbol: 1, StartByte: uint32(pos), EndByte: end, StartRow: row, StartCol: col, EndRow: row, EndCol: col + 2, LookaheadEnd: end + 1}
	return true
}

func (s *rangeBoundaryScanner) ScanIncluded(src []byte, cursor ScannerCursor, prev []byte, valid []bool, buf []byte, out *ExtScan) bool {
	s.calls++
	start := cursor.Position()
	out.LookaheadEnd = cursor.frontier()
	if len(valid) < 2 || !(valid[0] || valid[1]) || cursor.EOF() {
		return false
	}
	if _, w := cursor.Advance(); w == 0 {
		return false
	}
	atStart := cursor.AtRangeStart()
	if _, w := cursor.Advance(); w == 0 {
		return false
	}
	end := cursor.MarkEnd()
	sym := Symbol(1)
	if atStart {
		sym = 2
	}
	out.LookaheadEnd = cursor.frontier()
	out.Token = Token{Symbol: sym, StartByte: start.Bytes(), EndByte: end.Bytes(), StartRow: start.Row(), StartCol: start.Col(), EndRow: end.Row(), EndCol: end.Col(), LookaheadEnd: out.LookaheadEnd}
	return true
}

func (*rangeBoundaryScanner) Close() bool { return false }

func rangeBoundaryTables() *Tables {
	tbl := &Tables{
		TokenCount:   3,
		StateCount:   4,
		InitialState: 1,
		DenseLimit:   4,
		Meta: []SymbolMeta{
			{},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
		},
		Names: []string{"end", "a_tok", "b_tok", "root"},
		Actions: []ActionEntry{
			{},
			{Actions: []Action{{Type: ActionShift, State: 2}}},
			{Actions: []Action{{Type: ActionReduce, Symbol: 3, ChildCount: 1}}},
			{Actions: []Action{{Type: ActionAccept}}},
			{Actions: []Action{{Type: ActionRecover}}},
		},
		Dense: [][]uint16{
			{4, 4, 4, 0}, // state 0 (error)
			{0, 1, 1, 3}, // state 1: A/B -> shift 2, root -> goto 3
			{2, 0, 0, 0}, // state 2: EOF -> reduce root
			{3, 0, 0, 0}, // state 3: EOF -> accept
		},
		LexModes: []LexMode{
			{Index: 0},
			{Index: 0, ExternalLexState: 1},
			{Index: 0},
			{Index: 0},
		},
		LexStates: []LexDFAState{
			{AcceptEOF: true, Default: -1, EOF: -1, Trans: []LexTrans{{Lo: ' ', Hi: ' ', Next: 1}}},
			{Skip: true, AcceptEOF: true, Default: -1, EOF: -1},
		},
		ExternalSymbols:   []Symbol{1, 2},
		ExternalLexStates: [][]bool{{false, false}, {true, true}},
	}
	tbl.Prepare()
	return tbl
}

func rangeBoundaryToken(tree *Tree, tbl *Tables, want Symbol) bool {
	r := NewNodeReader(tree.Reader(), &NodeTables{Base: tbl})
	found := false
	var walk func(n Node)
	walk = func(n Node) {
		if r.Symbol(n) == want {
			found = true
		}
		for _, ch := range r.Children(n, nil) {
			walk(ch)
		}
	}
	walk(r.RootNode(tree.Root()))
	return found
}

// A1-02: splitting [0,2) into [0,1),[1,2) (or merging) changes no covered
// byte, so the coverage difference is empty, but the external scanner can
// observe the new boundary. Reuse must be suppressed for that parse.
func TestIncrementalContiguousBoundaryChangesExternalToken(t *testing.T) {
	runTestWithTimeout(t, 5*time.Second, func() {
		cases := []struct {
			name             string
			src              string
			oldRanges        []Range
			newRanges        []Range
			wantOld, wantNew Symbol
			boundary         bool
		}{
			{"split", "ab", []Range{rg(0, 2)}, []Range{rg(0, 1), rg(1, 2)}, 1, 2, true},
			{"merge", "ab", []Range{rg(0, 1), rg(1, 2)}, []Range{rg(0, 2)}, 2, 1, true},
			{"split at one", "xab", []Range{rg(1, 3)}, []Range{rg(1, 2), rg(2, 3)}, 1, 2, true},
			{"merge at one", "xab", []Range{rg(1, 2), rg(2, 3)}, []Range{rg(1, 3)}, 2, 1, true},
			{"split plus coverage drop", "ab ", []Range{rg(0, 3)}, []Range{rg(0, 1), rg(1, 2)}, 1, 2, true},
			{"unchanged", "ab", []Range{rg(0, 2)}, []Range{rg(0, 2)}, 1, 1, false},
		}
		for _, tc := range cases {
			tbl := rangeBoundaryTables()
			scanner := &rangeBoundaryScanner{}
			p, err := NewParser(Config{Tables: tbl, Scanner: scanner})
			if err != nil {
				t.Fatalf("%s: NewParser: %v", tc.name, err)
			}
			src := []byte(tc.src)
			old, stop := p.ParseIncluded(src, tc.oldRanges)
			if stop != "" || old == nil {
				t.Fatalf("%s: original parse stop=%q tree=%v", tc.name, stop, old)
			}
			if got := old.Reader().errorCost(old.Root()); got != 0 {
				t.Fatalf("%s: original errorCost=%d, want 0", tc.name, got)
			}
			if !rangeBoundaryToken(old, tbl, tc.wantOld) {
				t.Fatalf("%s: original tree lacks expected token sym=%d", tc.name, tc.wantOld)
			}
			scanner.calls = 0
			incr, stop := p.ParseWithIncluded(src, old, tc.newRanges)
			if stop != "" || incr == nil {
				t.Fatalf("%s: incremental parse stop=%q tree=%v", tc.name, stop, incr)
			}
			if tc.boundary && scanner.calls == 0 {
				t.Fatalf("%s: scanner was not invoked for the changed partition; the old token was reused", tc.name)
			}
			fp, err := NewParser(Config{Tables: tbl, Scanner: scanner})
			if err != nil {
				t.Fatalf("%s: NewParser(fresh): %v", tc.name, err)
			}
			fresh, stop := fp.ParseIncluded(src, tc.newRanges)
			if stop != "" || fresh == nil {
				t.Fatalf("%s: fresh parse stop=%q tree=%v", tc.name, stop, fresh)
			}
			if got := incr.Reader().errorCost(incr.Root()); got != 0 {
				t.Fatalf("%s: incremental errorCost=%d, want 0", tc.name, got)
			}
			if got := fresh.Reader().errorCost(fresh.Root()); got != 0 {
				t.Fatalf("%s: fresh errorCost=%d, want 0", tc.name, got)
			}
			if !rangeBoundaryToken(incr, tbl, tc.wantNew) {
				t.Fatalf("%s: incremental tree lacks expected token sym=%d (digest %s vs fresh %s)", tc.name, tc.wantNew, p.Digest(incr), fp.Digest(fresh))
			}
			if !rangeBoundaryToken(fresh, tbl, tc.wantNew) {
				t.Fatalf("%s: fresh tree lacks expected token sym=%d", tc.name, tc.wantNew)
			}
			if d1, d2 := p.Digest(incr), fp.Digest(fresh); d1 != d2 {
				t.Fatalf("%s: incremental digest %s != fresh %s", tc.name, d1, d2)
			}
			h1, n1 := p.Records(incr, nil)
			h2, n2 := fp.Records(fresh, nil)
			if n1 == 0 || h1 == 0 || h1 != h2 || n1 != n2 {
				t.Fatalf("%s: incremental Records=(%x,%d) fresh=(%x,%d)", tc.name, h1, n1, h2, n2)
			}
			incr.Release()
			fresh.Release()
			old.Release()
		}
		// Empty-input termination control.
		tbl := rangeBoundaryTables()
		p, err := NewParser(Config{Tables: tbl, Scanner: &rangeBoundaryScanner{}})
		if err != nil {
			t.Fatalf("empty: NewParser: %v", err)
		}
		old, stop := p.ParseIncluded(nil, []Range{rg(0, 0)})
		if stop != "" || old == nil {
			t.Fatalf("empty: original parse stop=%q tree=%v", stop, old)
		}
		incr, stop := p.ParseWithIncluded(nil, old, []Range{rg(0, 0), rg(0, 0)})
		if incr != nil {
			incr.Release()
		}
		_ = stop // termination within the timeout is the control
		old.Release()
	})
}

// interiorRuneBoundaryTables is a built-in-lexer grammar (no external
// scanner): symbol 1 is a maximal run of the valid characters in "aé",
// symbol 2 is a single ill-formed byte. A range split inside é truncates
// symbol 1 at the split and lexes the continuation byte as symbol 2; a
// rune-aligned (or absent) split lexes "aé" as one symbol 1. The root
// accepts symbol 1 alone or followed by symbol 2.
func interiorRuneBoundaryTables() *Tables {
	valid := []LexTrans{
		{Lo: 'a', Hi: 'a', Next: 1},
		{Lo: 'é', Hi: 'é', Next: 1},
	}
	tbl := &Tables{
		TokenCount:   3,
		StateCount:   5,
		InitialState: 1,
		DenseLimit:   5,
		Meta: []SymbolMeta{
			{},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
		},
		Names: []string{"end", "tok", "inv_tok", "root"},
		Actions: []ActionEntry{
			{},
			{Actions: []Action{{Type: ActionShift, State: 2}}},
			{Actions: []Action{{Type: ActionReduce, Symbol: 3, ChildCount: 1}}},
			{Actions: []Action{{Type: ActionAccept}}},
			{Actions: []Action{{Type: ActionRecover}}},
			{Actions: []Action{{Type: ActionShift, State: 4}}},
			{Actions: []Action{{Type: ActionReduce, Symbol: 3, ChildCount: 2}}},
		},
		Dense: [][]uint16{
			{4, 4, 4, 0}, // state 0 (error)
			{0, 1, 0, 3}, // state 1: tok -> shift 2, root -> goto 3
			{2, 0, 5, 0}, // state 2: EOF -> reduce root (1), inv_tok -> shift 4
			{3, 0, 0, 0}, // state 3: EOF -> accept
			{6, 0, 0, 0}, // state 4: EOF -> reduce root (2)
		},
		LexModes: []LexMode{{Index: 0}, {Index: 0}, {Index: 0}, {Index: 0}, {Index: 0}},
		LexStates: []LexDFAState{
			{AcceptEOF: true, Default: -1, EOF: -1, Trans: append(
				append([]LexTrans(nil), valid...),
				// The ill-formed-byte step (lookahead -1) that
				// ccInvalidNext selects is the broad target.
				LexTrans{Lo: 1, Hi: 0x10FFFF, Next: 2})},
			{AcceptToken: 1, Default: -1, EOF: -1, Trans: valid},
			{AcceptToken: 2, Default: -1, EOF: -1},
		},
	}
	tbl.Prepare()
	return tbl
}

// RF-2021-1: the touching-boundary sequences [1,2] and [] (or the reverse)
// differ already at the first boundary (1 against no boundary), but the
// interior-rune boundary is the second one (2, inside é). The comparison
// must keep examining both sequences after the first mismatch, or the
// built-in lexer (no ranged scanner or scan provider) reuses the old
// token although a fresh parse lexes the continuation byte separately.
func TestIncrementalInteriorRuneBoundaryAfterEarlierMismatchBuiltinLexer(t *testing.T) {
	runTestWithTimeout(t, 5*time.Second, func() {
		src := []byte("a\xc3\xa9")                     // "aé": bytes 61 c3 a9
		whole := []Range{rg(0, 3)}                     // boundaries []
		split := []Range{rg(0, 1), rg(1, 2), rg(2, 3)} // boundaries [1, 2]; 2 is inside é
		cases := []struct {
			name                 string
			oldRanges, newRanges []Range
			oldInvTok, newInvTok bool
		}{
			{"interior boundary added", whole, split, false, true},
			{"interior boundary removed", split, whole, true, false},
		}
		for _, tc := range cases {
			tbl := interiorRuneBoundaryTables()
			p, err := NewParser(Config{Tables: tbl}) // built-in lexer only
			if err != nil {
				t.Fatalf("%s: NewParser: %v", tc.name, err)
			}
			old, stop := p.ParseIncluded(src, tc.oldRanges)
			if stop != "" || old == nil {
				t.Fatalf("%s: original parse stop=%q tree=%v", tc.name, stop, old)
			}
			if got := old.Reader().errorCost(old.Root()); got != 0 {
				t.Fatalf("%s: original errorCost=%d, want 0", tc.name, got)
			}
			if got := rangeBoundaryToken(old, tbl, 2); got != tc.oldInvTok {
				t.Fatalf("%s: original inv_tok presence=%t, want %t", tc.name, got, tc.oldInvTok)
			}
			incr, stop := p.ParseWithIncluded(src, old, tc.newRanges)
			if stop != "" || incr == nil {
				t.Fatalf("%s: incremental parse stop=%q tree=%v", tc.name, stop, incr)
			}
			fp, err := NewParser(Config{Tables: tbl})
			if err != nil {
				t.Fatalf("%s: NewParser(fresh): %v", tc.name, err)
			}
			fresh, stop := fp.ParseIncluded(src, tc.newRanges)
			if stop != "" || fresh == nil {
				t.Fatalf("%s: fresh parse stop=%q tree=%v", tc.name, stop, fresh)
			}
			if got := fresh.Reader().errorCost(fresh.Root()); got != 0 {
				t.Fatalf("%s: fresh errorCost=%d, want 0", tc.name, got)
			}
			if got := rangeBoundaryToken(fresh, tbl, 2); got != tc.newInvTok {
				t.Fatalf("%s: fresh inv_tok presence=%t, want %t", tc.name, got, tc.newInvTok)
			}
			if got := incr.Reader().errorCost(incr.Root()); got != 0 {
				t.Fatalf("%s: incremental errorCost=%d, want 0", tc.name, got)
			}
			if got := rangeBoundaryToken(incr, tbl, 2); got != tc.newInvTok {
				t.Fatalf("%s: incremental inv_tok presence=%t, want %t (stale token reused; digest %s vs fresh %s)", tc.name, got, tc.newInvTok, p.Digest(incr), fp.Digest(fresh))
			}
			if d1, d2 := p.Digest(incr), fp.Digest(fresh); d1 != d2 {
				t.Fatalf("%s: incremental digest %s != fresh %s", tc.name, d1, d2)
			}
			h1, n1 := p.Records(incr, nil)
			h2, n2 := fp.Records(fresh, nil)
			if n1 == 0 || h1 == 0 || h1 != h2 || n1 != n2 {
				t.Fatalf("%s: incremental Records=(%x,%d) fresh=(%x,%d)", tc.name, h1, n1, h2, n2)
			}
			if changed, inside := rangeTouchingBoundariesChanged(tc.oldRanges, tc.newRanges, src); !changed || !inside {
				t.Fatalf("%s: rangeTouchingBoundariesChanged=(%t,%t), want (true,true)", tc.name, changed, inside)
			}
			incr.Release()
			fresh.Release()
			old.Release()
		}
	})
}
