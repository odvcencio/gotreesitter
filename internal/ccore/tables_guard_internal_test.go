package ccore

import (
	"errors"
	"math"
	"strconv"
	"testing"
)

// TestForEachLookaheadSmallOffsetMaxUint32: the recovery path's lookahead walk
// treats an out-of-range small-table offset as no entry.
func TestForEachLookaheadSmallOffsetMaxUint32(t *testing.T) {
	tbl := &Tables{
		InitialState: 1,
		StateCount:   2,
		LexModes:     make([]LexMode, 2),
		LexStates:    []LexDFAState{{Default: -1, EOF: -1}},
		SmallMap:     []uint32{math.MaxUint32},
		Small:        []uint16{0},
	}
	tbl.Prepare()
	p := &Parser{t: tbl}
	p.forEachLookahead(0, func(sym Symbol, value uint16) {
		t.Errorf("visited symbol %d (value %d), want no entries", sym, value)
	})
}

// TestPrepareSmallBaseHugeSkipsRowCache: Prepare runs before validation, so a
// huge SmallBase must not size the row cache; NewParser then refuses it. The
// 1<<20 base fails fast without the guard; 1<<40 is the 64-bit case.
func TestPrepareSmallBaseHugeSkipsRowCache(t *testing.T) {
	if strconv.IntSize < 64 {
		t.Skip("needs a 64-bit int for SmallBase 1<<40")
	}
	for _, shift := range []uint{20, 40} {
		base := 1 << shift
		build := func() *Tables {
			return &Tables{
				InitialState:     1,
				StateCount:       2,
				LexModes:         make([]LexMode, 2),
				LexStates:        []LexDFAState{{Default: -1, EOF: -1}},
				SmallBase:        base,
				SmallMap:         []uint32{0},
				Small:            []uint16{0},
				SmallTokenLookup: [][]uint16{{0, 1}},
			}
		}
		tbl := build()
		tbl.Prepare()
		if n := len(tbl.rowTable); uint64(n) > uint64(tbl.StateCount) {
			t.Fatalf("base 1<<%d: row cache has %d rows, want at most %d", shift, n, tbl.StateCount)
		}
		if _, err := NewParser(Config{Tables: build()}); !errors.Is(err, ErrSmallBase) {
			t.Fatalf("base 1<<%d: NewParser error %v, want %v", shift, err, ErrSmallBase)
		}
	}
}

// TestTableLookupRejectsUnrepresentableState: on 32-bit targets, a state
// that does not fit in int must not narrow to a negative index.
func TestTableLookupRejectsUnrepresentableState(t *testing.T) {
	hugeStates := []uint32{0x80000000, 0xffffffff}
	check := func(name string, tbl *Tables, wantHugeGoto map[uint32]uint32) {
		for _, state := range hugeStates {
			if got := tbl.ActionIndex(state, 1); got != 0 {
				t.Fatalf("%s: ActionIndex(%#x, 1) = %d, want 0", name, state, got)
			}
			if got, want := tbl.Goto(state, 16), wantHugeGoto[state]; got != want {
				t.Fatalf("%s: Goto(%#x, 16) = %d, want %d", name, state, got, want)
			}
		}
	}

	check("zero value", &Tables{}, nil)

	dense := &Tables{
		TokenCount:   2,
		StateCount:   2,
		InitialState: 1,
		DenseLimit:   2,
		Dense:        [][]uint16{{0, 1, 2}, {0, 2, 3}},
	}
	check("small dense", dense, nil)
	if got := dense.ActionIndex(1, 1); got != 2 {
		t.Fatalf("dense ActionIndex(1, 1) = %d, want 2", got)
	}
	if got := dense.Goto(1, 2); got != 3 {
		t.Fatalf("dense Goto(1, 2) = %d, want 3", got)
	}

	prepared := linTables(t)
	prepared.Prepare()
	if len(prepared.flatTable) == 0 {
		t.Fatal("setup: prepared table has no flat storage")
	}
	check("prepared flat", prepared, nil)
	if got := prepared.ActionIndex(10, 1); got != 7 {
		t.Fatalf("prepared ActionIndex(10, 1) = %d, want 7", got)
	}
	if got := prepared.Goto(10, 16); got != 29 {
		t.Fatalf("prepared Goto(10, 16) = %d, want 29", got)
	}

	sparse := linTables(t)
	sparse.Prepare()
	sparse.flatTable = nil
	sparse.flatStates = 0
	sparse.flatCols = 0
	check("sparse flat disabled", sparse, nil)
	if got := sparse.ActionIndex(10, 1); got != 7 {
		t.Fatalf("sparse ActionIndex(10, 1) = %d, want 7", got)
	}
	if got := sparse.Goto(10, 16); got != 29 {
		t.Fatalf("sparse Goto(10, 16) = %d, want 29", got)
	}

	// A valid large-state goto stays reachable: LargeStateGotos is keyed
	// by the original uint32 state and is consulted before any guard.
	large := &Tables{
		TokenCount:   16,
		StateCount:   2,
		InitialState: 1,
		DenseLimit:   1,
		Dense:        [][]uint16{{0, 1}},
		LargeStateGotos: map[uint64]uint32{
			uint64(0x80000000)<<32 | 16: 77,
			uint64(0xffffffff)<<32 | 16: 88,
		},
	}
	check("large-state goto", large, map[uint32]uint32{0x80000000: 77, 0xffffffff: 88})
	if got := large.ActionIndex(0, 1); got != 1 {
		t.Fatalf("large ActionIndex(0, 1) = %d, want 1", got)
	}
}
