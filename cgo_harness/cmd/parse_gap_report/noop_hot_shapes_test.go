//go:build cgo && treesitter_c_parity

package main

import "testing"

func TestNoopEditRowsExcludeSetupHotShapes(t *testing.T) {
	r, err := runnerForLanguage("c", registryEntries(), map[string]*runner{}, 5)
	if err != nil {
		t.Fatalf("runnerForLanguage(c): %v", err)
	}
	defer r.close()
	if r.hotShapeLimit <= 0 {
		t.Fatalf("hotShapeLimit = %d, want > 0", r.hotShapeLimit)
	}
	source := []byte("int f(void) { T *x; return (a)(b); }\n")

	full := measureMode(r, "go_full", source, 1, nil, nil)
	if full.err != nil {
		t.Fatalf("go_full measureMode: %v", full.err)
	}
	if len(full.runtime.HotAmbiguities) == 0 {
		t.Fatalf("precondition: go_full HotAmbiguities is empty, want non-empty for %q (runtime=%+v)", source, full.runtime)
	}

	noop := measureMode(r, "go_noop_incremental", source, 1, nil, nil)
	if noop.err != nil {
		t.Fatalf("go_noop_incremental measureMode: %v", noop.err)
	}
	if noop.runtime.Tokens != 0 || noop.runtime.ParseWallNS != 0 {
		t.Fatalf("precondition: noop row Tokens=%d ParseWallNS=%d, want 0/0 (runtime=%+v)", noop.runtime.Tokens, noop.runtime.ParseWallNS, noop.runtime)
	}
	if len(noop.runtime.HotAmbiguities) != 0 {
		t.Fatalf("noop HotAmbiguities = %v, want empty (setup parse leaked into row)", noop.runtime.HotAmbiguities)
	}
	if len(noop.runtime.HotMergeStates) != 0 {
		t.Fatalf("noop HotMergeStates = %v, want empty (setup parse leaked into row)", noop.runtime.HotMergeStates)
	}
	if len(noop.runtime.HotReduceChains) != 0 || len(noop.runtime.HotReduceChainRuns) != 0 {
		t.Fatalf("noop reduce hot shapes = %v/%v, want empty", noop.runtime.HotReduceChains, noop.runtime.HotReduceChainRuns)
	}
	if noop.runtime.Iterations != 0 || noop.runtime.MaxStacksSeen != 0 || noop.runtime.SingleStackTokens != 0 || noop.runtime.MultiStackTokens != 0 || noop.runtime.StopReason != "" {
		t.Fatalf("noop runtime-derived counters Iterations=%d MaxStacksSeen=%d Single=%d Multi=%d StopReason=%q, want all zero (setup parse leaked)", noop.runtime.Iterations, noop.runtime.MaxStacksSeen, noop.runtime.SingleStackTokens, noop.runtime.MultiStackTokens, noop.runtime.StopReason)
	}
}
