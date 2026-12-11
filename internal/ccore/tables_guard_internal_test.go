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
