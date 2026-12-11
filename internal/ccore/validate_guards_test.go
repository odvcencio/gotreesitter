package ccore_test

import (
	"errors"
	"math"
	"testing"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

func validateGuardTables(stateCount uint32) *ccore.Tables {
	return &ccore.Tables{
		InitialState: 1,
		StateCount:   stateCount,
		LexModes:     make([]ccore.LexMode, stateCount),
		LexStates:    []ccore.LexDFAState{{Default: -1, EOF: -1}},
	}
}

// TestValidateGuardInitialStateAtStateCount: a one-state table whose initial
// state is 1 has no lex mode for that state and must be refused.
func TestValidateGuardInitialStateAtStateCount(t *testing.T) {
	p, err := ccore.NewParser(ccore.Config{Tables: validateGuardTables(1)})
	if err == nil || p != nil {
		t.Fatalf("one-state table accepted (parser %v, error %v)", p, err)
	}
	if !errors.Is(err, ccore.ErrInitialStateOutOfRange) {
		t.Errorf("error %q is not %q", err, ccore.ErrInitialStateOutOfRange)
	}
	if _, err := ccore.NewParser(ccore.Config{Tables: validateGuardTables(2)}); err != nil {
		t.Errorf("two-state table refused: %v", err)
	}
	for _, g := range loadGoldens(t) {
		if _, err := ccore.NewParser(ccore.Config{Tables: g.Tables}); err != nil {
			t.Errorf("%s: valid golden refused: %v", g.Name, err)
		}
	}
}

// TestValidateGuardSmallBaseOutOfRange: a negative base, a base beyond the
// state count, and a base plus small rows beyond the state count are refused.
func TestValidateGuardSmallBaseOutOfRange(t *testing.T) {
	cases := []struct {
		name  string
		apply func(*ccore.Tables)
	}{
		{"negative", func(tbl *ccore.Tables) { tbl.SmallBase = -1 }},
		{"beyond state count", func(tbl *ccore.Tables) { tbl.SmallBase = 3 }},
		{"base plus small rows beyond state count", func(tbl *ccore.Tables) {
			tbl.SmallBase = 2
			tbl.SmallMap = []uint32{0}
			tbl.Small = []uint16{0}
			tbl.SmallTokenLookup = [][]uint16{nil}
		}},
	}
	for _, tc := range cases {
		tbl := validateGuardTables(2)
		tc.apply(tbl)
		p, err := ccore.NewParser(ccore.Config{Tables: tbl})
		if err == nil || p != nil {
			t.Errorf("%s: accepted (parser %v, error %v)", tc.name, p, err)
			continue
		}
		if !errors.Is(err, ccore.ErrSmallBase) {
			t.Errorf("%s: error %q is not %q", tc.name, err, ccore.ErrSmallBase)
		}
	}
	// A base that lands exactly on the state count with its small rows passes.
	tbl := validateGuardTables(2)
	tbl.SmallBase = 1
	tbl.SmallMap = []uint32{0}
	tbl.Small = []uint16{0}
	tbl.SmallTokenLookup = [][]uint16{nil}
	if _, err := ccore.NewParser(ccore.Config{Tables: tbl}); err != nil {
		t.Errorf("base plus small rows at the state count refused: %v", err)
	}
}

// TestValidateGuardSmallOffsetMaxUint32: an out-of-range small-table offset
// is skipped by validation and by Prepare instead of indexing the table with
// it (the 32-bit signed-conversion case), so the parser is still built.
func TestValidateGuardSmallOffsetMaxUint32(t *testing.T) {
	tbl := validateGuardTables(2)
	tbl.SmallMap = []uint32{math.MaxUint32}
	tbl.Small = []uint16{0}
	if _, err := ccore.NewParser(ccore.Config{Tables: tbl}); err != nil {
		t.Fatalf("MaxUint32 small offset refused, want it skipped: %v", err)
	}

	flat := &ccore.Tables{
		InitialState: 1,
		StateCount:   2,
		TokenCount:   1,
		Meta:         []ccore.SymbolMeta{{}},
		LexModes:     make([]ccore.LexMode, 2),
		LexStates:    []ccore.LexDFAState{{Default: -1, EOF: -1}},
		SmallMap:     []uint32{math.MaxUint32},
		Small:        []uint16{0},
	}
	flat.Prepare()
}

// TestValidateGuardSmallOffsetMaxUint32ActionIndex: the action lookup treats
// an out-of-range small-table offset as no entry instead of narrowing it to a
// negative int and indexing with it (the 32-bit case).
func TestValidateGuardSmallOffsetMaxUint32ActionIndex(t *testing.T) {
	tbl := validateGuardTables(2)
	tbl.SmallMap = []uint32{math.MaxUint32}
	tbl.Small = []uint16{0}
	if _, err := ccore.NewParser(ccore.Config{Tables: tbl}); err != nil {
		t.Fatalf("MaxUint32 small offset refused, want it skipped: %v", err)
	}
	for sym := ccore.Symbol(0); sym < 2; sym++ {
		if got := tbl.ActionIndex(0, sym); got != 0 {
			t.Errorf("ActionIndex(0, %d) = %d, want 0", sym, got)
		}
	}
}
