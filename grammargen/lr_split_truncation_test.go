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
