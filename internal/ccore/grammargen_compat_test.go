package ccore

import "testing"

func TestScanNonEmptyBeatsZeroWidthLowerPriority(t *testing.T) {
	// Start state accepts a 0-byte sentinel token at priority 0 (e.g. grammargen
	// "\x00" automatic semicolon), while whitespace skips at priority 2000 and
	// a lower-priority real token matches "a" at priority 1000.
	states := []LexDFAState{
		{
			AcceptToken:    1,
			AcceptPriority: 0,
			Default:        -1,
			EOF:            -1,
			Trans: []LexTrans{
				{Lo: ' ', Hi: ' ', Next: 1},
				{Lo: 'a', Hi: 'a', Next: 2},
			},
		},
		{
			AcceptToken:    2,
			AcceptPriority: 2000,
			Skip:           true,
			Default:        -1,
			EOF:            -1,
		},
		{
			AcceptToken:    3,
			AcceptPriority: 1000,
			Default:        -1,
			EOF:            -1,
		},
	}
	ascii32 := BuildLexAscii(states)
	flatStates, flatTrans := flattenLexStates(states)
	ascii16 := BuildLexAscii16(states)

	checkAll := func(name string, src []byte, wantSym Symbol, wantStart, wantEnd uint32) {
		t.Helper()
		var out32, out16, outInc Token
		var fail [2]Length

		if !scanDFA(states, ascii32, src, 0, 0, 0, 0, &out32, &fail) {
			t.Fatalf("%s scanDFA: unexpected failure", name)
		}
		if out32.Symbol != wantSym || out32.StartByte != wantStart || out32.EndByte != wantEnd {
			t.Fatalf("%s scanDFA: got sym=%d [%d:%d], want sym=%d [%d:%d]",
				name, out32.Symbol, out32.StartByte, out32.EndByte, wantSym, wantStart, wantEnd)
		}

		if !scanDFA16(flatStates, flatTrans, ascii16, src, 0, 0, 0, 0, &out16, &fail) {
			t.Fatalf("%s scanDFA16: unexpected failure", name)
		}
		if out16.Symbol != wantSym || out16.StartByte != wantStart || out16.EndByte != wantEnd {
			t.Fatalf("%s scanDFA16: got sym=%d [%d:%d], want sym=%d [%d:%d]",
				name, out16.Symbol, out16.StartByte, out16.EndByte, wantSym, wantStart, wantEnd)
		}

		cur := includedCursor{
			src:    src,
			ranges: []Range{{EndByte: uint32(len(src)), EndCol: uint32(len(src))}},
		}
		ok, _ := scanIncludedDFA(states, ascii32, ascii16, &cur, 0, &outInc, &fail)
		if !ok {
			t.Fatalf("%s scanIncludedDFA: unexpected failure", name)
		}
		if outInc.Symbol != wantSym || outInc.StartByte != wantStart || outInc.EndByte != wantEnd {
			t.Fatalf("%s scanIncludedDFA: got sym=%d [%d:%d], want sym=%d [%d:%d]",
				name, outInc.Symbol, outInc.StartByte, outInc.EndByte, wantSym, wantStart, wantEnd)
		}
	}

	// Whitespace skip (1 byte, prio 2000) beats 0-byte accept (prio 0) and reports symbol 0.
	checkAll("whitespace_skip", []byte(" a"), 0, 0, 1)
	// Non-empty lower-priority token (1 byte, prio 1000) beats 0-byte accept (prio 0).
	checkAll("nonempty_lower_prio", []byte("a"), 3, 0, 1)
	// At EOF or unmatched input, the 0-byte accept still succeeds.
	checkAll("eof_zerowidth", []byte(""), 1, 0, 0)
	checkAll("dead_char_zerowidth", []byte("z"), 1, 0, 0)

	// Non-empty higher-priority shorter match still beats non-empty lower-priority longer match.
	nonEmptyStates := []LexDFAState{
		{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'a', Hi: 'a', Next: 1}}},
		{AcceptToken: 1, AcceptPriority: 0, Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'b', Hi: 'b', Next: 2}}},
		{AcceptToken: 2, AcceptPriority: 100, Default: -1, EOF: -1},
	}
	neAscii32 := BuildLexAscii(nonEmptyStates)
	neFlat, neTrans := flattenLexStates(nonEmptyStates)
	neAscii16 := BuildLexAscii16(nonEmptyStates)
	var out32, out16 Token
	var fail [2]Length
	if !scanDFA(nonEmptyStates, neAscii32, []byte("ab"), 0, 0, 0, 0, &out32, &fail) || out32.Symbol != 1 || out32.EndByte != 1 {
		t.Fatalf("non-empty priority scanDFA: got sym=%d end=%d, want sym=1 end=1", out32.Symbol, out32.EndByte)
	}
	if !scanDFA16(neFlat, neTrans, neAscii16, []byte("ab"), 0, 0, 0, 0, &out16, &fail) || out16.Symbol != 1 || out16.EndByte != 1 {
		t.Fatalf("non-empty priority scanDFA16: got sym=%d end=%d, want sym=1 end=1", out16.Symbol, out16.EndByte)
	}
}

func TestPrepareActionsOrdersShiftsAfterReduces(t *testing.T) {
	tables := &Tables{
		TokenCount: 2,
		StateCount: 2,
		Actions: []ActionEntry{
			{Actions: []Action{
				{Type: ActionShift, State: 10},
				{Type: ActionReduce, Symbol: 5, ChildCount: 1},
				{Type: ActionShift, State: 20},
				{Type: ActionReduce, Symbol: 6, ChildCount: 2},
			}},
		},
	}
	tables.Prepare()

	got := tables.Actions[0].Actions
	wantTypes := []uint8{ActionReduce, ActionReduce, ActionShift, ActionShift}
	wantIDs := []uint32{5, 6, 10, 20}
	if len(got) != len(wantTypes) {
		t.Fatalf("len(actions) = %d, want %d", len(got), len(wantTypes))
	}
	for i := range wantTypes {
		if got[i].Type != wantTypes[i] {
			t.Fatalf("action[%d].Type = %d, want %d", i, got[i].Type, wantTypes[i])
		}
		if got[i].Type == ActionReduce && uint32(got[i].Symbol) != wantIDs[i] {
			t.Fatalf("action[%d].Symbol = %d, want %d (relative reduce order lost)", i, got[i].Symbol, wantIDs[i])
		}
		if got[i].Type == ActionShift && got[i].State != wantIDs[i] {
			t.Fatalf("action[%d].State = %d, want %d (relative shift order lost)", i, got[i].State, wantIDs[i])
		}
	}
}

func TestBalanceSkipsAliasedRepeatRotation(t *testing.T) {
	// Model grammargen's left-recursive interpreted_string_literal_repeat1:
	//   tokContent (hidden, sym 1) -> aliased to visContent (sym 5) via prodID 1
	//   tokEscape  (visible, sym 2) -> unaliased via prodID 0
	//   hiddenRep  (hidden, sym 3)
	//   visString  (visible, sym 4)
	const (
		tokContent Symbol = 1
		tokEscape  Symbol = 2
		hiddenRep  Symbol = 3
		visString  Symbol = 4
		visContent Symbol = 5
	)
	meta := make([]SymbolMeta, 6)
	meta[tokContent] = SymbolMeta{Visible: false, Named: false}
	meta[tokEscape] = SymbolMeta{Visible: true, Named: true}
	meta[hiddenRep] = SymbolMeta{Visible: false, Named: false}
	meta[visString] = SymbolMeta{Visible: true, Named: true}
	meta[visContent] = SymbolMeta{Visible: true, Named: true}

	tables := &Tables{
		TokenCount: 3,
		StateCount: 2,
		Meta:       meta,
		Alias:      [][]Symbol{nil, {0, visContent}, {visContent}},
		Actions: []ActionEntry{
			{Actions: []Action{
				{Type: ActionReduce, Symbol: hiddenRep, ChildCount: 1, ProductionID: 2},
				{Type: ActionReduce, Symbol: hiddenRep, ChildCount: 2, ProductionID: 1},
				{Type: ActionReduce, Symbol: hiddenRep, ChildCount: 2, ProductionID: 0},
			}},
		},
	}
	tables.Prepare()
	if !tables.aliasedRepeatSymbol(hiddenRep) {
		t.Fatal("expected Prepare() to mark hiddenRep as aliasedRepeat")
	}

	p := &Parser{t: tables}
	p.Store = newStoreCore().view()
	p.beginParse(true)

	leaf := func(sym Symbol, width uint32) Handle {
		return p.newLeaf(sym, Length{}, Length{bytes: width, col: width}, 0, 1, false, false, false)
	}
	// Build a 5-item chain: content("a "), escape("\""), content("b"), escape("\""), content(" c").
	r1 := p.newNode(hiddenRep, []Handle{leaf(tokContent, 2)}, 2)
	r2 := p.newNode(hiddenRep, []Handle{r1, leaf(tokEscape, 2)}, 0)
	r3 := p.newNode(hiddenRep, []Handle{r2, leaf(tokContent, 1)}, 1)
	r4 := p.newNode(hiddenRep, []Handle{r3, leaf(tokEscape, 2)}, 0)
	r5 := p.newNode(hiddenRep, []Handle{r4, leaf(tokContent, 2)}, 1)
	root := p.newNode(visString, []Handle{r5}, 0)

	wantVis := p.rec(root).visibleChildCount
	if wantVis != 5 {
		t.Fatalf("pre-balance visibleChildCount = %d, want 5", wantVis)
	}

	p.finished = root
	if !p.balance() {
		t.Fatal("balance() returned false")
	}

	if gotVis := p.rec(root).visibleChildCount; gotVis != 5 {
		t.Fatalf("post-balance visibleChildCount = %d, want 5", gotVis)
	}
	// Walk visible children through the same alias-aware rules as the tree reader.
	var gotSyms []Symbol
	var walk func(h Handle, alias Symbol)
	walk = func(h Handle, alias Symbol) {
		if alias != 0 || p.visible(h) {
			sym := p.symbol(h)
			if alias != 0 {
				sym = alias
			}
			gotSyms = append(gotSyms, sym)
			return
		}
		seq := p.aliasSeq(p.recMeta(h).productionID)
		structIdx := 0
		for _, ch := range p.children(h) {
			var a Symbol
			if !p.extra(ch) && structIdx < len(seq) {
				a = seq[structIdx]
			}
			walk(ch, a)
			if !p.extra(ch) {
				structIdx++
			}
		}
	}
	for _, ch := range p.children(root) {
		walk(ch, 0)
	}
	wantSyms := []Symbol{visContent, tokEscape, visContent, tokEscape, visContent}
	if len(gotSyms) != len(wantSyms) {
		t.Fatalf("visible children = %v, want %v", gotSyms, wantSyms)
	}
	for i := range wantSyms {
		if gotSyms[i] != wantSyms[i] {
			t.Fatalf("visible child[%d] = %d, want %d (all=%v)", i, gotSyms[i], wantSyms[i], gotSyms)
		}
	}

	// Conversely, a C-style binary repeat whose recursive nodes use prodID 0
	// (only repeatDepth==0 base arms carry an alias, like Python's
	// argument_list_repeat1) must still balance normally.
	pBin := &Parser{t: tables}
	pBin.Store = newStoreCore().view()
	pBin.beginParse(true)
	base := func() Handle {
		return pBin.newNode(hiddenRep, []Handle{
			pBin.newLeaf(tokEscape, Length{}, Length{bytes: 1, col: 1}, 0, 1, false, false, false),
			pBin.newLeaf(tokContent, Length{}, Length{bytes: 1, col: 1}, 0, 1, false, false, false),
		}, 1) // prodID 1 has alias [0, visContent], but k[0]=tokEscape != hiddenRep so repeatDepth==0
	}
	cur := base()
	for i := 0; i < 6; i++ {
		cur = pBin.newNode(hiddenRep, []Handle{cur, base()}, 0)
	}
	preDepth := pBin.rec(cur).repeatDepth
	if preDepth != 6 {
		t.Fatalf("pre-balance binary repeatDepth = %d, want 6", preDepth)
	}
	pBin.finished = pBin.newNode(visString, []Handle{cur}, 0)
	if !pBin.balance() {
		t.Fatal("binary repeat balance() returned false")
	}
	if postDepth := pBin.rec(cur).repeatDepth; postDepth >= preDepth {
		t.Fatalf("binary repeat was not balanced: postDepth=%d, preDepth=%d", postDepth, preDepth)
	}
}
