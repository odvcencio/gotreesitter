package engine

import (
	"testing"
	"time"
)

func TestRepairNoLookaheadLexModesIgnoresExternalAndExtraTokens(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		TokenCount:      5,
		StateCount:      3,
		ExternalSymbols: []Symbol{2},
		LexModes: []LexMode{
			{},
			{LexState: 7},
			{LexState: 9},
		},
		ParseActions: []ParseActionEntry{
			{},
			{Actions: []ParseAction{{Type: ParseActionReduce}}},
			{Actions: []ParseAction{{Type: ParseActionShift}}},
			{Actions: []ParseAction{{Type: ParseActionShift, Extra: true}}},
			{Actions: []ParseAction{{Type: ParseActionShift}}},
		},
		ParseTable: [][]uint16{
			make([]uint16, 5),
			{1, 0, 2, 3, 0},
			{1, 0, 2, 0, 4},
		},
	})

	RepairNoLookaheadLexModes(lang)

	if got := lang.lexModes()[1].LexStateIndex(); got != noLookaheadLexState {
		t.Fatalf("LexModes[1].LexState = %d, want %d", got, noLookaheadLexState)
	}
	if got := lang.lexModes()[2].LexStateIndex(); got != 9 {
		t.Fatalf("LexModes[2].LexState = %d, want 9", got)
	}
}

func TestRepairNoLookaheadOversizedTokenCount(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		TokenCount:  65536,
		SymbolCount: 65536,
		StateCount:  1,
		LexModes:    []LexMode{{LexState: 7}},
		ParseActions: []ParseActionEntry{
			{},
			{Actions: []ParseAction{{Type: ParseActionReduce, Extra: true}}},
		},
		ParseTable: [][]uint16{{1}},
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		RepairNoLookaheadLexModes(lang)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RepairNoLookaheadLexModes did not terminate for TokenCount=65536")
	}
	if got := lang.lexModes()[0].LexStateIndex(); got != 7 {
		t.Fatalf("LexModes[0].LexState = %d, want unchanged 7 for an unrepresentable token domain", got)
	}
}
