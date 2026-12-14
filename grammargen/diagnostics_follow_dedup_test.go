package grammargen

import (
	"reflect"
	"testing"
)

// TestFollowTokensDedupRepeatedLHS verifies that deduplicating the goto
// walk per distinct LHS within a state (A7-31) preserves the follow set
// exactly: a state reducing the same LHS on three lookaheads must yield
// the same sorted terminals as a state reducing each LHS once, and the
// reused scratch state must not leak from one call into the next.
func TestFollowTokensDedupRepeatedLHS(t *testing.T) {
	const (
		tokA       = 1
		tokB       = 2
		tokC       = 3
		tokD       = 4
		nontermN   = 5
		nontermM   = 6
		tokenCount = 5

		dupState    = 1 // N on three lookaheads, M on one
		singleState = 2 // N and M once each
		gotoNState  = 3 // terminals tokA, tokB
		gotoMState  = 4 // terminals tokC, tokD
	)
	tables := &LRTables{
		StateCount: 5,
		ActionTable: map[int]map[int][]lrAction{
			dupState: {
				tokA: {{kind: lrReduce, prodIdx: 0, lhsSym: nontermN}},
				tokB: {{kind: lrReduce, prodIdx: 1, lhsSym: nontermN}},
				tokC: {{kind: lrReduce, prodIdx: 0, lhsSym: nontermN}},
				tokD: {{kind: lrReduce, prodIdx: 2, lhsSym: nontermM}},
			},
			singleState: {
				tokA: {{kind: lrReduce, prodIdx: 0, lhsSym: nontermN}},
				tokD: {{kind: lrReduce, prodIdx: 2, lhsSym: nontermM}},
			},
			gotoNState: {
				tokA: {{kind: lrShift, state: 0}},
				tokB: {{kind: lrShift, state: 0}},
			},
			gotoMState: {
				tokC: {{kind: lrShift, state: 0}},
				tokD: {{kind: lrShift, state: 0}},
			},
		},
		GotoTable: map[int]map[int]int{
			0: {nontermN: gotoNState, nontermM: gotoMState},
		},
	}
	want := []int{tokA, tokB, tokC, tokD}

	follow := buildFollowTokensFunc(tables, tokenCount)
	if follow == nil {
		t.Fatal("buildFollowTokensFunc returned nil")
	}
	dupGot := follow(dupState)
	if !reflect.DeepEqual(dupGot, want) {
		t.Fatalf("follow(%d) with repeated LHS = %v, want exact %v", dupState, dupGot, want)
	}
	// singleState shares both LHS symbols with dupState, so this also
	// fails if the reused scratch set is not cleared between calls.
	singleGot := follow(singleState)
	if !reflect.DeepEqual(singleGot, want) {
		t.Fatalf("follow(%d) with each reduce once = %v, want exact %v", singleState, singleGot, want)
	}
	if !reflect.DeepEqual(dupGot, singleGot) {
		t.Fatalf("follow(%d) = %v, want equal to follow(%d) = %v", dupState, dupGot, singleState, singleGot)
	}
	// Repeat calls (cache hits) must return the same exact set.
	if got := follow(dupState); !reflect.DeepEqual(got, want) {
		t.Fatalf("follow(%d) second call = %v, want exact %v", dupState, got, want)
	}
	if got := follow(singleState); !reflect.DeepEqual(got, want) {
		t.Fatalf("follow(%d) second call = %v, want exact %v", singleState, got, want)
	}

	// Reverse call order on a fresh closure must give the same sets.
	follow = buildFollowTokensFunc(tables, tokenCount)
	if got := follow(singleState); !reflect.DeepEqual(got, want) {
		t.Fatalf("reverse order follow(%d) = %v, want exact %v", singleState, got, want)
	}
	if got := follow(dupState); !reflect.DeepEqual(got, want) {
		t.Fatalf("reverse order follow(%d) = %v, want exact %v", dupState, got, want)
	}
}
