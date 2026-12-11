package lexbuild

import "testing"

// TestBudgetProbeHelpers_RaiseResetSnapshot covers the exports the
// tablebuild budget probe (TestBudgetProbe_RealGrammars) reads lexbuild's
// budgets through: raising every limit and restoring them, resetting the
// peaks, and the snapshots themselves.
func TestBudgetProbeHelpers_RaiseResetSnapshot(t *testing.T) {
	before := BudgetSnapshots()
	if len(before) != len(allBudgets) {
		t.Fatalf("BudgetSnapshots: %d snapshots for %d budgets", len(before), len(allBudgets))
	}
	for i, s := range before {
		if s.What != allBudgets[i].what || s.Limit != allBudgets[i].limit {
			t.Fatalf("snapshot %d: %+v, want what %q limit %d", i, s, allBudgets[i].what, allBudgets[i].limit)
		}
	}

	allBudgets[0].peak.Store(7)
	ResetBudgetPeaksForTest()
	if got := allBudgets[0].peak.Load(); got != 0 {
		t.Errorf("after ResetBudgetPeaksForTest: peak = %d, want 0", got)
	}

	restore := RaiseAllBudgetLimitsForTest(1 << 62)
	for _, s := range BudgetSnapshots() {
		if s.Limit != 1<<62 {
			t.Errorf("raised %q: limit = %d, want %d", s.What, s.Limit, int64(1<<62))
		}
	}
	restore()
	for i, s := range BudgetSnapshots() {
		if s.Limit != before[i].Limit {
			t.Errorf("restored %q: limit = %d, want %d", s.What, s.Limit, before[i].Limit)
		}
	}
}
