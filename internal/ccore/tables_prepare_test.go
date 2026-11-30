package ccore

import "testing"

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
}
