package ccore

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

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
				{Type: ActionReduce, Symbol: 6, ChildCount: 2},
			}},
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
	wantTypes := []uint8{ActionReduce, ActionReduce, ActionShift}
	wantIDs := []uint32{5, 6, 10}
	if len(got) != len(wantTypes) {
		t.Fatalf("len(actions[0]) = %d, want %d", len(got), len(wantTypes))
	}
	for i := range wantTypes {
		if got[i].Type != wantTypes[i] {
			t.Fatalf("actions[0][%d].Type = %d, want %d", i, got[i].Type, wantTypes[i])
		}
		if got[i].Type == ActionReduce && uint32(got[i].Symbol) != wantIDs[i] {
			t.Fatalf("actions[0][%d].Symbol = %d, want %d (relative reduce order lost)", i, got[i].Symbol, wantIDs[i])
		}
		if got[i].Type == ActionShift && got[i].State != wantIDs[i] {
			t.Fatalf("actions[0][%d].State = %d, want %d", i, got[i].State, wantIDs[i])
		}
	}

	// Entries with multiple consuming shifts preserve their original order so
	// earlier shifts are not starved behind competing reductions.
	multi := tables.Actions[1].Actions
	wantMultiTypes := []uint8{ActionShift, ActionReduce, ActionShift, ActionReduce}
	wantMultiIDs := []uint32{10, 5, 20, 6}
	if len(multi) != len(wantMultiTypes) {
		t.Fatalf("len(actions[1]) = %d, want %d", len(multi), len(wantMultiTypes))
	}
	for i := range wantMultiTypes {
		if multi[i].Type != wantMultiTypes[i] {
			t.Fatalf("actions[1][%d].Type = %d, want %d", i, multi[i].Type, wantMultiTypes[i])
		}
		if multi[i].Type == ActionReduce && uint32(multi[i].Symbol) != wantMultiIDs[i] {
			t.Fatalf("actions[1][%d].Symbol = %d, want %d", i, multi[i].Symbol, wantMultiIDs[i])
		}
		if multi[i].Type == ActionShift && multi[i].State != wantMultiIDs[i] {
			t.Fatalf("actions[1][%d].State = %d, want %d", i, multi[i].State, wantMultiIDs[i])
		}
	}
}

func TestPrepareActionsPreservesMixedShiftAcceptBranch(t *testing.T) {
	// A caller-supplied [ActionShift, ActionAccept] entry must keep ActionShift
	// first so the parser forks the consuming branch instead of returning early
	// on ActionAccept and truncating the input.
	const (
		tokA Symbol = 1
		ntS  Symbol = 2
	)
	tables := &Tables{
		TokenCount:   2,
		StateCount:   5,
		InitialState: 1,
		DenseLimit:   5,
		Meta: []SymbolMeta{
			{},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
		},
		Names: []string{"end", "a", "S"},
		LexStates: []LexDFAState{
			{
				Default: -1, EOF: -1, AcceptEOF: true,
				Trans: []LexTrans{{Lo: 'a', Hi: 'a', Next: 1}},
			},
			{
				Default: -1, EOF: -1, AcceptToken: tokA,
			},
		},
		Actions: []ActionEntry{
			{}, // 0: empty
			{Actions: []Action{{Type: ActionShift, State: 2}}},                       // 1: shift first 'a' -> 2
			{Actions: []Action{{Type: ActionReduce, Symbol: ntS, ChildCount: 1}}},    // 2: reduce S -> a
			{Actions: []Action{{Type: ActionShift, State: 4}, {Type: ActionAccept}}}, // 3: mixed [Shift(4), Accept] on 'a'
			{Actions: []Action{{Type: ActionAccept}}},                                // 4: accept on EOF
			{Actions: []Action{{Type: ActionRecover}}},                               // 5: recover
			{Actions: []Action{{Type: ActionReduce, Symbol: ntS, ChildCount: 2}}},    // 6: reduce S -> S a
		},
		Dense: [][]uint16{
			{5, 5, 0}, // state 0 (error)
			{0, 1, 3}, // state 1 (start): 'a' -> Shift(2), S -> goto 3
			{2, 2, 0}, // state 2: EOF/'a' -> Reduce(S -> a)
			{4, 3, 0}, // state 3: EOF -> Accept, 'a' -> [Shift(4), Accept]
			{6, 0, 0}, // state 4: EOF -> Reduce(S -> S a)
		},
		LexModes: []LexMode{{Index: 0}, {Index: 0}, {Index: 0}, {Index: 0}, {Index: 0}},
	}
	tables.Prepare()
	if got := tables.Actions[3].Actions; len(got) != 2 || got[0].Type != ActionShift || got[1].Type != ActionAccept {
		t.Fatalf("mixed [Shift, Accept] entry was reordered: %+v", got)
	}

	p, err := NewParser(Config{Tables: tables})
	if err != nil {
		t.Fatalf("NewParser: %v", err)
	}
	tree, stop := p.Parse([]byte("aa"))
	if stop != "" || tree == nil {
		t.Fatalf("Parse(\"aa\") failed: stop=%q", stop)
	}
	defer tree.Release()
	r := tree.Reader()
	if r.errorCost(tree.Root()) != 0 {
		t.Fatalf("Parse(\"aa\") produced error cost %d", r.errorCost(tree.Root()))
	}
	if gotEnd := p.RootEnd(tree); gotEnd != 2 {
		t.Fatalf("Parse(\"aa\") root end byte = %d, want 2 (consuming shift branch dropped)", gotEnd)
	}
	if got := p.Tokens(); got != 3 {
		t.Fatalf("Parse(\"aa\") tokens = %d, want 3 ('a', 'a', end)", got)
	}
	if got := r.VisibleChildCount(tree.Root()); got != 2 {
		t.Fatalf("Parse(\"aa\") VisibleChildCount = %d, want 2", got)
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
	if !tables.hasNonZeroAlias(1) {
		t.Fatal("expected Prepare() to record non-zero alias for prodID 1")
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

func TestBalanceAliasedRepeatProgressLinearWork(t *testing.T) {
	const (
		tokContent Symbol = 1
		tokEscape  Symbol = 2
		hiddenRep  Symbol = 3
		visString  Symbol = 4
		visContent Symbol = 5
		chainLen          = 2000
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

	buildChain := func(p *Parser) (Handle, Handle) {
		leaf := func(sym Symbol, width uint32) Handle {
			return p.newLeaf(sym, Length{}, Length{bytes: width, col: width}, 0, 1, false, false, false)
		}
		// Base arm followed by one aliased repeat node at the bottom, then
		// chainLen unaliased left-recursive nodes above it so a linear per-node
		// spine walk would do O(chainLen^2) work.
		cur := p.newNode(hiddenRep, []Handle{leaf(tokContent, 1)}, 2)
		cur = p.newNode(hiddenRep, []Handle{cur, leaf(tokContent, 1)}, 1)
		for i := 0; i < chainLen; i++ {
			cur = p.newNode(hiddenRep, []Handle{cur, leaf(tokEscape, 1)}, 0)
		}
		return p.newNode(visString, []Handle{cur}, 0), cur
	}

	// 1. Progress-callback path completes in linear ticks without rotating the aliased spine.
	var progressTicks int
	pProg := &Parser{
		t: tables,
		progress: func(uint32, bool) bool {
			progressTicks++
			return false
		},
	}
	pProg.Store = newStoreCore().view()
	pProg.beginParse(true)
	root, cur := buildChain(pProg)
	if pProg.rec(cur).flags&heapRepeatSpineAlias == 0 {
		t.Fatal("expected top repeat node to carry heapRepeatSpineAlias")
	}
	preVis := pProg.rec(root).visibleChildCount
	if preVis != chainLen+2 {
		t.Fatalf("pre-balance visibleChildCount = %d, want %d", preVis, chainLen+2)
	}
	pProg.finished = root
	if !pProg.balance() {
		t.Fatal("balance() with progress callback returned false")
	}
	if pProg.compressions != 0 {
		t.Fatalf("expected 0 compressions on aliased left spine, got %d", pProg.compressions)
	}
	if got := pProg.rec(root).visibleChildCount; got != preVis {
		t.Fatalf("post-balance visibleChildCount = %d, want %d", got, preVis)
	}
	if progressTicks == 0 {
		t.Fatal("expected progress callback to be polled at least once")
	}
	// checkProgress triggers once every 100 operations.
	if maxTicks := (chainLen + 100) / 10; progressTicks > maxTicks {
		t.Fatalf("progress ticks = %d, expected <= %d for linear O(%d) walk", progressTicks, maxTicks, chainLen)
	}

	// 2. Fast path without progress callback also skips rotation in O(n) and preserves children.
	pFast := &Parser{t: tables}
	pFast.Store = newStoreCore().view()
	pFast.beginParse(true)
	rootFast, curFast := buildChain(pFast)
	if pFast.rec(curFast).flags&heapRepeatSpineAlias == 0 {
		t.Fatal("expected fast-path top repeat node to carry heapRepeatSpineAlias")
	}
	pFast.finished = rootFast
	if !pFast.balance() {
		t.Fatal("fast-path balance() returned false")
	}
	if pFast.compressions != 0 {
		t.Fatalf("expected 0 compressions in fast path, got %d", pFast.compressions)
	}
	if got := pFast.rec(rootFast).visibleChildCount; got != chainLen+2 {
		t.Fatalf("fast-path post-balance visibleChildCount = %d, want %d", got, chainLen+2)
	}

	// 3. Cancellation from progress callback during balance() stops cleanly.
	cancelAfter := progressTicks / 2
	if cancelAfter < 1 {
		cancelAfter = 1
	}
	ticks := 0
	pCancel := &Parser{
		t: tables,
		progress: func(uint32, bool) bool {
			ticks++
			return ticks >= cancelAfter
		},
	}
	pCancel.Store = newStoreCore().view()
	pCancel.beginParse(true)
	pCancel.finished, _ = buildChain(pCancel)
	if pCancel.balance() {
		t.Fatal("expected balance() to cancel when progress callback returns true")
	}
}

func TestBalancePreservesMixedDepthBinaryBaseArmAlias(t *testing.T) {
	// Guard against rotating an aliased repeatDepth==0 base arm B0 when
	// forming R(R(B0, R(B1, B2)), B3): rotating B0 would replace B0's aliased
	// second slot with R(B1, B2) and mis-alias the entire subtree.
	const (
		tokEscape  Symbol = 1
		tokContent Symbol = 2
		hiddenRep  Symbol = 3
		visString  Symbol = 4
		visContent Symbol = 5
	)
	meta := make([]SymbolMeta, 6)
	meta[tokEscape] = SymbolMeta{Visible: true, Named: true}
	meta[tokContent] = SymbolMeta{Visible: false, Named: false}
	meta[hiddenRep] = SymbolMeta{Visible: false, Named: false}
	meta[visString] = SymbolMeta{Visible: true, Named: true}
	meta[visContent] = SymbolMeta{Visible: true, Named: true}

	tables := &Tables{
		TokenCount: 3,
		StateCount: 2,
		Meta:       meta,
		Alias:      [][]Symbol{nil, {0, visContent}},
		Actions: []ActionEntry{
			{Actions: []Action{
				{Type: ActionReduce, Symbol: hiddenRep, ChildCount: 2, ProductionID: 1},
				{Type: ActionReduce, Symbol: hiddenRep, ChildCount: 2, ProductionID: 0},
			}},
		},
	}
	tables.Prepare()

	type symSpan struct {
		sym        Symbol
		start, end uint32
	}
	collectVisible := func(p *Parser, root Handle) []symSpan {
		var out []symSpan
		var walk func(h Handle, offset uint32, alias Symbol)
		walk = func(h Handle, offset uint32, alias Symbol) {
			pad := p.padding(h).bytes
			sz := p.size(h).bytes
			if alias != 0 || p.visible(h) {
				sym := p.symbol(h)
				if alias != 0 {
					sym = alias
				}
				out = append(out, symSpan{sym: sym, start: offset + pad, end: offset + pad + sz})
				return
			}
			seq := p.aliasSeq(p.recMeta(h).productionID)
			structIdx := 0
			pos := offset + pad
			for _, ch := range p.children(h) {
				var a Symbol
				if !p.extra(ch) && structIdx < len(seq) {
					a = seq[structIdx]
				}
				walk(ch, pos, a)
				pos += p.padding(ch).bytes + p.size(ch).bytes
				if !p.extra(ch) {
					structIdx++
				}
			}
		}
		pos := uint32(0)
		for _, ch := range p.children(root) {
			walk(ch, pos, 0)
			pos += p.padding(ch).bytes + p.size(ch).bytes
		}
		return out
	}

	p := &Parser{t: tables}
	p.Store = newStoreCore().view()
	p.beginParse(true)
	baseArm := func() Handle {
		return p.newNode(hiddenRep, []Handle{
			p.newLeaf(tokEscape, Length{}, Length{bytes: 1, col: 1}, 0, 1, false, false, false),
			p.newLeaf(tokContent, Length{}, Length{bytes: 1, col: 1}, 0, 1, false, false, false),
		}, 1)
	}
	b0, b1, b2, b3 := baseArm(), baseArm(), baseArm(), baseArm()
	innerR := p.newNode(hiddenRep, []Handle{b1, b2}, 0)
	midR := p.newNode(hiddenRep, []Handle{b0, innerR}, 0)
	topR := p.newNode(hiddenRep, []Handle{midR, b3}, 0)
	root := p.newNode(visString, []Handle{topR}, 0)

	want := []symSpan{
		{sym: tokEscape, start: 0, end: 1},
		{sym: visContent, start: 1, end: 2},
		{sym: tokEscape, start: 2, end: 3},
		{sym: visContent, start: 3, end: 4},
		{sym: tokEscape, start: 4, end: 5},
		{sym: visContent, start: 5, end: 6},
		{sym: tokEscape, start: 6, end: 7},
		{sym: visContent, start: 7, end: 8},
	}
	if pre := collectVisible(p, root); !slices.Equal(pre, want) {
		t.Fatalf("pre-balance visible spans = %+v, want %+v", pre, want)
	}
	p.finished = root
	if !p.balance() {
		t.Fatal("balance() returned false")
	}
	got := collectVisible(p, root)
	if !slices.Equal(got, want) {
		t.Fatalf("post-balance visible spans = %+v, want %+v", got, want)
	}

	// Build a long nested mixed-depth chain T_k = R(R(B, T_{k-1}), B) so
	// balancing encounters the blocked aliased grandchild B at every outer level
	// and verify both walks stop retrying blocked rotations in O(n) attempts
	// while keeping all aliased spans intact.
	const chainPairs = 200
	runLongMixed := func(withProgress bool) {
		var ticks int
		q := &Parser{t: tables}
		if withProgress {
			q.progress = func(uint32, bool) bool {
				ticks++
				return false
			}
		}
		q.Store = newStoreCore().view()
		q.beginParse(true)
		arm := func() Handle {
			return q.newNode(hiddenRep, []Handle{
				q.newLeaf(tokEscape, Length{}, Length{bytes: 1, col: 1}, 0, 1, false, false, false),
				q.newLeaf(tokContent, Length{}, Length{bytes: 1, col: 1}, 0, 1, false, false, false),
			}, 1)
		}
		cur := arm()
		for i := 0; i < chainPairs; i++ {
			cur = q.newNode(hiddenRep, []Handle{arm(), cur}, 0)
			cur = q.newNode(hiddenRep, []Handle{cur, arm()}, 0)
		}
		r := q.newNode(visString, []Handle{cur}, 0)
		q.finished = r
		if !q.balance() {
			t.Fatalf("long mixed-depth balance(progress=%v) returned false", withProgress)
		}
		// Each outer R wrapper tries compressCount at most once (<= chainPairs+1,
		// not Theta(chainPairs log chainPairs) retries).
		if q.compressions > chainPairs+1 {
			t.Fatalf("progress=%v: compressions = %d, want <= %d (retried alias-blocked rotation)", withProgress, q.compressions, chainPairs+1)
		}
		if withProgress && ticks > (chainPairs*6+100)/10 {
			t.Fatalf("progress ticks = %d, expected bounded O(n) progress checks", ticks)
		}
		vis := collectVisible(q, r)
		wantCount := (2*chainPairs + 1) * 2
		if len(vis) != wantCount {
			t.Fatalf("progress=%v: visible leaf count = %d, want %d", withProgress, len(vis), wantCount)
		}
		for i := 0; i < len(vis); i++ {
			wantSym := tokEscape
			if i%2 == 1 {
				wantSym = visContent
			}
			if vis[i].sym != wantSym || vis[i].start != uint32(i) || vis[i].end != uint32(i+1) {
				t.Fatalf("progress=%v: vis[%d] = %+v, want sym=%d [%d,%d)", withProgress, i, vis[i], wantSym, i, i+1)
			}
		}
	}
	runLongMixed(false)
	runLongMixed(true)
}

func TestBalanceFastWalkMatchesProgressWalkBelowAliasedRoot(t *testing.T) {
	// Put an aliased repeat root above an unaliased left-recursive chain and
	// confirm the fast path still visits and balances the unaliased child
	// subtree, matching the progress-callback walk.
	const (
		tokEscape  Symbol = 1
		tokContent Symbol = 2
		hiddenRep  Symbol = 3
		visString  Symbol = 4
		visContent Symbol = 5
	)
	meta := make([]SymbolMeta, 6)
	meta[tokEscape] = SymbolMeta{Visible: true, Named: true}
	meta[tokContent] = SymbolMeta{Visible: false, Named: false}
	meta[hiddenRep] = SymbolMeta{Visible: false, Named: false}
	meta[visString] = SymbolMeta{Visible: true, Named: true}
	meta[visContent] = SymbolMeta{Visible: true, Named: true}

	tables := &Tables{
		TokenCount: 3,
		StateCount: 2,
		Meta:       meta,
		Alias:      [][]Symbol{nil, {0, visContent}},
		Actions: []ActionEntry{
			{Actions: []Action{
				{Type: ActionReduce, Symbol: hiddenRep, ChildCount: 2, ProductionID: 1},
				{Type: ActionReduce, Symbol: hiddenRep, ChildCount: 2, ProductionID: 0},
			}},
		},
	}
	tables.Prepare()

	buildTree := func(p *Parser) (Handle, Handle) {
		leaf := func(sym Symbol) Handle {
			return p.newLeaf(sym, Length{}, Length{bytes: 1, col: 1}, 0, 1, false, false, false)
		}
		cur := p.newNode(hiddenRep, []Handle{leaf(tokEscape), leaf(tokEscape)}, 0)
		for i := 0; i < 6; i++ {
			cur = p.newNode(hiddenRep, []Handle{cur, leaf(tokEscape)}, 0)
		}
		top := p.newNode(hiddenRep, []Handle{cur, leaf(tokContent)}, 1)
		return p.newNode(visString, []Handle{top}, 0), cur
	}

	pFast := &Parser{t: tables}
	pFast.Store = newStoreCore().view()
	pFast.beginParse(true)
	fastRoot, fastChain := buildTree(pFast)
	preDepth := pFast.rec(fastChain).repeatDepth
	pFast.finished = fastRoot
	if !pFast.balance() {
		t.Fatal("fast-path balance() returned false")
	}

	pFull := &Parser{
		t:        tables,
		progress: func(uint32, bool) bool { return false },
	}
	pFull.Store = newStoreCore().view()
	pFull.beginParse(true)
	fullRoot, fullChain := buildTree(pFull)
	pFull.finished = fullRoot
	if !pFull.balance() {
		t.Fatal("progress-path balance() returned false")
	}

	if gotFast, gotFull := pFast.rec(fastChain).repeatDepth, pFull.rec(fullChain).repeatDepth; gotFast != gotFull || gotFast >= preDepth {
		t.Fatalf("post-balance unaliased child repeatDepth: fast=%d full=%d (pre=%d)", gotFast, gotFull, preDepth)
	}
	if got, want := pFast.compressions, pFull.compressions; got == 0 || got != want {
		t.Fatalf("compressions fast=%d full=%d, want equal non-zero compressions", got, want)
	}
}

func TestImmediateTokenAfterSkipDoesNotDisplaceZeroWidthFallback(t *testing.T) {
	const (
		symEnd      Symbol = 0
		tokFallback Symbol = 1
		tokImmA     Symbol = 2
		tokA        Symbol = 3
		ntS         Symbol = 4
	)

	makeTables := func(prepare bool) *Tables {
		tbl := &Tables{
			TokenCount:      4,
			StateCount:      5,
			InitialState:    1,
			DenseLimit:      5,
			ImmediateTokens: []bool{false, false, true, false},
			Meta: []SymbolMeta{
				{},
				{Visible: true, Named: true},
				{Visible: true, Named: true},
				{Visible: true, Named: true},
				{Visible: true, Named: true},
			},
			Names: []string{"end", "fallback", "imm_a", "a", "S"},
			LexStates: []LexDFAState{
				// 0: accepts 0-width fallback (prio 0), skips ' ' back to 0, matches immediate 'a' (prio 1000) -> 1
				{
					AcceptToken:    tokFallback,
					AcceptPriority: 0,
					Default:        -1,
					EOF:            -1,
					Trans: []LexTrans{
						{Lo: ' ', Hi: ' ', Next: 0, Skip: true},
						{Lo: 'a', Hi: 'a', Next: 1},
					},
				},
				// 1: immediate 'a'
				{
					AcceptToken:    tokImmA,
					AcceptPriority: 1000,
					Default:        -1,
					EOF:            -1,
				},
				// 2: post-fallback mode: skips ' ', matches ordinary 'a' -> 3, accepts EOF
				{
					AcceptEOF: true,
					Default:   -1,
					EOF:       -1,
					Trans: []LexTrans{
						{Lo: ' ', Hi: ' ', Next: 2, Skip: true},
						{Lo: 'a', Hi: 'a', Next: 3},
					},
				},
				// 3: ordinary 'a'
				{
					AcceptToken:    tokA,
					AcceptPriority: 0,
					Default:        -1,
					EOF:            -1,
				},
			},
			Actions: []ActionEntry{
				{}, // 0: empty
				{Actions: []Action{{Type: ActionShift, State: 2}}},                    // 1: fallback -> state 2
				{Actions: []Action{{Type: ActionShift, State: 4}}},                    // 2: a / imm_a -> state 4
				{Actions: []Action{{Type: ActionReduce, Symbol: ntS, ChildCount: 2}}}, // 3: S -> fallback a
				{Actions: []Action{{Type: ActionReduce, Symbol: ntS, ChildCount: 1}}}, // 4: S -> imm_a
				{Actions: []Action{{Type: ActionAccept}}},                             // 5: accept
				{Actions: []Action{{Type: ActionRecover}}},                            // 6: recover
			},
			Dense: [][]uint16{
				{6, 6, 6, 6, 0}, // state 0 (error)
				{0, 1, 2, 0, 3}, // state 1: fallback -> 2, imm_a -> 4, S -> goto 3
				{0, 0, 0, 2, 0}, // state 2: ordinary a -> 4
				{5, 0, 0, 0, 0}, // state 3: EOF -> Accept
				{3, 0, 0, 0, 0}, // state 4: EOF -> S -> fallback a (wait: imm_a path not exercised unless len=1)
			},
			LexModes: []LexMode{
				{Index: 0},
				{Index: 0},
				{Index: 2},
				{Index: 2},
				{Index: 2},
			},
		}
		if prepare {
			tbl.Prepare()
		}
		return tbl
	}

	// Verify parser behavior on " a" across prepared (scanDFA16), unprepared (scanDFA),
	// TableScan, and IncludedRanges (scanIncludedDFA).
	for _, tc := range []struct {
		name     string
		prepare  bool
		provider bool
		ranged   bool
	}{
		{name: "prepared_dfa16", prepare: true},
		{name: "unprepared_dfa32", prepare: false},
		{name: "prepared_tablescan", prepare: true, provider: true},
		{name: "included_ranges", prepare: true, ranged: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tbl := makeTables(tc.prepare)
			p, err := NewParser(Config{Tables: tbl})
			if err != nil {
				t.Fatalf("NewParser: %v", err)
			}
			src := []byte(" a")
			var (
				tree *Tree
				stop string
			)
			if tc.provider {
				tree, stop = p.ParseWithScan(src, nil, NewTableScan(tbl, src))
			} else if tc.ranged {
				tree, stop = p.ParseWithIncludedScan(src, nil, []Range{{StartByte: 0, EndByte: uint32(len(src)), EndCol: uint32(len(src))}}, NewTableScan(tbl, src))
			} else {
				tree, stop = p.Parse(src)
			}
			if stop != "" || tree == nil {
				t.Fatalf("Parse(\" a\") failed: stop=%q", stop)
			}
			defer tree.Release()
			r := tree.Reader()
			if got := r.errorCost(tree.Root()); got != 0 {
				t.Fatalf("Parse(\" a\") errorCost = %d, want 0", got)
			}
			if got := p.RootEnd(tree); got != 2 {
				t.Fatalf("Parse(\" a\") root end = %d, want 2", got)
			}
			if got := r.VisibleChildCount(tree.Root()); got != 2 {
				t.Fatalf("Parse(\" a\") VisibleChildCount = %d, want 2 (fallback + a)", got)
			}
		})
	}

	// Verify followedWS == true (extra whitespace leaf precedes start byte) also
	// prevents an immediate token at start from displacing a 0-width fallback.
	t.Run("followed_whitespace_extra_leaf", func(t *testing.T) {
		const (
			tokWS Symbol = 5
		)
		tbl := makeTables(false)
		tbl.TokenCount = 5
		tbl.ImmediateTokens = []bool{false, false, true, false, false}
		// Keep nonterminal ntS after tokWS by shifting S index or appending tokWS as extra.
		tbl.Actions = append(tbl.Actions,
			ActionEntry{Actions: []Action{{Type: ActionShift, State: 0, Extra: true}}}, // 7: extra ws
		)
		// Add an extra column in Dense for sym 5? Simpler: check scanDFAWithImmediate and
		// scanDFA16WithImmediate directly for disallowImmediate=true on "a".
		ascii32 := BuildLexAscii(tbl.LexStates)
		flatStates, flatTrans := flattenLexStates(tbl.LexStates)
		ascii16 := BuildLexAscii16(tbl.LexStates)
		var out32, out16, outInc Token
		var fail [2]Length
		if !scanDFAWithImmediate(tbl.LexStates, ascii32, []byte("a"), 0, 0, 0, 0, tbl.ImmediateTokens, true, &out32, &fail) || out32.Symbol != tokFallback || out32.StartByte != 0 || out32.EndByte != 0 {
			t.Fatalf("scanDFAWithImmediate(disallowImmediate=true) = %+v, want tokFallback [0,0)", out32)
		}
		if !scanDFA16WithImmediate(flatStates, flatTrans, ascii16, []byte("a"), 0, 0, 0, 0, tbl.ImmediateTokens, true, &out16, &fail) || out16.Symbol != tokFallback || out16.StartByte != 0 || out16.EndByte != 0 {
			t.Fatalf("scanDFA16WithImmediate(disallowImmediate=true) = %+v, want tokFallback [0,0)", out16)
		}
		cur := newIncludedCursor([]byte("a"), []Range{{StartByte: 0, EndByte: 1, EndCol: 1}}, Length{})
		if ok, _ := scanIncludedDFAWithImmediate(tbl.LexStates, ascii32, ascii16, &cur, 0, 0, tbl.ImmediateTokens, true, &outInc, &fail); !ok || outInc.Symbol != tokFallback || outInc.StartByte != 0 || outInc.EndByte != 0 {
			t.Fatalf("scanIncludedDFAWithImmediate(disallowImmediate=true) = (%t, %+v), want (true, tokFallback [0,0))", ok, outInc)
		}
		// Without followedWS and without skip, "a" still matches the immediate token.
		if !scanDFAWithImmediate(tbl.LexStates, ascii32, []byte("a"), 0, 0, 0, 0, tbl.ImmediateTokens, false, &out32, &fail) || out32.Symbol != tokImmA || out32.StartByte != 0 || out32.EndByte != 1 {
			t.Fatalf("scanDFAWithImmediate(disallowImmediate=false) = %+v, want tokImmA [0,1)", out32)
		}
		_ = tokWS
	})
}

func TestImmediateTokenAfterIncludedRangeGapDoesNotDisplaceZeroWidthFallback(t *testing.T) {
	// Parse "x.a" with disjoint ranges [0,1) and [2,3). After shifting 'x' at
	// byte 1, newIncludedCursor advances to byte 2. A lower-priority immediate
	// 'a' at byte 2 must not displace the 0-width fallback at [1,1).
	const (
		symEnd      Symbol = 0
		tokX        Symbol = 1
		tokFallback Symbol = 2
		tokImmA     Symbol = 3
		tokA        Symbol = 4
		ntS         Symbol = 5
	)
	tbl := &Tables{
		TokenCount:      5,
		StateCount:      6,
		InitialState:    1,
		DenseLimit:      6,
		ImmediateTokens: []bool{false, false, false, true, false},
		Meta: []SymbolMeta{
			{},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
		},
		Names: []string{"end", "x", "fallback", "imm_a", "a", "S"},
		LexStates: []LexDFAState{
			// 0: initial 'x' mode
			{
				AcceptEOF: true, Default: -1, EOF: -1,
				Trans: []LexTrans{{Lo: 'x', Hi: 'x', Next: 1}},
			},
			// 1: accepts 'x'
			{AcceptToken: tokX, Default: -1, EOF: -1},
			// 2: post-'x' mode: accepts 0-width fallback (prio 0) and immediate 'a' (prio 1000)
			{
				AcceptToken: tokFallback, AcceptPriority: 0, Default: -1, EOF: -1,
				Trans: []LexTrans{{Lo: 'a', Hi: 'a', Next: 3}},
			},
			// 3: immediate 'a'
			{AcceptToken: tokImmA, AcceptPriority: 1000, Default: -1, EOF: -1},
			// 4: post-fallback mode: accepts ordinary 'a' and EOF
			{
				AcceptEOF: true, Default: -1, EOF: -1,
				Trans: []LexTrans{{Lo: 'a', Hi: 'a', Next: 5}},
			},
			// 5: ordinary 'a'
			{AcceptToken: tokA, Default: -1, EOF: -1},
		},
		Actions: []ActionEntry{
			{}, // 0
			{Actions: []Action{{Type: ActionShift, State: 2}}},                    // 1: x -> 2
			{Actions: []Action{{Type: ActionShift, State: 3}}},                    // 2: fallback -> 3
			{Actions: []Action{{Type: ActionShift, State: 4}}},                    // 3: a -> 4
			{Actions: []Action{{Type: ActionReduce, Symbol: ntS, ChildCount: 3}}}, // 4: S -> x fallback a
			{Actions: []Action{{Type: ActionAccept}}},                             // 5: accept
			{Actions: []Action{{Type: ActionRecover}}},                            // 6: recover
		},
		Dense: [][]uint16{
			{6, 6, 6, 6, 6, 0}, // state 0 (error)
			{0, 1, 0, 0, 0, 5}, // state 1: x -> 2, S -> goto 5
			{0, 0, 2, 0, 0, 0}, // state 2: fallback -> 3 (imm_a invalid here)
			{0, 0, 0, 0, 3, 0}, // state 3: a -> 4
			{4, 0, 0, 0, 0, 0}, // state 4: EOF -> S
			{5, 0, 0, 0, 0, 0}, // state 5: EOF -> accept
		},
		LexModes: []LexMode{
			{Index: 0},
			{Index: 0},
			{Index: 2},
			{Index: 4},
			{Index: 4},
			{Index: 4},
		},
	}
	tbl.Prepare()

	src := []byte("x.a")
	ranges := []Range{
		{StartByte: 0, EndByte: 1, EndCol: 1},
		{StartByte: 2, EndByte: 3, StartCol: 2, EndCol: 3},
	}
	for _, useTableScan := range []bool{false, true} {
		name := "native_included"
		if useTableScan {
			name = "tablescan_included"
		}
		t.Run(name, func(t *testing.T) {
			p, err := NewParser(Config{Tables: tbl})
			if err != nil {
				t.Fatalf("NewParser: %v", err)
			}
			var (
				tree *Tree
				stop string
			)
			if useTableScan {
				tree, stop = p.ParseWithIncludedScan(src, nil, ranges, NewTableScan(tbl, src))
			} else {
				tree, stop = p.ParseIncluded(src, ranges)
			}
			if stop != "" || tree == nil {
				t.Fatalf("ParseIncluded failed: stop=%q", stop)
			}
			defer tree.Release()
			r := tree.Reader()
			if got := r.errorCost(tree.Root()); got != 0 {
				t.Fatalf("ParseIncluded errorCost = %d, want 0", got)
			}
			if got := p.RootEnd(tree); got != 3 {
				t.Fatalf("ParseIncluded root end = %d, want 3", got)
			}
			if got := r.VisibleChildCount(tree.Root()); got != 3 {
				t.Fatalf("ParseIncluded VisibleChildCount = %d, want 3", got)
			}
		})
	}
}

func TestImmediateTokenAfterIncludedRangeGapUsesAfterWhitespaceMode(t *testing.T) {
	// Parse "x.a" and "x.b" with disjoint ranges [0,1) and [2,3) when the
	// post-'x' lex mode has an AfterWhitespaceLexState. On "x.a", the range
	// gap triggers the alternate mode, selecting ordinary 'a' instead of the
	// 0-width fallback. On "x.b", the alternate mode finds no consuming token,
	// so the original 0-width fallback survives and allows 'b'.
	const (
		symEnd      Symbol = 0
		tokX        Symbol = 1
		tokFallback Symbol = 2
		tokImmA     Symbol = 3
		tokA        Symbol = 4
		tokB        Symbol = 5
		ntS         Symbol = 6
	)
	tbl := &Tables{
		TokenCount:      6,
		StateCount:      7,
		InitialState:    1,
		DenseLimit:      7,
		ImmediateTokens: []bool{false, false, false, true, false, false},
		Meta: []SymbolMeta{
			{},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
		},
		Names: []string{"end", "x", "fallback", "imm_a", "a", "b", "S"},
		LexStates: []LexDFAState{
			// 0: initial 'x' mode
			{
				AcceptEOF: true, Default: -1, EOF: -1,
				Trans: []LexTrans{{Lo: 'x', Hi: 'x', Next: 1}},
			},
			// 1: accepts 'x'
			{AcceptToken: tokX, Default: -1, EOF: -1},
			// 2: before-whitespace post-'x' mode: accepts fallback (prio 0) and immediate 'a' (prio 0)
			{
				AcceptToken: tokFallback, AcceptPriority: 0, Default: -1, EOF: -1,
				Trans: []LexTrans{{Lo: 'a', Hi: 'a', Next: 3}},
			},
			// 3: immediate 'a'
			{AcceptToken: tokImmA, AcceptPriority: 0, Default: -1, EOF: -1},
			// 4: after-whitespace mode: matches ordinary 'a' (and EOF)
			{
				AcceptEOF: true, Default: -1, EOF: -1,
				Trans: []LexTrans{{Lo: 'a', Hi: 'a', Next: 5}},
			},
			// 5: ordinary 'a'
			{AcceptToken: tokA, Default: -1, EOF: -1},
			// 6: post-fallback mode: matches ordinary 'b' (and EOF)
			{
				AcceptEOF: true, Default: -1, EOF: -1,
				Trans: []LexTrans{{Lo: 'b', Hi: 'b', Next: 7}},
			},
			// 7: ordinary 'b'
			{AcceptToken: tokB, Default: -1, EOF: -1},
		},
		Actions: []ActionEntry{
			{}, // 0
			{Actions: []Action{{Type: ActionShift, State: 2}}},                    // 1: x -> 2
			{Actions: []Action{{Type: ActionShift, State: 3}}},                    // 2: fallback -> 3
			{Actions: []Action{{Type: ActionShift, State: 4}}},                    // 3: a -> 4
			{Actions: []Action{{Type: ActionShift, State: 5}}},                    // 4: b -> 5
			{Actions: []Action{{Type: ActionReduce, Symbol: ntS, ChildCount: 2}}}, // 5: S -> x a
			{Actions: []Action{{Type: ActionReduce, Symbol: ntS, ChildCount: 3}}}, // 6: S -> x fallback b
			{Actions: []Action{{Type: ActionAccept}}},                             // 7: accept
			{Actions: []Action{{Type: ActionRecover}}},                            // 8: recover
		},
		Dense: [][]uint16{
			{8, 8, 8, 8, 8, 8, 0}, // state 0 (error)
			{0, 1, 0, 0, 0, 0, 6}, // state 1: x -> 2, S -> goto 6
			{0, 0, 2, 0, 3, 0, 0}, // state 2: fallback -> 3, a -> 4
			{0, 0, 0, 0, 0, 4, 0}, // state 3: b -> 5
			{5, 0, 0, 0, 0, 0, 0}, // state 4: EOF -> S (2 children: x, a)
			{6, 0, 0, 0, 0, 0, 0}, // state 5: EOF -> S (3 children: x, fallback, b)
			{7, 0, 0, 0, 0, 0, 0}, // state 6: EOF -> accept
		},
		LexModes: []LexMode{
			{Index: 0},
			{Index: 0},
			{Index: 2, AfterWhitespaceLexState: 4},
			{Index: 6},
			{Index: 4},
			{Index: 4},
			{Index: 4},
		},
	}
	tbl.Prepare()

	ranges := []Range{
		{StartByte: 0, EndByte: 1, EndCol: 1},
		{StartByte: 2, EndByte: 3, StartCol: 2, EndCol: 3},
	}
	cases := []struct {
		name    string
		src     []byte
		wantVis uint32
	}{
		{name: "alternate_mode_consumes_a", src: []byte("x.a"), wantVis: 2},
		{name: "fallback_survives_when_alternate_misses", src: []byte("x.b"), wantVis: 3},
	}
	for _, tc := range cases {
		for _, useTableScan := range []bool{false, true} {
			route := "native_included"
			if useTableScan {
				route = "tablescan_included"
			}
			t.Run(tc.name+"/"+route, func(t *testing.T) {
				p, err := NewParser(Config{Tables: tbl})
				if err != nil {
					t.Fatalf("NewParser: %v", err)
				}
				var (
					tree *Tree
					stop string
				)
				if useTableScan {
					tree, stop = p.ParseWithIncludedScan(tc.src, nil, ranges, NewTableScan(tbl, tc.src))
				} else {
					tree, stop = p.ParseIncluded(tc.src, ranges)
				}
				if stop != "" || tree == nil {
					t.Fatalf("ParseIncluded(%q) failed: stop=%q", tc.src, stop)
				}
				defer tree.Release()
				r := tree.Reader()
				if got := r.errorCost(tree.Root()); got != 0 {
					t.Fatalf("ParseIncluded(%q) errorCost = %d, want 0", tc.src, got)
				}
				if got := p.RootEnd(tree); got != 3 {
					t.Fatalf("ParseIncluded(%q) root end = %d, want 3", tc.src, got)
				}
				if got := r.VisibleChildCount(tree.Root()); got != tc.wantVis {
					t.Fatalf("ParseIncluded(%q) VisibleChildCount = %d, want %d", tc.src, got, tc.wantVis)
				}
			})
		}
	}
}

func TestPrepareActionsPreservesTerminalGotoParity(t *testing.T) {
	newTables := func() *Tables {
		return &Tables{
			TokenCount:   4,
			StateCount:   2,
			InitialState: 1,
			DenseLimit:   2,
			Dense: [][]uint16{
				{0, 0, 0, 0},
				{0, 1, 2, 3},
			},
			Actions: []ActionEntry{
				{},
				{Actions: []Action{{Type: ActionShift, State: 10}, {Type: ActionReduce, Symbol: 4, ChildCount: 1}}},
				{Actions: []Action{{Type: ActionShift, State: 11}, {Type: ActionShift, State: 12}, {Type: ActionReduce, Symbol: 4, ChildCount: 1}}},
				{Actions: []Action{{Type: ActionReduce, Symbol: 4, ChildCount: 1}, {Type: ActionShift, State: 13}, {Type: ActionReduce, Symbol: 5, ChildCount: 2}}},
			},
		}
	}

	unprepared := newTables()
	prepared := newTables()
	prepared.Prepare()

	check := func(stage string) {
		t.Helper()
		for sym := Symbol(0); sym < Symbol(unprepared.TokenCount); sym++ {
			want := unprepared.Goto(1, sym)
			got := prepared.Goto(1, sym)
			if got != want {
				t.Fatalf("%s: Goto(1, %d) = %d, want %d", stage, sym, got, want)
			}
		}
	}
	if got := unprepared.Goto(1, 1); got != 10 {
		t.Fatalf("unprepared Goto(1, 1) = %d, want 10", got)
	}

	check("after first Prepare")
	if prepared.Actions[1].Actions[0].Type != ActionReduce || prepared.Actions[1].Actions[1].Type != ActionShift {
		t.Fatalf("Actions[1] not reordered to [Reduce, Shift]: %+v", prepared.Actions[1].Actions)
	}
	if prepared.Actions[2].Actions[0].Type != ActionShift || prepared.Actions[2].Actions[0].State != 11 {
		t.Fatalf("multi-shift Actions[2] order changed unexpectedly: %+v", prepared.Actions[2].Actions)
	}

	// Second Prepare must be idempotent and preserve OrigFirstShiftState.
	prepared.Prepare()
	check("after second Prepare")

	// A prepared table that is written as JSON and read back (the golden
	// fixtures of cgo_harness, ccoretest.Read) must keep the same targets.
	raw, err := json.Marshal(prepared)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	prepared = new(Tables)
	if err := json.Unmarshal(raw, prepared); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	check("after JSON round trip")
	prepared.Prepare()
	check("after JSON round trip and Prepare")

	// A table that prepareActions does not reorder writes no extra field.
	plain := &Tables{Actions: []ActionEntry{{Actions: []Action{{Type: ActionShift, State: 10}}}}}
	plain.Prepare()
	plainRaw, err := json.Marshal(plain.Actions)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if strings.Contains(string(plainRaw), "OrigFirst") {
		t.Fatalf("an entry that was not reordered wrote first-shift fields: %s", plainRaw)
	}
}

func TestPrepareActionsPreservesMultiShiftFirstBranchBudget(t *testing.T) {
	// Entry has two consuming shifts followed by ten empty reductions whose
	// distinct goto states prevent stack merging and exhaust versionCap (6) +
	// maxVersionOverflow (4). The first shift is the only valid path and must
	// not be moved behind the reductions where the fork check drops it.
	const (
		symEnd        Symbol = 0
		tokA          Symbol = 1
		ntRoot        Symbol = 2
		ntBase        Symbol = 3 // ntBase + 0..9 map to states 5..14
		numRed               = 10
		stateGood            = 2
		stateDone            = 3
		stateDead            = 4
		firstRedState        = 5
		totalStates          = firstRedState + numRed // 15
		symCount             = int(ntBase) + numRed   // 13
	)

	meta := make([]SymbolMeta, symCount)
	names := make([]string, symCount)
	meta[tokA] = SymbolMeta{Visible: true, Named: true}
	meta[ntRoot] = SymbolMeta{Visible: true, Named: true}
	names[0], names[tokA], names[ntRoot] = "end", "a", "root"
	for i := 0; i < numRed; i++ {
		names[int(ntBase)+i] = "empty_nt"
	}

	// Action indices:
	// 0: empty
	// 1: multi-shift + 10 empty reductions
	// 2: accept on EOF
	// 3: reduce ntRoot(1) -> a
	// 4..13: goto indices -> nonterminal goto target states 5..14
	multiActs := []Action{
		{Type: ActionShift, State: stateGood},
		{Type: ActionShift, State: stateDead},
	}
	for i := 0; i < numRed; i++ {
		multiActs = append(multiActs, Action{Type: ActionReduce, Symbol: ntBase + Symbol(i), ChildCount: 0})
	}
	actions := []ActionEntry{
		{},
		{Actions: multiActs},
		{Actions: []Action{{Type: ActionAccept}}},
		{Actions: []Action{{Type: ActionReduce, Symbol: ntRoot, ChildCount: 1}}},
		{Actions: []Action{{Type: ActionRecover}}},
	}

	dense := make([][]uint16, totalStates)
	for s := range dense {
		dense[s] = make([]uint16, symCount)
	}
	dense[0][symEnd] = 4
	dense[0][tokA] = 4

	// state 1 (start): on tokA -> multi-action 1; on ntRoot -> goto stateDone (3);
	// on ntBase+i -> goto firstRedState+i (5..14).
	dense[1][tokA] = 1
	dense[1][ntRoot] = stateDone
	for i := 0; i < numRed; i++ {
		dense[1][int(ntBase)+i] = uint16(firstRedState + i)
	}
	// stateGood (2): on EOF -> reduce ntRoot (action 3)
	dense[stateGood][symEnd] = 3
	// stateDone (3): on EOF -> accept (action 2)
	dense[stateDone][symEnd] = 2
	// stateDead (4) and firstRedState..totalStates-1: empty rows -> halt on lookahead

	lexModes := make([]LexMode, totalStates)

	tbl := &Tables{
		TokenCount:   2,
		StateCount:   totalStates,
		InitialState: 1,
		DenseLimit:   totalStates,
		Meta:         meta,
		Names:        names,
		LexStates: []LexDFAState{
			{
				AcceptEOF: true, Default: -1, EOF: -1,
				Trans: []LexTrans{{Lo: 'a', Hi: 'a', Next: 1}},
			},
			{
				Default: -1, EOF: -1, AcceptToken: tokA,
			},
		},
		Actions:  actions,
		Dense:    dense,
		LexModes: lexModes,
	}
	tbl.Prepare()

	if tbl.Actions[1].Actions[0].Type != ActionShift || tbl.Actions[1].Actions[0].State != stateGood {
		t.Fatalf("multi-shift action entry was reordered: first=%+v", tbl.Actions[1].Actions[0])
	}

	p, err := NewParser(Config{Tables: tbl})
	if err != nil {
		t.Fatalf("NewParser: %v", err)
	}
	tree, stop := p.Parse([]byte("a"))
	if stop != "" || tree == nil {
		t.Fatalf("Parse(\"a\") failed: stop=%q", stop)
	}
	defer tree.Release()
	if got := tree.Reader().errorCost(tree.Root()); got != 0 {
		t.Fatalf("Parse(\"a\") errorCost = %d, want 0 (first shift branch dropped)", got)
	}
	if got := p.RootEnd(tree); got != 1 {
		t.Fatalf("Parse(\"a\") root end = %d, want 1", got)
	}
}

// TestImmediateTokenAfterSkipUsesAfterWhitespaceMode covers a main lex mode
// whose start state accepts a 0-width fallback and whose skip transition
// leaves that state, so the fallback keeps its start at the scan position.
// On " a" the scan drops the immediate 'a' matched after the skipped space;
// that drop must still send the lexer to the configured
// AfterWhitespaceLexState, which matches the ordinary 'a'. On " b" the main
// scan drops no token, so the 0-width fallback survives and allows 'b'.
func TestImmediateTokenAfterSkipUsesAfterWhitespaceMode(t *testing.T) {
	const (
		symEnd      Symbol = 0
		tokFallback Symbol = 1
		tokImmA     Symbol = 2
		tokA        Symbol = 3
		tokB        Symbol = 4
		ntS         Symbol = 5
	)
	_ = symEnd
	makeTables := func(prepare bool) *Tables {
		tbl := &Tables{
			TokenCount:      5,
			StateCount:      7,
			InitialState:    1,
			DenseLimit:      7,
			ImmediateTokens: []bool{false, false, true, false, false},
			Meta: []SymbolMeta{
				{},
				{Visible: true, Named: true},
				{Visible: true, Named: true},
				{Visible: true, Named: true},
				{Visible: true, Named: true},
				{Visible: true, Named: true},
			},
			Names: []string{"end", "fallback", "imm_a", "a", "b", "S"},
			LexStates: []LexDFAState{
				// 0: main mode: accepts the 0-width fallback, skips ' ' to the
				// non-accepting state 1, matches immediate 'a' -> 2
				{
					AcceptToken: tokFallback, AcceptPriority: 0, Default: -1, EOF: -1,
					Trans: []LexTrans{
						{Lo: ' ', Hi: ' ', Next: 1, Skip: true},
						{Lo: 'a', Hi: 'a', Next: 2},
					},
				},
				// 1: after a skipped ' ': accepts nothing, matches immediate 'a' -> 2
				{
					Default: -1, EOF: -1,
					Trans: []LexTrans{
						{Lo: ' ', Hi: ' ', Next: 1, Skip: true},
						{Lo: 'a', Hi: 'a', Next: 2},
					},
				},
				// 2: immediate 'a', same priority as the fallback
				{AcceptToken: tokImmA, AcceptPriority: 0, Default: -1, EOF: -1},
				// 3: after-whitespace mode: skips ' ', matches ordinary 'a' -> 4 (and EOF)
				{
					AcceptEOF: true, Default: -1, EOF: -1,
					Trans: []LexTrans{
						{Lo: ' ', Hi: ' ', Next: 3, Skip: true},
						{Lo: 'a', Hi: 'a', Next: 4},
					},
				},
				// 4: ordinary 'a'
				{AcceptToken: tokA, Default: -1, EOF: -1},
				// 5: post-fallback mode: skips ' ', matches ordinary 'b' -> 6 (and EOF)
				{
					AcceptEOF: true, Default: -1, EOF: -1,
					Trans: []LexTrans{
						{Lo: ' ', Hi: ' ', Next: 5, Skip: true},
						{Lo: 'b', Hi: 'b', Next: 6},
					},
				},
				// 6: ordinary 'b'
				{AcceptToken: tokB, Default: -1, EOF: -1},
			},
			Actions: []ActionEntry{
				{}, // 0
				{Actions: []Action{{Type: ActionShift, State: 2}}},                    // 1: fallback -> 2
				{Actions: []Action{{Type: ActionShift, State: 3}}},                    // 2: a / imm_a -> 3
				{Actions: []Action{{Type: ActionShift, State: 4}}},                    // 3: b -> 4
				{Actions: []Action{{Type: ActionReduce, Symbol: ntS, ChildCount: 1}}}, // 4: S -> a
				{Actions: []Action{{Type: ActionReduce, Symbol: ntS, ChildCount: 2}}}, // 5: S -> fallback b
				{Actions: []Action{{Type: ActionAccept}}},                             // 6: accept
				{Actions: []Action{{Type: ActionRecover}}},                            // 7: recover
			},
			Dense: [][]uint16{
				{7, 7, 7, 7, 7, 0}, // state 0 (error)
				{0, 1, 2, 2, 0, 5}, // state 1: fallback -> 2, imm_a / a -> 3, S -> goto 5
				{0, 0, 0, 0, 3, 0}, // state 2: b -> 4
				{4, 0, 0, 0, 0, 0}, // state 3: EOF -> S (1 child: a)
				{5, 0, 0, 0, 0, 0}, // state 4: EOF -> S (2 children: fallback, b)
				{6, 0, 0, 0, 0, 0}, // state 5: EOF -> accept
				{0, 0, 0, 0, 0, 0}, // state 6 (unused)
			},
			// State 0 (error recovery) lexes with mode 3, which accepts no
			// 0-width token, so a failing parse still ends.
			LexModes: []LexMode{
				{Index: 3},
				{Index: 0, AfterWhitespaceLexState: 3},
				{Index: 5},
				{Index: 3},
				{Index: 3},
				{Index: 3},
				{Index: 3},
			},
		}
		if prepare {
			tbl.Prepare()
		}
		return tbl
	}

	cases := []struct {
		name    string
		src     string
		wantVis uint32
		errorOK bool
	}{
		{name: "empty_input_ends", src: "", errorOK: true},
		{name: "alternate_mode_consumes_a", src: " a", wantVis: 1},
		{name: "alternate_mode_consumes_a_after_two_spaces", src: "  a", wantVis: 1},
		{name: "fallback_survives_when_alternate_misses", src: " b", wantVis: 2},
		{name: "immediate_a_without_skip", src: "a", wantVis: 1},
	}
	routes := []struct {
		name     string
		prepare  bool
		provider bool
		ranged   bool
	}{
		{name: "prepared_dfa16", prepare: true},
		{name: "unprepared_dfa32"},
		{name: "prepared_tablescan", prepare: true, provider: true},
		{name: "native_included", prepare: true, ranged: true},
		{name: "tablescan_included", prepare: true, provider: true, ranged: true},
	}
	for _, tc := range cases {
		for _, route := range routes {
			t.Run(tc.name+"/"+route.name, func(t *testing.T) {
				tbl := makeTables(route.prepare)
				p, err := NewParser(Config{Tables: tbl})
				if err != nil {
					t.Fatalf("NewParser: %v", err)
				}
				src := []byte(tc.src)
				whole := []Range{{StartByte: 0, EndByte: uint32(len(src)), EndCol: uint32(len(src))}}
				var (
					tree *Tree
					stop string
				)
				done := make(chan struct{})
				go func() {
					defer close(done)
					switch {
					case route.ranged && route.provider:
						tree, stop = p.ParseWithIncludedScan(src, nil, whole, NewTableScan(tbl, src))
					case route.ranged:
						tree, stop = p.ParseIncluded(src, whole)
					case route.provider:
						tree, stop = p.ParseWithScan(src, nil, NewTableScan(tbl, src))
					default:
						tree, stop = p.Parse(src)
					}
				}()
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Fatalf("parse(%q) did not end within 5s", tc.src)
				}
				if tc.errorOK {
					// Empty input is not in the language. The parse must end.
					if tree != nil {
						tree.Release()
					}
					return
				}
				if stop != "" || tree == nil {
					t.Fatalf("parse(%q) failed: stop=%q", tc.src, stop)
				}
				defer tree.Release()
				r := tree.Reader()
				if got := r.errorCost(tree.Root()); got != 0 {
					t.Fatalf("parse(%q) errorCost = %d, want 0", tc.src, got)
				}
				if got := p.RootEnd(tree); got != uint32(len(src)) {
					t.Fatalf("parse(%q) root end = %d, want %d", tc.src, got, len(src))
				}
				if got := r.VisibleChildCount(tree.Root()); got != tc.wantVis {
					t.Fatalf("parse(%q) VisibleChildCount = %d, want %d", tc.src, got, tc.wantVis)
				}
			})
		}
	}
}

// A1-01: an edit that changes a preceding extra from "." to " " (or back)
// changes whether the following token follows whitespace, so a fresh parse
// lexes it with a different automaton (immediate I versus ordinary A). The
// unchanged following leaf must not be reused across such an edit.
func TestIncrementalWhitespaceExtraChangesFollowingLexMode(t *testing.T) {
	const (
		symX    Symbol = 1
		symImm  Symbol = 2
		symOrd  Symbol = 3
		symRoot Symbol = 4
	)
	makeTables := func(layout bool) *Tables {
		tbl := &Tables{
			TokenCount:   4,
			StateCount:   4,
			InitialState: 1,
			DenseLimit:   4,
			Meta: []SymbolMeta{
				{},
				{Visible: true, Named: true},
				{Visible: true, Named: true},
				{Visible: true, Named: true},
				{Visible: true, Named: true},
			},
			Names: []string{"end", "x", "imm_a", "a", "root"},
			Actions: []ActionEntry{
				{},
				{Actions: []Action{{Type: ActionShift, State: 1, Extra: true}}},           // 1: shift X as extra
				{Actions: []Action{{Type: ActionShift, State: 2}}},                        // 2: shift I/A -> 2
				{Actions: []Action{{Type: ActionReduce, Symbol: symRoot, ChildCount: 1}}}, // 3: root -> token
				{Actions: []Action{{Type: ActionAccept}}},                                 // 4: accept
				{Actions: []Action{{Type: ActionRecover}}},                                // 5: recover
			},
			Dense: [][]uint16{
				{5, 5, 5, 5, 0}, // state 0 (error)
				{0, 1, 2, 2, 3}, // state 1: X extra, I/A -> 2, root -> 3
				{3, 0, 0, 0, 0}, // state 2: EOF -> reduce root
				{4, 0, 0, 0, 0}, // state 3: EOF -> accept
			},
			LexModes: []LexMode{
				{Index: 0},
				{Index: 0, AfterWhitespaceLexState: 3},
				{Index: 0},
				{Index: 0},
			},
			LexStates: []LexDFAState{
				// 0: ordinary: '.' and ' ' are the one-byte extra X, 'a' is immediate I.
				{AcceptEOF: true, Default: -1, EOF: -1, Trans: []LexTrans{
					{Lo: '.', Hi: '.', Next: 1},
					{Lo: ' ', Hi: ' ', Next: 1},
					{Lo: 'a', Hi: 'a', Next: 2},
				}},
				{AcceptToken: symX, Default: -1, EOF: -1},
				{AcceptToken: symImm, Default: -1, EOF: -1},
				// 3: after-whitespace: 'a' is ordinary A.
				{AcceptEOF: true, Default: -1, EOF: -1, Trans: []LexTrans{
					{Lo: 'a', Hi: 'a', Next: 4},
				}},
				{AcceptToken: symOrd, Default: -1, EOF: -1},
			},
		}
		if layout {
			tbl.ImmediateTokens = []bool{false, false, true, false}
		} else {
			tbl.LexModes[1].AfterWhitespaceLexState = 0
		}
		tbl.Prepare()
		return tbl
	}

	contains := func(tree *Tree, tbl *Tables, want Symbol) bool {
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

	runTestWithTimeout(t, 5*time.Second, func() {
		for _, layout := range []bool{true, false} {
			tbl := makeTables(layout)
			for _, tc := range []struct {
				from, to string
				wantSym  Symbol
			}{
				{".a", " a", symOrd},
				{" a", ".a", symImm},
			} {
				want := tc.wantSym
				if !layout {
					want = symImm
				}
				for _, shortcut := range []bool{false, true} {
					p, err := NewParser(Config{Tables: tbl})
					if err != nil {
						t.Fatalf("NewParser: %v", err)
					}
					p.SetShortcut(shortcut)
					old, stop := p.Parse([]byte(tc.from))
					if stop != "" || old == nil {
						t.Fatalf("layout=%v %q shortcut=%v: original parse stop=%q tree=%v", layout, tc.from, shortcut, stop, old)
					}
					if got := old.Reader().errorCost(old.Root()); got != 0 {
						t.Fatalf("layout=%v %q: original errorCost=%d, want 0", layout, tc.from, got)
					}
					old.Edit(Edit{StartByte: 0, OldEndByte: 1, NewEndByte: 1, OldEndCol: 1, NewEndCol: 1})
					incr, stop := p.ParseWith([]byte(tc.to), old)
					if stop != "" || incr == nil {
						t.Fatalf("layout=%v %q->%q shortcut=%v: incremental stop=%q tree=%v", layout, tc.from, tc.to, shortcut, stop, incr)
					}
					fp, err := NewParser(Config{Tables: tbl})
					if err != nil {
						t.Fatalf("NewParser(fresh): %v", err)
					}
					fresh, stop := fp.Parse([]byte(tc.to))
					if stop != "" || fresh == nil {
						t.Fatalf("layout=%v %q shortcut=%v: fresh stop=%q tree=%v", layout, tc.to, shortcut, stop, fresh)
					}
					if got := incr.Reader().errorCost(incr.Root()); got != 0 {
						t.Fatalf("layout=%v %q->%q shortcut=%v: incremental errorCost=%d, want 0", layout, tc.from, tc.to, shortcut, got)
					}
					if !contains(incr, tbl, want) {
						t.Fatalf("layout=%v %q->%q shortcut=%v: incremental tree lacks expected token sym=%d (digest %s vs fresh %s)", layout, tc.from, tc.to, shortcut, want, p.Digest(incr), fp.Digest(fresh))
					}
					if d1, d2 := p.Digest(incr), fp.Digest(fresh); d1 != d2 {
						t.Fatalf("layout=%v %q->%q shortcut=%v: incremental digest %s != fresh %s", layout, tc.from, tc.to, shortcut, d1, d2)
					}
					h1, n1 := p.Records(incr, nil)
					h2, n2 := fp.Records(fresh, nil)
					if n1 == 0 || h1 == 0 || h1 != h2 || n1 != n2 {
						t.Fatalf("layout=%v %q->%q shortcut=%v: incremental Records=(%x,%d) fresh=(%x,%d)", layout, tc.from, tc.to, shortcut, h1, n1, h2, n2)
					}
					incr.Release()
					fresh.Release()
					old.Release()
				}
			}
		}
		// Empty-input termination control.
		tbl := makeTables(true)
		p, err := NewParser(Config{Tables: tbl})
		if err != nil {
			t.Fatalf("NewParser(empty): %v", err)
		}
		tree, stop := p.Parse(nil)
		if tree != nil {
			tree.Release()
		}
		_ = stop // termination within the timeout is the control; recovery may report a stop
	})
}
