package ccore

import (
	"fmt"
	"strings"
	"testing"
	"unsafe"
)

// sparseLookupDiscrepancy compares prepared against the independently decoded
// raw reference over every state and symbol. It returns "" when they agree,
// or a description of the first discrepancy, naming its state and symbol.
func sparseLookupDiscrepancy(prepared, raw *Tables) string {
	pPrep := &Parser{t: prepared}
	pRaw := &Parser{t: raw}
	for state := uint32(0); state < prepared.StateCount; state++ {
		for sym := Symbol(0); int(sym) < len(prepared.Meta); sym++ {
			if got, want := prepared.ActionIndex(state, sym), raw.ActionIndex(state, sym); got != want {
				return fmt.Sprintf("ActionIndex(state=%d sym=%d) prepared=%d raw=%d", state, sym, got, want)
			}
			if got, want := prepared.Goto(state, sym), raw.Goto(state, sym); got != want {
				return fmt.Sprintf("Goto(state=%d sym=%d) prepared=%d raw=%d", state, sym, got, want)
			}
			eGot := pPrep.tableEntry(uint16(state), sym)
			eWant := pRaw.tableEntry(uint16(state), sym)
			if eGot.Reusable != eWant.Reusable || len(eGot.Actions) != len(eWant.Actions) {
				return fmt.Sprintf("tableEntry(state=%d sym=%d) prepared=%+v raw=%+v", state, sym, eGot, eWant)
			}
			for i := range eGot.Actions {
				if eGot.Actions[i] != eWant.Actions[i] {
					return fmt.Sprintf("tableEntry(state=%d sym=%d) action[%d]=%+v raw=%+v", state, sym, i, eGot.Actions[i], eWant.Actions[i])
				}
			}
		}
	}
	return ""
}

func TestTablesPrepareSeparateAndContiguousRows(t *testing.T) {
	t.Run("separately_allocated_rows", func(t *testing.T) {
		tbl := &Tables{
			SmallLookup: [][]SmallPair{
				{{Sym: 1, Val: 10}, {Sym: 2, Val: 20}},
				nil,
				{{Sym: 3, Val: 30}, {Sym: 4, Val: 40}, {Sym: 5, Val: 50}},
				{{Sym: 6, Val: 60}},
			},
			LexStates: []LexDFAState{
				{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'a', Hi: 'z', Next: 1}}},
				{Default: -1, EOF: -1, Trans: nil},
				{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: '0', Hi: '9', Next: 2}, {Lo: '_', Hi: '_', Next: 2}}},
			},
		}
		tbl.Prepare()

		if got, want := len(tbl.smallPairFlat), 6; got != want {
			t.Fatalf("smallPairFlat len = %d, want %d", got, want)
		}
		if got, want := tbl.smallPairSpan[2], [2]uint32{2, 3}; got != want {
			t.Fatalf("smallPairSpan[2] = %v, want %v", got, want)
		}
		if got, want := tbl.smallPairFlat[4], (SmallPair{Sym: 5, Val: 50}); got != want {
			t.Fatalf("smallPairFlat[4] = %+v, want %+v", got, want)
		}
		if got, want := len(tbl.lexTrans), 3; got != want {
			t.Fatalf("lexTrans len = %d, want %d", got, want)
		}
		if got, want := tbl.lexStates[2].transStart, uint32(1); got != want {
			t.Fatalf("lexStates[2].transStart = %d, want %d", got, want)
		}
		if got, want := tbl.lexStates[2].transLen, uint32(2); got != want {
			t.Fatalf("lexStates[2].transLen = %d, want %d", got, want)
		}
	})

	t.Run("contiguous_backing_reused_zero_copy", func(t *testing.T) {
		pairBacking := []SmallPair{
			{Sym: 1, Val: 11},
			{Sym: 2, Val: 22},
			{Sym: 3, Val: 33},
		}
		transBacking := []LexTrans{
			{Lo: 'a', Hi: 'a', Next: 1},
			{Lo: 'b', Hi: 'b', Next: 2},
		}
		tbl := &Tables{
			SmallLookup: [][]SmallPair{
				pairBacking[0:1],
				nil,
				pairBacking[1:3],
			},
			LexStates: []LexDFAState{
				{Default: -1, EOF: -1, Trans: transBacking[0:1]},
				{Default: -1, EOF: -1, Trans: transBacking[1:2]},
			},
		}
		tbl.Prepare()

		if &tbl.smallPairFlat[0] != &pairBacking[0] {
			t.Fatal("expected contiguous SmallLookup backing slice to be reused without copying")
		}
		if &tbl.lexTrans[0] != &transBacking[0] {
			t.Fatal("expected contiguous LexTrans backing slice to be reused without copying")
		}
	})

	t.Run("capped_three_index_slices_copy_safely", func(t *testing.T) {
		pairBacking := []SmallPair{
			{Sym: 1, Val: 11},
			{Sym: 2, Val: 22},
		}
		transBacking := []LexTrans{
			{Lo: 'a', Hi: 'a', Next: 1},
			{Lo: 'b', Hi: 'b', Next: 2},
		}
		tbl := &Tables{
			SmallLookup: [][]SmallPair{
				pairBacking[0:1:1],
				pairBacking[1:2:2],
			},
			LexStates: []LexDFAState{
				{Default: -1, EOF: -1, Trans: transBacking[0:1:1]},
				{Default: -1, EOF: -1, Trans: transBacking[1:2:2]},
			},
		}
		tbl.Prepare()

		if got, want := len(tbl.smallPairFlat), 2; got != want {
			t.Fatalf("smallPairFlat len = %d, want %d", got, want)
		}
		if got, want := len(tbl.lexTrans), 2; got != want {
			t.Fatalf("lexTrans len = %d, want %d", got, want)
		}
	})

	t.Run("small_goto_span_and_table_entry_match_unprepared", func(t *testing.T) {
		// The raw reference is decoded independently and never prepared, so
		// it has no flat, row or pair caches. Its serialized derived sparse
		// lookups are also cleared: the reference must answer from the raw
		// compressed Small table, not from the same SmallLookup rows that
		// Prepare flattens into smallPairFlat.
		raw := linTables(t)
		raw.flatTable = nil
		raw.flatStates, raw.flatCols = 0, 0
		raw.rowTable = nil
		raw.rowTableComplete = false
		raw.smallPairFlat = nil
		raw.smallPairSpan = nil
		raw.smallGotoSpan = nil
		raw.SmallLookup = nil
		raw.SmallTokenLookup = nil

		prepared := linTables(t)
		prepared.Prepare()

		if !prepared.rowTableComplete {
			t.Fatal("expected prepared json tables to set rowTableComplete")
		}
		if len(prepared.flatTable) == 0 || prepared.flatStates != prepared.StateCount || prepared.flatCols < uint32(len(prepared.Meta)) {
			t.Fatalf("expected prepared json tables to populate full flatTable: len=%d states=%d cols=%d",
				len(prepared.flatTable), prepared.flatStates, prepared.flatCols)
		}
		if len(prepared.smallGotoSpan) == 0 {
			t.Fatal("expected prepared json tables to populate smallGotoSpan")
		}
		// Witnesses around state 10, checked against the independent raw
		// reference before relying on the derived spans for that state:
		// (10,1) is a sparse terminal hit, (10,16) a sparse nonterminal
		// goto, and (10,0) a missing terminal.
		if got := raw.ActionIndex(10, 1); got != 7 {
			t.Fatalf("raw witness ActionIndex(10, 1) = %d, want 7", got)
		}
		if got := raw.Goto(10, 16); got != 29 {
			t.Fatalf("raw witness Goto(10, 16) = %d, want 29", got)
		}
		if got := raw.ActionIndex(10, 0); got != 0 {
			t.Fatalf("raw witness ActionIndex(10, 0) = %d, want 0 (missing terminal)", got)
		}
		smallIdx10 := 10 - prepared.SmallBase
		if smallIdx10 < 0 || smallIdx10 >= len(prepared.smallPairSpan) {
			t.Fatalf("state 10 small index %d out of span range", smallIdx10)
		}
		span10 := prepared.smallPairSpan[smallIdx10]
		seen1, seen16 := false, false
		for _, pr := range prepared.smallPairFlat[span10[0] : span10[0]+span10[1]] {
			if pr.Sym == 1 && pr.Val == 7 {
				seen1 = true
			}
			if pr.Sym == 16 && pr.Val == 29 {
				seen16 = true
			}
		}
		if !seen1 || !seen16 {
			t.Fatalf("prepared span for state 10 missing witness pair(s): sym1=%v sym16=%v", seen1, seen16)
		}

		// Disable only the prepared copy's flat path so the comparison
		// exercises the sparse pair and goto spans.
		prepared.flatTable = nil
		prepared.flatStates = 0
		prepared.flatCols = 0

		if disc := sparseLookupDiscrepancy(prepared, raw); disc != "" {
			t.Fatalf("sparse lookup mismatch: %s", disc)
		}
		pSparse := &Parser{t: prepared}
		for state := uint32(0); state < prepared.StateCount; state++ {
			for _, errSym := range []Symbol{symErrorRepeat, symError} {
				if e := pSparse.tableEntry(uint16(state), errSym); len(e.Actions) != 0 || e.fastKind != actionKindEmpty {
					t.Fatalf("tableEntry(state=%d, errSym=%#x) = %+v, want emptyActionEntry", state, errSym, e)
				}
			}
		}

		// Dedicated sparse coverage: rows beyond the dense boundary whose
		// query is answered by neither a complete row nor SmallTokenLookup.
		var sparseTerminalHits, sparseNonterminalGotos, sparseMissing int
		for state := uint32(0); state < prepared.StateCount; state++ {
			if int(state) < prepared.DenseLimit {
				continue
			}
			smallIdx := int(state) - prepared.SmallBase
			if smallIdx < 0 || smallIdx >= len(prepared.smallPairSpan) || prepared.smallPairSpan[smallIdx][1] == 0 {
				continue
			}
			for sym := Symbol(0); int(sym) < len(prepared.Meta); sym++ {
				if int(state) < len(prepared.rowTable) && int(sym) < len(prepared.rowTable[state]) {
					continue
				}
				if smallIdx < len(prepared.SmallTokenLookup) && int(sym) < len(prepared.SmallTokenLookup[smallIdx]) {
					continue
				}
				if uint32(sym) < prepared.TokenCount {
					if prepared.ActionIndex(state, sym) != 0 {
						sparseTerminalHits++
					} else {
						sparseMissing++
					}
				} else if prepared.Goto(state, sym) != 0 {
					sparseNonterminalGotos++
				} else {
					sparseMissing++
				}
			}
		}
		if sparseTerminalHits == 0 || sparseNonterminalGotos == 0 || sparseMissing == 0 {
			t.Fatalf("sparse coverage counters terminalHits=%d nonterminalGotos=%d missing=%d, want each > 0",
				sparseTerminalHits, sparseNonterminalGotos, sparseMissing)
		}

		// Negative control: corrupting one known sparse terminal pair in a
		// private copy must be reported at that exact state and symbol.
		corrupt := *prepared
		corruptPairs := append([]SmallPair(nil), prepared.smallPairFlat...)
		corrupt.smallPairFlat = corruptPairs
		if span10[1] == 0 {
			t.Fatal("state 10 has no sparse pairs to corrupt")
		}
		first := corruptPairs[span10[0]]
		if first.Sym != 1 || first.Val != 7 {
			t.Fatalf("sparse pair for (10, 1) = %+v, want {1 7}", first)
		}
		corruptPairs[span10[0]] = SmallPair{Sym: 1, Val: 42}
		disc := sparseLookupDiscrepancy(&corrupt, raw)
		if disc == "" {
			t.Fatal("corrupted sparse pair (state=10 sym=1) was not detected")
		}
		if !strings.Contains(disc, "state=10") || !strings.Contains(disc, "sym=1)") {
			t.Fatalf("corruption discrepancy %q does not identify state=10 sym=1", disc)
		}
	})
}

func TestTablesPrepareFlatTableCapAndFastActions(t *testing.T) {
	if got := unsafe.Sizeof(ActionEntry{}); got > 64 {
		t.Fatalf("unsafe.Sizeof(ActionEntry{}) = %d, want <= 64 (single cache line)", got)
	}

	t.Run("prepareActions_classifies_all_fast_kinds", func(t *testing.T) {
		shift := Action{Type: ActionShift, State: 9}
		repShift := Action{Type: ActionShift, State: 9, Repetition: true}
		red := Action{Type: ActionReduce, Symbol: 12, ChildCount: 2, ProductionID: 3}
		acc := Action{Type: ActionAccept}
		tbl := &Tables{
			Actions: []ActionEntry{
				{},                                   // 0: empty
				{Actions: []Action{shift}},           // 1: single shift
				{Actions: []Action{repShift}},        // 2: single rep shift -> other
				{Actions: []Action{red}},             // 3: single reduce
				{Actions: []Action{red, repShift}},   // 4: repeat reduce (red first)
				{Actions: []Action{repShift, red}},   // 5: repeat reduce (repShift first)
				{Actions: []Action{shift, red}},      // 6: conflict -> other
				{Actions: []Action{acc}},             // 7: accept -> other
				{Actions: []Action{red, red, shift}}, // 8: 3 actions -> other
			},
		}
		tbl.Prepare()
		wantKind := []uint8{
			actionKindEmpty,
			actionKindSingleShift,
			actionKindOther,
			actionKindSingleReduce,
			actionKindRepeatReduce,
			actionKindRepeatReduce,
			actionKindOther,
			actionKindOther,
			actionKindOther,
		}
		for i, want := range wantKind {
			if got := tbl.Actions[i].fastKind; got != want {
				t.Fatalf("Actions[%d].fastKind = %d, want %d", i, got, want)
			}
		}
		if tbl.Actions[1].first != shift {
			t.Fatalf("Actions[1].first = %+v, want %+v", tbl.Actions[1].first, shift)
		}
		if tbl.Actions[3].first != red || tbl.Actions[4].first != red || tbl.Actions[5].first != red {
			t.Fatalf("unexpected reduce first entries: %+v / %+v / %+v", tbl.Actions[3].first, tbl.Actions[4].first, tbl.Actions[5].first)
		}
	})

	t.Run("flat_table_token_only_and_over_cap_fallbacks", func(t *testing.T) {
		// StateCount * symCount > flatTableMaxEntries, while StateCount * TokenCount <= flatTableMaxEntries.
		const states = 4000
		const tokens = 80
		const syms = 120 // 4000*120 = 480000 > 393216; 4000*80 = 320000 <= 393216
		tbl := &Tables{
			StateCount:   states,
			InitialState: 1,
			TokenCount:   tokens,
			Meta:         make([]SymbolMeta, syms),
			DenseLimit:   2,
			Dense: [][]uint16{
				make([]uint16, syms),
				make([]uint16, syms),
			},
			SmallBase: 2,
			SmallMap:  make([]uint32, states-2),
			Small:     []uint16{1, 7, 1, 5}, // group: val=7, sym=5
			Actions:   make([]ActionEntry, 10),
		}
		tbl.Dense[1][4] = 3
		tbl.Dense[1][95] = 42
		tbl.Prepare()
		if tbl.flatCols != tokens || tbl.flatStates != states {
			t.Fatalf("token-only flatTable dims = (%d, %d), want (%d, %d)", tbl.flatStates, tbl.flatCols, states, tokens)
		}
		if got := tbl.ActionIndex(1, 4); got != 3 {
			t.Fatalf("ActionIndex(1, 4) = %d, want 3", got)
		}
		if got := tbl.ActionIndex(2, 5); got != 7 {
			t.Fatalf("ActionIndex(2, 5) = %d, want 7", got)
		}
		if got := tbl.Goto(1, 95); got != 42 {
			t.Fatalf("Goto(1, 95) = %d, want 42", got)
		}

		// Over-cap even on tokens: flatTable stays nil.
		tblBig := &Tables{
			StateCount: 5000,
			TokenCount: 100, // 500000 > 393216
			Meta:       make([]SymbolMeta, 120),
		}
		tblBig.Prepare()
		if tblBig.flatTable != nil || tblBig.flatStates != 0 || tblBig.flatCols != 0 {
			t.Fatalf("over-cap table unexpectedly built flatTable: states=%d cols=%d", tblBig.flatStates, tblBig.flatCols)
		}
	})

	t.Run("kwAsciiStartSimple_conditions", func(t *testing.T) {
		simple := &Tables{
			KeywordLexStates: []LexDFAState{
				{Default: -1, EOF: -1, Trans: []LexTrans{{Lo: 'i', Hi: 'i', Next: 1}}},
				{AcceptToken: 5, Default: -1, EOF: -1},
			},
		}
		simple.Prepare()
		if !simple.kwAsciiStartSimple {
			t.Fatal("expected kwAsciiStartSimple=true for plain keyword DFA")
		}
		withDefault := &Tables{
			KeywordLexStates: []LexDFAState{
				{Default: 1, EOF: -1},
				{AcceptToken: 5, Default: -1, EOF: -1},
			},
		}
		withDefault.Prepare()
		if withDefault.kwAsciiStartSimple {
			t.Fatal("expected kwAsciiStartSimple=false when state 0 has a default transition")
		}
		withAccept := &Tables{
			KeywordLexStates: []LexDFAState{
				{AcceptToken: 2, Default: -1, EOF: -1},
			},
		}
		withAccept.Prepare()
		if withAccept.kwAsciiStartSimple {
			t.Fatal("expected kwAsciiStartSimple=false when state 0 accepts")
		}
	})
}

// Every reparse of an edited tree asks whether lexing depends on whitespace
// layout. Prepare must settle the answer: the walk covers one lex mode per parse
// state, and it took about 90% of the time of a one-byte edit of a 2 KiB SQL file.
// Tables without Prepare must still walk, because a wrong "no" reuses stale tokens.
func TestPrepareSettlesLexLayoutSensitivity(t *testing.T) {
	plain := func() *Tables {
		return &Tables{LexModes: []LexMode{{}, {LexState: 1}}, ImmediateTokens: []bool{false, false}}
	}
	immediate, shortForm, longForm := plain(), plain(), plain()
	immediate.ImmediateTokens[1] = true
	shortForm.LexModes[1].AfterWhitespaceLexState = 1
	longForm.LexModes[1].AfterWhitespaceLexStateID = 1
	for _, tc := range []struct {
		name   string
		tables *Tables
		want   bool
	}{
		{"no layout", plain(), false},
		{"immediate token", immediate, true},
		{"after-whitespace automaton", shortForm, true},
		{"after-whitespace automaton, wide", longForm, true},
	} {
		p := &Parser{t: tc.tables}
		if got := p.lexLayoutSensitive(); got != tc.want {
			t.Errorf("%s, not prepared: lexLayoutSensitive() = %t, want %t", tc.name, got, tc.want)
		}
		tc.tables.Prepare()
		if got := p.lexLayoutSensitive(); got != tc.want {
			t.Errorf("%s, prepared: lexLayoutSensitive() = %t, want %t", tc.name, got, tc.want)
		}
		// Prepared tables do not change. Swapping the inputs shows whether a parse
		// walks them again.
		if tc.want {
			tc.tables.LexModes, tc.tables.ImmediateTokens = plain().LexModes, nil
		} else {
			tc.tables.LexModes = []LexMode{{AfterWhitespaceLexState: 1}}
		}
		if got := p.lexLayoutSensitive(); got != tc.want {
			t.Errorf("%s: lexLayoutSensitive() walked the lex modes of prepared tables", tc.name)
		}
	}
}
