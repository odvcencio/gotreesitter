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

// TestCheckedConfig: NewParser takes the word of CheckTables for the tables that
// CheckTables read, and for no others.
func TestCheckedConfig(t *testing.T) {
	good, bad := validateGuardTables(2), validateGuardTables(2)
	bad.SmallBase = -1
	checked, err := ccore.Config{Tables: good}.CheckTables()
	if err != nil {
		t.Fatalf("good tables refused: %v", err)
	}
	if _, err := ccore.NewParser(checked); err != nil {
		t.Fatalf("checked config refused: %v", err)
	}
	if _, err := (ccore.Config{}).CheckTables(); !errors.Is(err, ccore.ErrNoTables) {
		t.Errorf("CheckTables without tables: error %v, want %v", err, ccore.ErrNoTables)
	}
	if _, err := ccore.NewParser(ccore.Config{}); !errors.Is(err, ccore.ErrNoTables) {
		t.Errorf("NewParser without tables: error %v, want %v", err, ccore.ErrNoTables)
	}

	other := checked
	other.Tables = bad
	if _, err := ccore.NewParser(other); !errors.Is(err, ccore.ErrSmallBase) {
		t.Errorf("NewParser with other tables than the checked ones: error %v, want %v", err, ccore.ErrSmallBase)
	}
	if other, err = other.CheckTables(); !errors.Is(err, ccore.ErrSmallBase) {
		t.Errorf("CheckTables of bad tables: error %v, want %v", err, ccore.ErrSmallBase)
	}
	if _, err := ccore.NewParser(other); !errors.Is(err, ccore.ErrSmallBase) {
		t.Errorf("NewParser with a config that CheckTables refused: error %v, want %v", err, ccore.ErrSmallBase)
	}

	// The scanner is not part of the tables: each parser needs its own.
	scanned := validateGuardTables(2)
	scanned.ExternalSymbols = []ccore.Symbol{1}
	needs, err := ccore.Config{Tables: scanned}.CheckTables()
	if err != nil {
		t.Fatalf("tables with external symbols refused: %v", err)
	}
	if _, err := ccore.NewParser(needs); !errors.Is(err, ccore.ErrScannerMissing) {
		t.Errorf("NewParser with checked tables and no scanner: error %v, want %v", err, ccore.ErrScannerMissing)
	}
	needs.Scanner = countScanner{calls: new(int)}
	if _, err := ccore.NewParser(needs); err != nil {
		t.Errorf("NewParser with checked tables and a scanner: %v", err)
	}

	// The tables are read once: a second reading would refuse them now.
	good.SmallBase = -1
	if _, err := ccore.NewParser(ccore.Config{Tables: good}); !errors.Is(err, ccore.ErrSmallBase) {
		t.Fatalf("NewParser took unchecked tables: error %v, want %v", err, ccore.ErrSmallBase)
	}
	if _, err := ccore.NewParser(checked); err != nil {
		t.Errorf("NewParser checked the tables again: %v", err)
	}
}
