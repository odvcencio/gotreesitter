package engine

import (
	"errors"
	"math"
	"testing"
)

func TestCheckUTF16ByteOffsetsLimit(t *testing.T) {
	if err := checkUTF16ByteOffsets(0, math.MaxUint32); err != nil {
		t.Fatalf("at limit: %v", err)
	}
	if err := checkUTF16ByteOffsets(math.MaxUint32-1, math.MaxUint32-1); err != nil {
		t.Fatalf("below limit: %v", err)
	}
	for _, tc := range []struct{ start, end uint64 }{
		{uint64(math.MaxUint32) + 1, 0},
		{0, uint64(math.MaxUint32) + 1},
		{0, uint64(math.MaxUint32) + 100},
	} {
		err := checkUTF16ByteOffsets(tc.start, tc.end)
		if err == nil {
			t.Errorf("offsets (%d,%d): want error, got nil", tc.start, tc.end)
		} else if !errors.Is(err, ErrInvalidUTF16Range) {
			t.Errorf("offsets (%d,%d): error %v does not wrap ErrInvalidUTF16Range", tc.start, tc.end, err)
		}
	}
}

func TestUTF16MeasuredLengthOverflow(t *testing.T) {
	const max32 = uint64(math.MaxUint32)

	// Checked additions around the uint32 limit, including the
	// mathematical width 3*1431655766 = 4294967298.
	width := uint32(1431655766)
	total, ok := addUTF16MeasuredWidth(0, width)
	if !ok || total != 1431655766 {
		t.Fatalf("first width add = %d, %t; want 1431655766, true", total, ok)
	}
	total, ok = addUTF16MeasuredWidth(total, width)
	if !ok || total != 2863311532 {
		t.Fatalf("second width add = %d, %t; want 2863311532, true", total, ok)
	}
	if _, ok := addUTF16MeasuredWidth(total, width); ok {
		t.Fatal("third width add (4294967298) reported ok, want overflow")
	}
	if total, ok := addUTF16MeasuredWidth(max32-1, 1); !ok || total != max32 {
		t.Fatalf("add at limit = %d, %t; want %d, true", total, ok, max32)
	}
	if total, ok := addUTF16MeasuredWidth(max32, 0); !ok || total != max32 {
		t.Fatalf("add zero at limit = %d, %t; want %d, true", total, ok, max32)
	}
	if _, ok := addUTF16MeasuredWidth(max32-1, 2); ok {
		t.Fatal("add past limit reported ok, want overflow")
	}
	if _, ok := addUTF16MeasuredWidth(max32, 1); ok {
		t.Fatal("add one past limit reported ok, want overflow")
	}

	// Exact measurements for representable sources.
	byteLen, point, ok := measureUTF16AsUTF8(utf16Units("é😀\n"))
	if !ok || byteLen != 7 || point != (Point{Row: 1}) {
		t.Fatalf("measure(é😀\\n) = %d, %+v, %t; want 7, {1 0}, true", byteLen, point, ok)
	}
	byteLen, point, ok = measureUTF16AsUTF8(utf16Units("ab\ncd"))
	if !ok || byteLen != 5 || point != (Point{Row: 1, Column: 2}) {
		t.Fatalf("measure(ab\\ncd) = %d, %+v, %t; want 5, {1 2}, true", byteLen, point, ok)
	}
	byteLen, point, ok = measureUTF16AsUTF8(nil)
	if !ok || byteLen != 0 || point != (Point{}) {
		t.Fatalf("measure(nil) = %d, %+v, %t; want 0, {}, true", byteLen, point, ok)
	}
	// A lone surrogate measures as U+FFFD (3 bytes).
	byteLen, point, ok = measureUTF16AsUTF8([]uint16{0xD800})
	if !ok || byteLen != 3 || point != (Point{Column: 3}) {
		t.Fatalf("measure(lone surrogate) = %d, %+v, %t; want 3, {0 3}, true", byteLen, point, ok)
	}

	// Checked point addition at the same limits.
	if got, ok := addPointDeltaChecked(Point{Row: 1, Column: math.MaxUint32}, Point{Column: 0}); !ok || got != (Point{Row: 1, Column: math.MaxUint32}) {
		t.Fatalf("column at limit = %+v, %t; want {%d %d}, true", got, ok, 1, uint64(math.MaxUint32))
	}
	if _, ok := addPointDeltaChecked(Point{Column: math.MaxUint32}, Point{Column: 1}); ok {
		t.Fatal("column past limit reported ok, want overflow")
	}
	if _, ok := addPointDeltaChecked(Point{Row: math.MaxUint32}, Point{Row: 1}); ok {
		t.Fatal("row past limit reported ok, want overflow")
	}
	if got, ok := addPointDeltaChecked(Point{Row: 1, Column: 9}, Point{Row: 1, Column: math.MaxUint32}); !ok || got != (Point{Row: 2, Column: math.MaxUint32}) {
		t.Fatalf("row delta resets column = %+v, %t; want {2 %d}, true", got, ok, uint64(math.MaxUint32))
	}
}
