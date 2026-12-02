package diag

import (
	"testing"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

func TestAmbiguityProfileObserverAndSnapshots(t *testing.T) {
	prof := NewAmbiguityProfile()
	obs := prof.Observer()
	if obs == nil || obs.OnAction == nil || obs.OnCondense == nil {
		t.Fatal("Observer returned incomplete hook")
	}

	var nilProf *AmbiguityProfile
	if nilProf.Observer() != nil {
		t.Fatal("nil AmbiguityProfile should return nil Observer")
	}

	actions := []ccore.Action{
		{Type: ccore.ActionShift, State: 12},
		{Type: ccore.ActionReduce, Symbol: 4, ChildCount: 2, ProductionID: 7},
	}
	obs.OnAction(5, 3, actions, 2)
	obs.OnAction(5, 3, actions, 3)
	obs.OnCondense(true, []uint16{5, 5, 9})
	obs.OnCondense(false, []uint16{5, 9})

	top := prof.SnapshotTop(10)
	if len(top) != 1 {
		t.Fatalf("SnapshotTop len = %d, want 1", len(top))
	}
	if top[0].State != 5 || top[0].Lookahead != 3 || top[0].Hits != 2 || top[0].Forks != 2 || top[0].MultiStackHits != 2 || top[0].StackInMax != 3 || top[0].StackInTotal != 5 {
		t.Fatalf("unexpected top stat: %+v", top[0])
	}
	if len(top[0].Actions) != 2 || top[0].ShiftCount != 1 || top[0].ReduceCount != 1 {
		t.Fatalf("unexpected actions summary: %+v", top[0])
	}

	merges := prof.SnapshotTopMergeStates(10)
	if len(merges) != 2 {
		t.Fatalf("SnapshotTopMergeStates len = %d, want 2", len(merges))
	}
	if merges[0].State != 5 || merges[0].MergeCalls != 1 || merges[0].MergeStacksIn != 2 || merges[0].MergeStacksOut != 1 {
		t.Fatalf("unexpected top merge stat: %+v", merges[0])
	}

	prof.RecordReduceChainStep(7, 2, ccore.Action{Type: ccore.ActionReduce, Symbol: 9, ChildCount: 1, ProductionID: 3}, 4, 150)
	prof.RecordReduceChainRun(7, 2, 11, 2, 4, 4, 3, 150, ReduceChainStopShift)
	totals := prof.SnapshotReduceChainTotals()
	if totals.ReduceChainRuns != 1 || totals.ReduceChainSteps != 4 || totals.ReduceChainStopShift != 1 {
		t.Fatalf("unexpected reduce chain totals: %+v", totals)
	}
	if len(prof.SnapshotTopReduceChains(5)) != 1 || len(prof.SnapshotTopReduceChainRuns(5)) != 1 {
		t.Fatal("expected reduce chain snapshots to be populated")
	}

	prof.Reset()
	if len(prof.SnapshotTop(10)) != 0 || len(prof.SnapshotTopMergeStates(10)) != 0 || prof.SnapshotReduceChainTotals().ReduceChainRuns != 0 {
		t.Fatal("Reset did not clear all profile maps")
	}
}
