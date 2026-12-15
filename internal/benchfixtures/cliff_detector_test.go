package benchfixtures

import (
	"math"
	"testing"
)

func TestCliffFailuresAtBoundary(t *testing.T) {
	c := CliffFrontier{MaxLive: 4, MultiShare: 0.2, Measured: true}
	if got := CliffFailures(CliffFrontier{MaxLive: 10, MultiShare: 0.35, Measured: true}, c); len(got) != 0 {
		t.Fatalf("boundary failed: %v", got)
	}
	if got := CliffFailures(CliffFrontier{MaxLive: 11, MultiShare: 0.36, Measured: true}, c); len(got) != 2 {
		t.Fatalf("both excesses should fail: %v", got)
	}
	if got := CliffFailures(CliffFrontier{}, c); len(got) != 0 {
		t.Fatalf("declined route failed: %v", got)
	}
}

func TestCliffFailuresOverflowBoundary(t *testing.T) {
	// Saturating cases: 2*c+2 would overflow, so the allowance is
	// MaxUint64 and no Go MaxLive can exceed it. Before the fix the
	// bound wrapped to a small value and these spuriously failed.
	saturating := []uint64{
		math.MaxUint64,
		math.MaxUint64 - 1,
		(math.MaxUint64-2)/2 + 1,
		math.MaxUint64 / 2,
	}
	for _, cMax := range saturating {
		c := CliffFrontier{MaxLive: cMax, MultiShare: 0.2, Measured: true}
		for _, goMax := range []uint64{0, 1, cMax, math.MaxUint64} {
			goRoute := CliffFrontier{MaxLive: goMax, MultiShare: 0.2, Measured: true}
			if got := CliffFailures(goRoute, c); len(got) != 0 {
				t.Errorf("cOracle.MaxLive=%d go.MaxLive=%d: overflow boundary spuriously failed: %v", cMax, goMax, got)
			}
		}
	}
	// Largest cOracle whose 2*c+2 still fits: allowance is MaxUint64-1.
	var cEdge uint64 = (math.MaxUint64 - 2) / 2
	c := CliffFrontier{MaxLive: cEdge, MultiShare: 0.2, Measured: true}
	if got := CliffFailures(CliffFrontier{MaxLive: math.MaxUint64 - 1, MultiShare: 0.2, Measured: true}, c); len(got) != 0 {
		t.Errorf("at exact allowance should pass: %v", got)
	}
	if got := CliffFailures(CliffFrontier{MaxLive: math.MaxUint64, MultiShare: 0.2, Measured: true}, c); len(got) != 1 {
		t.Errorf("one above exact allowance should fail once: %v", got)
	}
}

func TestCliffFailuresInvalidMultiShare(t *testing.T) {
	valid := CliffFrontier{MaxLive: 4, MultiShare: 0.2, Measured: true}
	invalids := []float64{math.NaN(), -0.1, 1.1, math.Inf(1), math.Inf(-1)}
	for _, bad := range invalids {
		// Invalid Go share: exactly one failure (the invalidity),
		// even where the raw excess check would also trip.
		goRoute := CliffFrontier{MaxLive: 4, MultiShare: bad, Measured: true}
		if got := CliffFailures(goRoute, valid); len(got) != 1 {
			t.Errorf("Go MultiShare=%v: got %v, want 1 failure", bad, got)
		}
		// Invalid C share likewise.
		cBad := CliffFrontier{MaxLive: 4, MultiShare: bad, Measured: true}
		if got := CliffFailures(valid, cBad); len(got) != 1 {
			t.Errorf("C MultiShare=%v: got %v, want 1 failure", bad, got)
		}
	}
	// Both invalid.
	bothBad := CliffFrontier{MaxLive: 4, MultiShare: math.NaN(), Measured: true}
	goBad := CliffFrontier{MaxLive: 4, MultiShare: math.NaN(), Measured: true}
	if got := CliffFailures(goBad, bothBad); len(got) != 2 {
		t.Errorf("both NaN: got %v, want 2 failures", got)
	}
	// Boundary values 0 and 1 are valid.
	for _, pair := range [][2]float64{{0, 0}, {1, 1}, {1, 0.9}, {0, 1}} {
		goRoute := CliffFrontier{MaxLive: 4, MultiShare: pair[0], Measured: true}
		cRoute := CliffFrontier{MaxLive: 4, MultiShare: pair[1], Measured: true}
		if got := CliffFailures(goRoute, cRoute); len(got) != 0 {
			t.Errorf("valid shares %v/%v failed: %v", pair[0], pair[1], got)
		}
	}
	// An unmeasured route still has no verdict, even with NaN.
	if got := CliffFailures(CliffFrontier{}, bothBad); len(got) != 0 {
		t.Errorf("declined route with NaN oracle should have no verdict: %v", got)
	}
}
