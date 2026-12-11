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
