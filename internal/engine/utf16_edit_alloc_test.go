//go:build !race

package engine

import (
	"runtime"
	"strings"
	"testing"
)

// TestEditUTF16AllocationDoesNotScaleWithDocument checks that EditUTF16
// on a large document does not allocate in proportion to the document
// size. It alternately inserts and deletes one unit just before the
// final digit on identical twin trees, and compares the UTF-16 loop's
// allocation with the equivalent byte Tree.Edit loop's, so the core
// edit's own cost and one-off GC costs amortize and cancel. The
// document is mostly whitespace between the first number and the '+',
// which keeps the tree itself tiny and the core edit path short.
func TestEditUTF16AllocationDoesNotScaleWithDocument(t *testing.T) {
	const spaces = 100_000
	src := "1" + strings.Repeat(" ", spaces) + "+2"
	units := utf16Units(src)
	parser := NewParser(buildArithmeticLanguage())

	parseTwin := func() *Tree {
		t.Helper()
		tree, err := parser.ParseUTF16(units)
		if err != nil || tree == nil {
			t.Fatalf("ParseUTF16 twin: tree=%v err=%v", tree, err)
		}
		return tree
	}

	// Insert a '1' just before the final '2' (making "12"), then delete
	// it again. ASCII units and bytes coincide, so the byte twin edits
	// are identical.
	insertUnit := uint32(len(units) - 1)
	newUnits := make([]uint16, 0, len(units)+1)
	newUnits = append(newUnits, units[:insertUnit]...)
	newUnits = append(newUnits, '1')
	newUnits = append(newUnits, units[insertUnit:]...)
	insertUTF16 := UTF16Edit{
		StartCodeUnit:  insertUnit,
		OldEndCodeUnit: insertUnit,
		NewEndCodeUnit: insertUnit + 1,
	}
	deleteUTF16 := UTF16Edit{
		StartCodeUnit:  insertUnit,
		OldEndCodeUnit: insertUnit + 1,
		NewEndCodeUnit: insertUnit,
	}
	insertByte := InputEdit{
		StartByte:   insertUnit,
		OldEndByte:  insertUnit,
		NewEndByte:  insertUnit + 1,
		StartPoint:  Point{Column: insertUnit},
		OldEndPoint: Point{Column: insertUnit},
		NewEndPoint: Point{Column: insertUnit + 1},
	}
	deleteByte := InputEdit{
		StartByte:   insertUnit,
		OldEndByte:  insertUnit + 1,
		NewEndByte:  insertUnit,
		StartPoint:  Point{Column: insertUnit},
		OldEndPoint: Point{Column: insertUnit + 1},
		NewEndPoint: Point{Column: insertUnit},
	}

	measure := func(fn func()) uint64 {
		runtime.GC()
		var before runtime.MemStats
		runtime.ReadMemStats(&before)
		fn()
		var after runtime.MemStats
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc
	}

	const pairs = 100
	const ops = 2 * pairs

	byteTree := parseTwin()
	defer byteTree.Release()
	// Warm up lazy one-time allocations, ending in the original state.
	byteTree.Edit(insertByte)
	byteTree.Edit(deleteByte)
	byteAlloc := measure(func() {
		for range pairs {
			byteTree.Edit(insertByte)
			byteTree.Edit(deleteByte)
		}
	})
	if got, want := byteTree.RootNode().EndByte(), uint32(len(units)); got != want {
		t.Fatalf("byte tree root end = %d, want %d", got, want)
	}

	utf16Tree := parseTwin()
	defer utf16Tree.Release()
	if !utf16Tree.EditUTF16(insertUTF16, newUnits) || !utf16Tree.EditUTF16(deleteUTF16, units) {
		t.Fatal("warmup EditUTF16 returned false")
	}
	utf16Alloc := measure(func() {
		for range pairs {
			if !utf16Tree.EditUTF16(insertUTF16, newUnits) {
				t.Error("EditUTF16 insert returned false")
				return
			}
			if !utf16Tree.EditUTF16(deleteUTF16, units) {
				t.Error("EditUTF16 delete returned false")
				return
			}
		}
	})
	if got, want := utf16Tree.RootNode().EndByte(), uint32(len(units)); got != want {
		t.Fatalf("utf16 tree root end = %d, want %d", got, want)
	}

	diffPerOp := (int64(utf16Alloc) - int64(byteAlloc)) / ops
	t.Logf("document units=%d ops=%d byteAlloc=%d utf16Alloc=%d diffPerOp=%d", len(units), ops, byteAlloc, utf16Alloc, diffPerOp)
	// A full-document re-encode of 100k units allocates well over 1 MiB
	// per edit in map arrays alone; the segment-sized replacement must
	// stay far below the document size per edit.
	const maxDiffPerOp = 64 * 1024
	if diffPerOp > maxDiffPerOp {
		t.Fatalf("EditUTF16 allocation excess = %d bytes/op, want <= %d (document units=%d)", diffPerOp, maxDiffPerOp, len(units))
	}
}
