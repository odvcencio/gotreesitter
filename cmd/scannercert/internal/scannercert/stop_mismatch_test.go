package scannercert

import "testing"

// Equal trees whose parses disagree about stopping early make the report
// not-transparent, so the report must count those sources as divergent.
func TestCompareParsesCountsStopMismatchAsDivergent_Scenario(t *testing.T) {
	want := []parsed{{digest: "a"}, {digest: "b", stoppedEarly: true}, {digest: "c"}}
	got := []parsed{{digest: "a", stoppedEarly: true}, {digest: "b", stoppedEarly: true}, {digest: "c"}}
	info := compareParses(want, got)
	if info.Divergent != 1 {
		t.Fatalf("Divergent = %d, want 1 (source 0 stopped early only when recorded)", info.Divergent)
	}
	if !info.Transparent {
		t.Fatal("Transparent = false, want true: every tree matched")
	}
	if info.StoppedEarly != 2 {
		t.Fatalf("StoppedEarly = %d, want 2", info.StoppedEarly)
	}

	// A source whose tree and stop flag both differ is counted once.
	got[0].digest = "z"
	if info := compareParses(want, got); info.Divergent != 1 || info.Transparent {
		t.Fatalf("parses %+v, want 1 divergent source and not transparent", info)
	}
	if info := compareParses(want, want); info.Divergent != 0 || !info.Transparent {
		t.Fatalf("parses %+v, want 0 divergent and transparent", info)
	}
}
