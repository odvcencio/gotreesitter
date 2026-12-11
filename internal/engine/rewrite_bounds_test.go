package engine

import (
	"math"
	"testing"
)

func TestCheckRewriteBoundsLimit(t *testing.T) {
	if err := checkRewriteBounds(math.MaxUint32, 0, math.MaxUint32); err != nil {
		t.Fatalf("at limit: %v", err)
	}
	if err := checkRewriteBounds(math.MaxUint32-1, 0, math.MaxUint32-1); err != nil {
		t.Fatalf("below limit: %v", err)
	}
	if err := checkRewriteBounds(uint64(math.MaxUint32)+1, 0); err == nil {
		t.Error("source length above limit: want error, got nil")
	}
	if err := checkRewriteBounds(10, uint64(math.MaxUint32)+1); err == nil {
		t.Error("edit offset above limit: want error, got nil")
	}
	if err := checkRewriteBounds(10, 0, uint64(math.MaxUint32)+100); err == nil {
		t.Error("second edit offset above limit: want error, got nil")
	}
}

func TestCheckRewriteOutputBoundsGeneratedOffsets(t *testing.T) {
	// Inserting one byte at the end of a MaxUint32-byte source would wrap
	// NewEndByte to 0 in uint32 arithmetic.
	if err := checkRewriteOutputBounds(math.MaxUint32, []rewriteSpan{{start: math.MaxUint32, end: math.MaxUint32, newLen: 1}}); err == nil {
		t.Error("insert past limit: want error, got nil")
	}
	if err := checkRewriteOutputBounds(math.MaxUint32-1, []rewriteSpan{{start: math.MaxUint32 - 1, end: math.MaxUint32 - 1, newLen: 1}}); err != nil {
		t.Errorf("insert reaching limit: %v", err)
	}
	// A growing early edit pushes the copied tail past the limit.
	if err := checkRewriteOutputBounds(math.MaxUint32-1, []rewriteSpan{{start: 0, end: 0, newLen: 2}}); err == nil {
		t.Error("output length past limit: want error, got nil")
	}
	if err := checkRewriteOutputBounds(math.MaxUint32-1, []rewriteSpan{{start: 0, end: 1, newLen: 2}}); err != nil {
		t.Errorf("output length at limit: %v", err)
	}
}
