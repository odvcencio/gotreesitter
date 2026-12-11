package lexbuild

import "testing"

func TestProductionKeyBytes_ExactBudget(t *testing.T) {
	for _, n := range []int{0, 1, 2, 5} {
		s := &flattenState{seen: map[string]bool{}}
		steps := make([]ProductionStep, n)
		key := s.productionKey(0, false, steps)
		if len(key) != productionKeyBytes(n) {
			t.Fatalf("n=%d: len(productionKey) = %d, productionKeyBytes = %d, want them equal", n, len(key), productionKeyBytes(n))
		}
		if productionKeyBytes(n) != 5+30*n {
			t.Fatalf("n=%d: productionKeyBytes = %d, want %d", n, productionKeyBytes(n), 5+30*n)
		}
	}

	// A production whose key is exactly at the remaining budget is accepted.
	n := 3
	keyLen := 5 + 30*n
	withLimit(t, bFlattenKeyBytes, int64(keyLen))
	s := &flattenState{
		seen:  map[string]bool{},
		steps: make([]ProductionStep, n),
	}
	out := &SyntaxGrammar{}
	if err := guardSize(func() { s.emitReady(out, 0, false) }); err != nil {
		t.Fatalf("emitReady at exactly the key budget: %v, want acceptance", err)
	}
	if len(out.Productions) != 1 {
		t.Fatalf("len(Productions) = %d, want 1", len(out.Productions))
	}
}
