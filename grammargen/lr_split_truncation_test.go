package grammargen

import (
	"fmt"
	"sort"
	"strings"
	"testing"
)

// encodeLRSplitTruncationTables renders the action/goto tables and state
// count deterministically, so a test can require a skipped candidate to
// leave every row unchanged.
func encodeLRSplitTruncationTables(tables *LRTables) string {
	var b strings.Builder
	fmt.Fprintf(&b, "states=%d\n", tables.StateCount)
	states := make([]int, 0, len(tables.ActionTable))
	for state := range tables.ActionTable {
		states = append(states, state)
	}
	sort.Ints(states)
	for _, state := range states {
		row := tables.ActionTable[state]
		syms := make([]int, 0, len(row))
		for sym := range row {
			syms = append(syms, sym)
		}
		sort.Ints(syms)
		for _, sym := range syms {
			fmt.Fprintf(&b, "action %d/%d=%s\n", state, sym, splitActionSignature(row[sym]))
		}
		gotoRow := tables.GotoTable[state]
		gotoSyms := make([]int, 0, len(gotoRow))
		for sym := range gotoRow {
			gotoSyms = append(gotoSyms, sym)
		}
		sort.Ints(gotoSyms)
		for _, sym := range gotoSyms {
			fmt.Fprintf(&b, "goto %d/%d=%d\n", state, sym, gotoRow[sym])
		}
	}
	return b.String()
}

// TestLocalLR1RebuildSkipsCandidateWithTooManyPredecessors builds the
// smallest state graph that reaches the predecessor cap in
// localLR1Rebuild: 11 predecessors shift on token 1 into target state 11,
// each carrying a distinct follow token (2..12) on which it reduces by its
// own production. Splitting must not truncate that list, because the first
// partition overwriting state 11 would strand the 11th predecessor on a
// row with no action for its follow token. The candidate is skipped
// instead, so every row and the state count stay unchanged.
func TestLocalLR1RebuildSkipsCandidateWithTooManyPredecessors(t *testing.T) {
	const (
		transSym    = 1
		ntSym       = 13
		tokenCount  = 13
		predCount   = 11
		targetState = 11
		stateCount  = 12
	)
	followSym := func(pred int) int { return 2 + pred }

	symbols := make([]SymbolInfo, ntSym+1)
	for i := 0; i < tokenCount; i++ {
		symbols[i] = SymbolInfo{Name: fmt.Sprintf("tok%d", i), Kind: SymbolTerminal}
	}
	symbols[ntSym] = SymbolInfo{Name: "nt", Kind: SymbolNonterminal}

	productions := make([]Production, predCount)
	prodsByLHS := make([]int, predCount)
	for i := 0; i < predCount; i++ {
		productions[i] = Production{LHS: ntSym, RHS: []int{transSym}}
		prodsByLHS[i] = i
	}
	ng := &NormalizedGrammar{}
	ng.Symbols = symbols
	ng.Productions = productions
	ng.AugmentProdID = predCount // no production in the test is the augment
	if got := ng.TokenCount(); got != tokenCount {
		t.Fatalf("TokenCount() = %d, want %d", got, tokenCount)
	}

	dot0Index := make([]int, predCount)
	for i := range dot0Index {
		dot0Index[i] = -1
	}

	ctx := &lrContext{}
	ctx.ng = ng
	ctx.tokenCount = tokenCount
	ctx.lookaheadWordCount = 1
	ctx.prodsByLHS = map[int][]int{ntSym: prodsByLHS}
	ctx.betaCache = make(map[uint32]*betaResult)
	ctx.dot0Index = dot0Index
	ctx.itemSets = make([]lrItemSet, stateCount)
	ctx.transitions = make([]lrTransitionRow, stateCount)
	for pred := 0; pred < predCount; pred++ {
		lookaheads := newBitset(tokenCount)
		lookaheads.add(followSym(pred))
		ctx.itemSets[pred] = lrItemSet{cores: []coreEntry{{
			prodIdx:    uint32(pred),
			dot:        0,
			lookaheads: lookaheads,
		}}}
		ctx.transitions[pred] = lrTransitionRow{{sym: transSym, target: targetState}}
	}

	tables := &LRTables{
		ActionTable: make(map[int]map[int][]lrAction, stateCount),
		GotoTable:   make(map[int]map[int]int, stateCount),
		StateCount:  stateCount,
	}
	for pred := 0; pred < predCount; pred++ {
		tables.ActionTable[pred] = map[int][]lrAction{
			transSym: {{kind: lrShift, state: targetState}},
		}
		tables.GotoTable[pred] = map[int]int{}
	}
	targetRow := make(map[int][]lrAction, predCount)
	for pred := 0; pred < predCount; pred++ {
		targetRow[followSym(pred)] = []lrAction{{kind: lrReduce, prodIdx: pred, lhsSym: ntSym}}
	}
	tables.ActionTable[targetState] = targetRow
	tables.GotoTable[targetState] = map[int]int{}

	before := encodeLRSplitTruncationTables(tables)

	splitCount, err := localLR1Rebuild(tables, ng, ctx, []splitCandidate{{
		stateIdx:     targetState,
		lookaheadSym: followSym(0),
	}}, 100)
	if err != nil {
		t.Fatalf("localLR1Rebuild: %v", err)
	}
	if splitCount != 0 {
		t.Fatalf("localLR1Rebuild split %d states, want 0 (candidate with %d predecessors must be skipped)", splitCount, predCount)
	}
	if tables.StateCount != stateCount {
		t.Fatalf("StateCount = %d, want unchanged %d", tables.StateCount, stateCount)
	}
	if after := encodeLRSplitTruncationTables(tables); after != before {
		t.Fatalf("skipped candidate mutated the tables:\nbefore:\n%s\nafter:\n%s", before, after)
	}

	// No predecessor may lose the reduce action its follow token had:
	// following each predecessor's shift must reach a row that still
	// reduces by that predecessor's production on its distinct follow.
	for pred := 0; pred < predCount; pred++ {
		shifts := tables.ActionTable[pred][transSym]
		if len(shifts) != 1 || shifts[0].kind != lrShift {
			t.Fatalf("predecessor %d: shift actions = %+v, want one shift", pred, shifts)
		}
		target := shifts[0].state
		found := false
		for _, act := range tables.ActionTable[target][followSym(pred)] {
			if act.kind == lrReduce && act.prodIdx == pred {
				found = true
			}
		}
		if !found {
			t.Fatalf("predecessor %d lost its reduce on follow %d: target state %d row = %s",
				pred, followSym(pred), target, splitActionSignature(tables.ActionTable[target][followSym(pred)]))
		}
	}
}

// TestLocalLR1RebuildSkipsCandidateWhenPredecessorHasNoKernelItem reaches
// the len(partitions) != len(preds) guard: three predecessors transition
// on token 1 into target state 3, but predecessor 2's only item has dot
// before token 4, so it yields no kernel item for the candidate. The two
// good predecessors would otherwise split cleanly (reduces on 2 and 3),
// and overwriting state 3 with the first partition would strand
// predecessor 2, which needs its reduce on 4. The candidate must be
// skipped before any table write, leaving every row unchanged.
func TestLocalLR1RebuildSkipsCandidateWhenPredecessorHasNoKernelItem(t *testing.T) {
	const transSym = 1
	const ntSym = 5
	const tokenCount = 5
	const goodFollow0 = 2
	const goodFollow1 = 3
	const badItemSym = 4
	const targetState = 3
	const stateCount = 4
	const badPredecessor = 2
	badFollow := badItemSym

	symbols := make([]SymbolInfo, ntSym+1)
	for i := 0; i < tokenCount; i++ {
		symbols[i] = SymbolInfo{Name: fmt.Sprintf("tok%d", i), Kind: SymbolTerminal}
	}
	symbols[ntSym] = SymbolInfo{Name: "nt", Kind: SymbolNonterminal}

	productions := []Production{
		{LHS: ntSym, RHS: []int{transSym}},
		{LHS: ntSym, RHS: []int{transSym}},
		{LHS: ntSym, RHS: []int{badItemSym}},
	}
	ng := &NormalizedGrammar{}
	ng.Symbols = symbols
	ng.Productions = productions
	ng.AugmentProdID = len(productions)
	if got := ng.TokenCount(); got != tokenCount {
		t.Fatalf("TokenCount() = %d, want %d", got, tokenCount)
	}

	ctx := &lrContext{}
	ctx.ng = ng
	ctx.tokenCount = tokenCount
	ctx.lookaheadWordCount = 1
	ctx.prodsByLHS = map[int][]int{ntSym: {0, 1, 2}}
	ctx.betaCache = make(map[uint32]*betaResult)
	ctx.dot0Index = []int{-1, -1, -1}
	ctx.itemSets = make([]lrItemSet, stateCount)
	ctx.transitions = make([]lrTransitionRow, stateCount)

	item := func(prodIdx, dot, la int) coreEntry {
		lookaheads := newBitset(tokenCount)
		lookaheads.add(la)
		return coreEntry{prodIdx: uint32(prodIdx), dot: uint32(dot), lookaheads: lookaheads}
	}
	ctx.itemSets[0] = lrItemSet{cores: []coreEntry{item(0, 0, goodFollow0)}}
	ctx.itemSets[1] = lrItemSet{cores: []coreEntry{item(1, 0, goodFollow1)}}
	ctx.itemSets[badPredecessor] = lrItemSet{cores: []coreEntry{item(2, 0, badFollow)}}
	ctx.itemSets[targetState] = lrItemSet{cores: []coreEntry{item(0, 1, goodFollow0)}}
	for pred := 0; pred < badPredecessor+1; pred++ {
		ctx.transitions[pred] = lrTransitionRow{{sym: transSym, target: targetState}}
	}

	tables := &LRTables{
		ActionTable: make(map[int]map[int][]lrAction, stateCount),
		GotoTable:   make(map[int]map[int]int, stateCount),
		StateCount:  stateCount,
	}
	for pred := 0; pred < badPredecessor+1; pred++ {
		tables.ActionTable[pred] = map[int][]lrAction{
			transSym: {{kind: lrShift, state: targetState}},
		}
		tables.GotoTable[pred] = map[int]int{}
	}
	tables.ActionTable[targetState] = map[int][]lrAction{
		goodFollow0: {{kind: lrReduce, prodIdx: 0, lhsSym: ntSym}},
		goodFollow1: {{kind: lrReduce, prodIdx: 1, lhsSym: ntSym}},
		badFollow:   {{kind: lrReduce, prodIdx: 2, lhsSym: ntSym}},
	}
	tables.GotoTable[targetState] = map[int]int{}

	before := encodeLRSplitTruncationTables(tables)

	splitCount, err := localLR1Rebuild(tables, ng, ctx, []splitCandidate{{
		stateIdx:     targetState,
		lookaheadSym: goodFollow0,
	}}, 100)
	if err != nil {
		t.Fatalf("localLR1Rebuild: %v", err)
	}
	if splitCount != 0 {
		t.Fatalf("localLR1Rebuild split %d states, want 0 (candidate with a kernel-less predecessor must be skipped)", splitCount)
	}
	if tables.StateCount != stateCount {
		t.Fatalf("StateCount = %d, want unchanged %d", tables.StateCount, stateCount)
	}
	if after := encodeLRSplitTruncationTables(tables); after != before {
		t.Fatalf("skipped candidate mutated the tables:\nbefore:\n%s\nafter:\n%s", before, after)
	}

	shifts := tables.ActionTable[badPredecessor][transSym]
	if len(shifts) != 1 || shifts[0].kind != lrShift {
		t.Fatalf("bad predecessor: shift actions = %+v, want one shift", shifts)
	}
	found := false
	for _, act := range tables.ActionTable[shifts[0].state][badFollow] {
		if act.kind == lrReduce && act.prodIdx == 2 {
			found = true
		}
	}
	if !found {
		t.Fatalf("bad predecessor lost its reduce on follow %d: target row = %s",
			badFollow, splitActionSignature(tables.ActionTable[shifts[0].state][badFollow]))
	}
}

// TestLocalLR1RebuildSkipsSuccessorOfStateCreatedInSamePass covers two
// chained split candidates in one pass: S (state 3) splits first, creating
// S' (state 5), whose row copies S's shift on token 2 into T (state 4).
// T is S's successor and the second candidate. ctx.transitions is never
// updated during the pass, so S' is absent from T's predecessor list: if
// T were split, its first partition (from predecessor 0) would overwrite
// state 4 and only the listed predecessor 3 would be rewritten to the
// S-derived clone, stranding S' on the wrong row without its reduce on
// follow 7. The second candidate must be skipped, leaving T's merged row
// (reduces on 7 and 8) intact for both S and S'.
func TestLocalLR1RebuildSkipsSuccessorOfStateCreatedInSamePass(t *testing.T) {
	const transS = 1
	const transT = 2
	const tokenCount = 9
	const ntX = 9
	const ntR = 10
	const predTState = 0
	const predS0State = 1
	const predS1State = 2
	const sState = 3
	const tState = 4
	const stateCount = 5
	const prodX = 0
	const prodR = 1
	const followS0 = 5
	const followS1 = 6
	const followViaS = 7
	const followViaPredT = 8
	const createdSState = 5
	const wantStateCount = 6

	symbols := make([]SymbolInfo, ntR+1)
	for i := 0; i < tokenCount; i++ {
		symbols[i] = SymbolInfo{Name: fmt.Sprintf("tok%d", i), Kind: SymbolTerminal}
	}
	symbols[ntX] = SymbolInfo{Name: "ntx", Kind: SymbolNonterminal}
	symbols[ntR] = SymbolInfo{Name: "ntr", Kind: SymbolNonterminal}

	productions := []Production{
		{LHS: ntX, RHS: []int{transS, transT}},
		{LHS: ntR, RHS: []int{transS}},
	}
	ng := &NormalizedGrammar{}
	ng.Symbols = symbols
	ng.Productions = productions
	ng.AugmentProdID = len(productions)
	if got := ng.TokenCount(); got != tokenCount {
		t.Fatalf("TokenCount() = %d, want %d", got, tokenCount)
	}

	ctx := &lrContext{}
	ctx.ng = ng
	ctx.tokenCount = tokenCount
	ctx.lookaheadWordCount = 1
	ctx.prodsByLHS = map[int][]int{ntX: {prodX}, ntR: {prodR}}
	ctx.betaCache = make(map[uint32]*betaResult)
	ctx.dot0Index = []int{-1, -1}
	ctx.itemSets = make([]lrItemSet, stateCount)
	ctx.transitions = make([]lrTransitionRow, stateCount)

	item := func(prodIdx, dot, la int) coreEntry {
		lookaheads := newBitset(tokenCount)
		lookaheads.add(la)
		return coreEntry{prodIdx: uint32(prodIdx), dot: uint32(dot), lookaheads: lookaheads}
	}
	ctx.itemSets[predTState] = lrItemSet{cores: []coreEntry{item(prodX, 1, followViaPredT)}}
	ctx.itemSets[predS0State] = lrItemSet{cores: []coreEntry{
		item(prodX, 0, followS0), item(prodR, 0, followS0),
	}}
	ctx.itemSets[predS1State] = lrItemSet{cores: []coreEntry{
		item(prodX, 0, followViaS), item(prodR, 0, followS1),
	}}
	ctx.itemSets[sState] = lrItemSet{cores: []coreEntry{item(prodX, 1, followViaS)}}
	ctx.itemSets[tState] = lrItemSet{cores: []coreEntry{item(prodX, 2, followViaS)}}

	ctx.transitions[predTState] = lrTransitionRow{{sym: transT, target: tState}}
	ctx.transitions[predS0State] = lrTransitionRow{{sym: transS, target: sState}}
	ctx.transitions[predS1State] = lrTransitionRow{{sym: transS, target: sState}}
	ctx.transitions[sState] = lrTransitionRow{{sym: transT, target: tState}}

	tables := &LRTables{
		ActionTable: make(map[int]map[int][]lrAction, stateCount),
		GotoTable:   make(map[int]map[int]int, stateCount),
		StateCount:  stateCount,
	}
	tables.ActionTable[predTState] = map[int][]lrAction{
		transT: {{kind: lrShift, state: tState}},
	}
	tables.ActionTable[predS0State] = map[int][]lrAction{
		transS: {{kind: lrShift, state: sState}},
	}
	tables.ActionTable[predS1State] = map[int][]lrAction{
		transS: {{kind: lrShift, state: sState}},
	}
	tables.ActionTable[sState] = map[int][]lrAction{
		transT:   {{kind: lrShift, state: tState}},
		followS0: {{kind: lrReduce, prodIdx: prodR, lhsSym: ntR}},
		followS1: {{kind: lrReduce, prodIdx: prodR, lhsSym: ntR}},
	}
	tables.ActionTable[tState] = map[int][]lrAction{
		followViaS:     {{kind: lrReduce, prodIdx: prodX, lhsSym: ntX}},
		followViaPredT: {{kind: lrReduce, prodIdx: prodX, lhsSym: ntX}},
	}
	for state := 0; state < stateCount; state++ {
		tables.GotoTable[state] = map[int]int{}
	}

	splitCount, err := localLR1Rebuild(tables, ng, ctx, []splitCandidate{
		{stateIdx: sState, lookaheadSym: followS0},
		{stateIdx: tState, lookaheadSym: followViaPredT},
	}, 100)
	if err != nil {
		t.Fatalf("localLR1Rebuild: %v", err)
	}
	if splitCount != 1 {
		t.Fatalf("localLR1Rebuild split %d states, want 1 (only S; successor T of created S' must be skipped)", splitCount)
	}
	if tables.StateCount != wantStateCount {
		t.Fatalf("StateCount = %d, want %d (original %d + one new state for S)", tables.StateCount, wantStateCount, stateCount)
	}

	sPrimeRow, ok := tables.ActionTable[createdSState]
	if !ok {
		t.Fatalf("created state %d has no action row; tables=%s", createdSState, encodeLRSplitTruncationTables(tables))
	}
	foundReduce := false
	for _, act := range sPrimeRow[followS1] {
		if act.kind == lrReduce && act.prodIdx == prodR {
			foundReduce = true
		}
	}
	if !foundReduce {
		t.Fatalf("created state %d lost its prodR reduce on %d: row=%s",
			createdSState, followS1, splitActionSignature(sPrimeRow[followS1]))
	}
	shifts := sPrimeRow[transT]
	if len(shifts) != 1 || shifts[0].kind != lrShift {
		t.Fatalf("created state %d: shift actions on %d = %+v, want one shift", createdSState, transT, shifts)
	}
	if shifts[0].state != tState {
		t.Fatalf("created state %d shifts into state %d, want unchanged T %d", createdSState, shifts[0].state, tState)
	}
	for _, follow := range []int{followViaS, followViaPredT} {
		foundFollow := false
		for _, act := range tables.ActionTable[shifts[0].state][follow] {
			if act.kind == lrReduce && act.prodIdx == prodX {
				foundFollow = true
			}
		}
		if !foundFollow {
			t.Fatalf("created state %d lost its prodX reduce on %d via T: row=%s",
				createdSState, follow, splitActionSignature(tables.ActionTable[shifts[0].state][follow]))
		}
	}
	for _, pred := range []int{predTState, sState} {
		acts := tables.ActionTable[pred][transT]
		if len(acts) != 1 || acts[0].kind != lrShift || acts[0].state != tState {
			t.Fatalf("predecessor %d shift on %d = %+v, want one shift into unchanged T %d", pred, transT, acts, tState)
		}
	}
}

// TestLocalLR1RebuildSkipsPredecessorOfStateSplitInSamePass covers the
// reverse order of TestLocalLR1RebuildSkipsSuccessorOfStateCreatedInSamePass:
// the successor S is split first, so its predecessor P's row is rewritten
// to shift into the created S'. P is the second candidate. Splitting P
// would rebuild its row from ctx.transitions, which still names S, so P
// and the new P' would both shift into S again. S kept only its first
// partition and has no reduce of Y on y, while S' becomes unreachable.
// P must therefore be skipped. Grammar: Y->p a, V->p, W->p c; states
// B(0) {Y->.p a [y], V->.p [u]}, C(1) {Y->.p a [y], V->.p [w]},
// D(2) {Y->.p a [x], W->.p c [x]}, A(3) {Y->p.a [x], W->p.c [x]} (from D),
// P(4) {Y->p.a [y], V->p. [u,w]} (LALR merge of B and C),
// S(5) {Y->p a. [x,y]} (LALR merge of A and P), E(6) {W->p c. [x]}.
func TestLocalLR1RebuildSkipsPredecessorOfStateSplitInSamePass(t *testing.T) {
	const (
		tokP, tokA, tokC, tokU, tokW, tokX, tokY = 1, 2, 3, 4, 5, 6, 7
		tokenCount                               = 8
		ntY, ntV, ntW                            = 8, 9, 10
		prodY, prodV, prodW                      = 0, 1, 2
		sB, sC, sD, sA, sP, sS, sE               = 0, 1, 2, 3, 4, 5, 6
		stateCount                               = 7
	)
	symbols := make([]SymbolInfo, ntW+1)
	for i := 0; i < tokenCount; i++ {
		symbols[i] = SymbolInfo{Name: fmt.Sprintf("tok%d", i), Kind: SymbolTerminal}
	}
	symbols[ntY] = SymbolInfo{Name: "Y", Kind: SymbolNonterminal}
	symbols[ntV] = SymbolInfo{Name: "V", Kind: SymbolNonterminal}
	symbols[ntW] = SymbolInfo{Name: "W", Kind: SymbolNonterminal}
	ng := &NormalizedGrammar{}
	ng.Symbols = symbols
	ng.Productions = []Production{
		{LHS: ntY, RHS: []int{tokP, tokA}},
		{LHS: ntV, RHS: []int{tokP}},
		{LHS: ntW, RHS: []int{tokP, tokC}},
	}
	ng.AugmentProdID = 3
	ctx := &lrContext{}
	ctx.ng = ng
	ctx.tokenCount = tokenCount
	ctx.lookaheadWordCount = 1
	ctx.prodsByLHS = map[int][]int{ntY: {prodY}, ntV: {prodV}, ntW: {prodW}}
	ctx.betaCache = make(map[uint32]*betaResult)
	ctx.dot0Index = []int{-1, -1, -1}
	ctx.itemSets = make([]lrItemSet, stateCount)
	ctx.transitions = make([]lrTransitionRow, stateCount)
	item := func(prodIdx, dot int, las ...int) coreEntry {
		l := newBitset(tokenCount)
		for _, la := range las {
			l.add(la)
		}
		return coreEntry{prodIdx: uint32(prodIdx), dot: uint32(dot), lookaheads: l}
	}
	ctx.itemSets[sB] = lrItemSet{cores: []coreEntry{item(prodY, 0, tokY), item(prodV, 0, tokU)}}
	ctx.itemSets[sC] = lrItemSet{cores: []coreEntry{item(prodY, 0, tokY), item(prodV, 0, tokW)}}
	ctx.itemSets[sD] = lrItemSet{cores: []coreEntry{item(prodY, 0, tokX), item(prodW, 0, tokX)}}
	ctx.itemSets[sA] = lrItemSet{cores: []coreEntry{item(prodY, 1, tokX), item(prodW, 1, tokX)}}
	ctx.itemSets[sP] = lrItemSet{cores: []coreEntry{item(prodY, 1, tokY), item(prodV, 1, tokU, tokW)}}
	ctx.itemSets[sS] = lrItemSet{cores: []coreEntry{item(prodY, 2, tokX, tokY)}}
	ctx.itemSets[sE] = lrItemSet{cores: []coreEntry{item(prodW, 2, tokX)}}
	ctx.transitions[sB] = lrTransitionRow{{sym: tokP, target: sP}}
	ctx.transitions[sC] = lrTransitionRow{{sym: tokP, target: sP}}
	ctx.transitions[sD] = lrTransitionRow{{sym: tokP, target: sA}}
	ctx.transitions[sA] = lrTransitionRow{{sym: tokA, target: sS}, {sym: tokC, target: sE}}
	ctx.transitions[sP] = lrTransitionRow{{sym: tokA, target: sS}}

	tables := &LRTables{
		ActionTable: map[int]map[int][]lrAction{
			sB: {tokP: {{kind: lrShift, state: sP}}},
			sC: {tokP: {{kind: lrShift, state: sP}}},
			sD: {tokP: {{kind: lrShift, state: sA}}},
			sA: {tokA: {{kind: lrShift, state: sS}}, tokC: {{kind: lrShift, state: sE}}},
			sP: {
				tokA: {{kind: lrShift, state: sS}},
				tokU: {{kind: lrReduce, prodIdx: prodV, lhsSym: ntV}},
				tokW: {{kind: lrReduce, prodIdx: prodV, lhsSym: ntV}},
			},
			sS: {
				tokX: {{kind: lrReduce, prodIdx: prodY, lhsSym: ntY}},
				tokY: {{kind: lrReduce, prodIdx: prodY, lhsSym: ntY}},
			},
			sE: {tokX: {{kind: lrReduce, prodIdx: prodW, lhsSym: ntW}}},
		},
		GotoTable:  map[int]map[int]int{},
		StateCount: stateCount,
	}
	for s := 0; s < stateCount; s++ {
		tables.GotoTable[s] = map[int]int{}
	}

	// check requires every path that reduced before the pass to still
	// reduce on the same lookahead after it: from B and from C, shifting
	// 'p' then 'a' must reach a state that reduces Y on y.
	check := func(label string) {
		for _, start := range []int{sB, sC} {
			p := tables.ActionTable[start][tokP]
			if len(p) != 1 {
				t.Fatalf("%s: state %d shift p = %+v", label, start, p)
			}
			mid := p[0].state
			a := tables.ActionTable[mid][tokA]
			if len(a) != 1 {
				t.Fatalf("%s: state %d shift a = %+v", label, mid, a)
			}
			end := a[0].state
			ok := false
			for _, act := range tables.ActionTable[end][tokY] {
				if act.kind == lrReduce && act.prodIdx == prodY {
					ok = true
				}
			}
			if !ok {
				t.Errorf("%s: input 'p a' then lookahead y from state %d: %d -p-> %d -a-> %d, and state %d has no reduce Y on y (row on y = %q)",
					label, start, start, mid, end, end, splitActionSignature(tables.ActionTable[end][tokY]))
			}
		}
	}
	check("before split")

	if _, err := localLR1Rebuild(tables, ng, ctx, []splitCandidate{
		{stateIdx: sS, lookaheadSym: tokX},
		{stateIdx: sP, lookaheadSym: tokU},
	}, 100); err != nil {
		t.Fatal(err)
	}
	check("after split")
}

// TestLocalLR1RebuildSkipsSelfLoopCandidate: candidate T shifts x into
// itself (right recursion L -> x L | <empty>). Its predecessors from
// ctx.transitions are X0 (lookahead c), X1 (lookahead d) and T itself
// (merged c,d). T is not the first predecessor, so T's row becomes X0's
// partition (reduce on c only) and the T-from-T partition goes to a new
// state. Every created state, and X1's partition, still shift x into the
// original index T, which now reduces only on c. From X1, "x x" then d
// used to reduce and now has no action. Neither of the pass-order skips
// applies: no state was created before this candidate, and T's row
// shifts only into original states.
func TestLocalLR1RebuildSkipsSelfLoopCandidate(t *testing.T) {
	const (
		tokX, tokC, tokD = 1, 2, 3
		tokenCount       = 4
		ntL              = 4
		prodRec, prodEps = 0, 1
		sX0, sX1, sT, sU = 0, 1, 2, 3
		stateCount       = 4
	)
	symbols := make([]SymbolInfo, ntL+1)
	for i := 0; i < tokenCount; i++ {
		symbols[i] = SymbolInfo{Name: fmt.Sprintf("tok%d", i), Kind: SymbolTerminal}
	}
	symbols[ntL] = SymbolInfo{Name: "L", Kind: SymbolNonterminal}
	ng := &NormalizedGrammar{}
	ng.Symbols = symbols
	ng.Productions = []Production{
		{LHS: ntL, RHS: []int{tokX, ntL}},
		{LHS: ntL, RHS: nil},
	}
	ng.AugmentProdID = 2
	ctx := &lrContext{}
	ctx.ng = ng
	ctx.tokenCount = tokenCount
	ctx.lookaheadWordCount = 1
	ctx.prodsByLHS = map[int][]int{ntL: {prodRec, prodEps}}
	ctx.betaCache = make(map[uint32]*betaResult)
	ctx.dot0Index = []int{-1, -1}
	ctx.nullables = make([]bool, ntL+1)
	ctx.nullables[ntL] = true
	ctx.itemSets = make([]lrItemSet, stateCount)
	ctx.transitions = make([]lrTransitionRow, stateCount)
	item := func(prodIdx, dot int, las ...int) coreEntry {
		l := newBitset(tokenCount)
		for _, la := range las {
			l.add(la)
		}
		return coreEntry{prodIdx: uint32(prodIdx), dot: uint32(dot), lookaheads: l}
	}
	ctx.itemSets[sX0] = lrItemSet{cores: []coreEntry{item(prodRec, 0, tokC), item(prodEps, 0, tokC)}}
	ctx.itemSets[sX1] = lrItemSet{cores: []coreEntry{item(prodRec, 0, tokD), item(prodEps, 0, tokD)}}
	ctx.itemSets[sT] = lrItemSet{cores: []coreEntry{item(prodRec, 1, tokC, tokD), item(prodRec, 0, tokC, tokD), item(prodEps, 0, tokC, tokD)}}
	ctx.itemSets[sU] = lrItemSet{cores: []coreEntry{item(prodRec, 2, tokC, tokD)}}
	ctx.transitions[sX0] = lrTransitionRow{{sym: tokX, target: sT}}
	ctx.transitions[sX1] = lrTransitionRow{{sym: tokX, target: sT}}
	ctx.transitions[sT] = lrTransitionRow{{sym: tokX, target: sT}, {sym: ntL, target: sU}}

	red := func(p int) lrAction { return lrAction{kind: lrReduce, prodIdx: p, lhsSym: ntL} }
	tables := &LRTables{
		ActionTable: map[int]map[int][]lrAction{
			sX0: {tokX: {{kind: lrShift, state: sT}}, tokC: {red(prodEps)}},
			sX1: {tokX: {{kind: lrShift, state: sT}}, tokD: {red(prodEps)}},
			sT:  {tokX: {{kind: lrShift, state: sT}}, tokC: {red(prodEps)}, tokD: {red(prodEps)}},
			sU:  {tokC: {red(prodRec)}, tokD: {red(prodRec)}},
		},
		GotoTable:  map[int]map[int]int{sX0: {}, sX1: {}, sT: {ntL: sU}, sU: {}},
		StateCount: stateCount,
	}

	// walk follows n shifts of x from start and reports whether the state
	// reached reduces L -> <empty> on la.
	walk := func(start, n, la int) (path []int, ok bool) {
		s := start
		path = append(path, s)
		for i := 0; i < n; i++ {
			acts := tables.ActionTable[s][tokX]
			if len(acts) != 1 || acts[0].kind != lrShift {
				return path, false
			}
			s = acts[0].state
			path = append(path, s)
		}
		for _, a := range tables.ActionTable[s][la] {
			if a.kind == lrReduce && a.prodIdx == prodEps {
				return path, true
			}
		}
		return path, false
	}
	check := func(label string) {
		for _, c := range []struct{ start, la int }{{sX0, tokC}, {sX1, tokD}} {
			for n := 1; n <= 4; n++ {
				if path, ok := walk(c.start, n, c.la); !ok {
					t.Errorf("%s: from state %d, %d x then lookahead %d: path %v, last state has no reduce (row %v)",
						label, c.start, n, c.la, path, tables.ActionTable[path[len(path)-1]])
				}
			}
		}
	}
	check("before")
	n, err := localLR1Rebuild(tables, ng, ctx, []splitCandidate{{stateIdx: sT, lookaheadSym: tokC}}, 100)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("split=%d states=%d rows: T=%v new4=%v new5=%v X1=%v", n, tables.StateCount, tables.ActionTable[sT], tables.ActionTable[4], tables.ActionTable[5], tables.ActionTable[sX1])
	check("after")
}
