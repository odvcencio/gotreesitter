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
