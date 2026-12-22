package engine

import (
	"slices"
	"testing"
)

func TestReadTableRow(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		TokenCount:      3,
		SymbolCount:     6,
		StateCount:      6,
		LargeStateCount: 2,
		ParseTable:      [][]uint16{{0, 7, 8}, {1, 2, 3, 4, 5, 6}},
		SmallParseTable: []uint16{
			2, 11, 2, 1, 4, 12, 3, 0, 4, 5, // two groups; the first one decides symbol 4
			1, 13, 2, 9, 2, // symbol 9 does not exist
			3, 14, 9, 3, // cut off
		},
		SmallParseTableMap: []uint32{0, 10, 15, 99},
	})
	for state, want := range [][]uint16{
		{0, 7, 8, 0, 0, 0},
		{1, 2, 3, 4, 5, 6},
		{12, 11, 0, 0, 11, 12},
		{0, 0, 13, 0, 0, 0},
		{0, 0, 0, 14, 0, 0},
		{0, 0, 0, 0, 0, 0}, // its offset is outside the table
		{0, 0, 0, 0, 0, 0}, // no such state
	} {
		row := []uint16{9, 9, 9, 9, 9, 9}
		if lang.readTableRow(StateID(state), row); !slices.Equal(row, want) {
			t.Errorf("state %d: row %v, want %v", state, row, want)
		}
	}
}

func TestGotoTarget(t *testing.T) {
	fields := LanguageFields{
		TokenCount:      2,
		SymbolCount:     4,
		StateCount:      70002,
		InitialState:    1,
		ParseActions:    []ParseActionEntry{{}, {Actions: []ParseAction{{Type: ParseActionShift, State: 10}}}, {Actions: []ParseAction{{Type: ParseActionReduce}}}},
		LargeStateGotos: map[uint64]StateID{largeStateGotoKey(1, 3): 70001},
	}
	handBuilt := fields
	handBuilt.InitialState = 0
	for _, c := range []struct {
		name   string
		fields *LanguageFields
		state  StateID
		sym    Symbol
		cell   uint16
		want   StateID
	}{
		{"a large goto needs no cell", &fields, 1, 3, 0, 70001},
		{"the cell of a nonterminal is a state", &fields, 1, 2, 5, 5},
		{"the cell of a terminal is an action", &fields, 1, 1, 1, 10},
		{"a reduce action leads nowhere", &fields, 1, 1, 2, 0},
		{"an action outside the table leads nowhere", &fields, 1, 1, 9, 0},
		{"an empty cell leads nowhere", &fields, 1, 2, 0, 0},
		{"a hand-built nonterminal has an action", &handBuilt, 1, 2, 1, 10},
	} {
		if got := NewLanguage(c.fields).gotoTarget(c.state, c.sym, c.cell); got != c.want {
			t.Errorf("%s: got state %d, want %d", c.name, got, c.want)
		}
	}
}

func TestCcoreBindCheckTablesPreservesShiftFirstGoto(t *testing.T) {
	lang := NewLanguage(&LanguageFields{
		LanguageName:    "shift_first_goto",
		TokenCount:      2,
		SymbolCount:     3,
		StateCount:      2,
		InitialState:    1,
		LargeStateCount: 2,
		SymbolNames:     []string{"end", "tok", "S"},
		SymbolMetadata: []SymbolMetadata{
			{},
			{Visible: true, Named: true},
			{Visible: true, Named: true},
		},
		ParseTable: [][]uint16{
			{0, 0, 0},
			{0, 1, 0},
		},
		ParseActions: []ParseActionEntry{
			{},
			{Actions: []ParseAction{
				{Type: ParseActionShift, State: 10},
				{Type: ParseActionReduce, Symbol: 2, ChildCount: 1},
			}},
		},
		LexModes: []LexMode{{}, {}},
	})

	checked, differ, err := ccoreBindCheckTables(lang)
	if err != nil {
		t.Fatalf("ccoreBindCheckTables: %v", err)
	}
	if checked == 0 {
		t.Fatal("ccoreBindCheckTables checked = 0, want > 0")
	}
	if differ != 0 {
		t.Fatalf("ccoreBindCheckTables differ = %d, want 0", differ)
	}
	tbl := ccoreTablesFor(lang)
	if got := tbl.Goto(1, 1); got != 10 {
		t.Fatalf("ccore Tables.Goto(1, 1) = %d, want 10", got)
	}
	if got := tbl.Actions[1].Actions; len(got) != 2 || got[0].Type != 1 || got[1].Type != 0 {
		t.Fatalf("ccore Actions[1] order = %+v, want [Reduce, Shift]", got)
	}
}
