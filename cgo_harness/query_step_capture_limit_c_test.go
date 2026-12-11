//go:build cgo && treesitter_c_parity

package cgoharness

import "testing"

// Pinned C (cgo_harness/internal/coracle/src/query.c:27) defines
// MAX_STEP_CAPTURE_COUNT 3. query_step__add_capture (:987-994) writes the
// first free slot and silently does nothing when all three are taken; its
// only caller (:2960) adds each suffix capture to the pattern's first step
// and, following forward alternative_index links, to each alternative step.
// Step duplication for quantifier loop-backs inside alternations (:3175-3178)
// is a struct copy, so it copies exactly those three ids. The cursor's
// capture routine (:3908-3914) emits at most those three ids. So a 4th+
// capture on one step (or on each alternative step) is dropped by C.
//
// Go must drop the same captures. Each case is compiled with pinned C and
// with gotreesitter's public query API and the capture lists (pattern index,
// capture name, node span, order) are compared exactly via qslCompare.
func TestQueryStepCaptureLimitLockedC(t *testing.T) {
	cases := []struct {
		name  string
		query string
	}{
		{"three-captures", "(identifier) @a @b @c\n"},
		{"four-captures", "(identifier) @a @b @c @d\n"},
		{"five-captures", "(identifier) @a @b @c @d @e\n"},
		{"quantified-four-captures", "((identifier) @a @b @c @d)+\n"},
		{"alternation-four-captures", "[(identifier) (int_literal)] @a @b @c @d\n"},
	}
	var failed []string
	for _, tc := range cases {
		if !qslCompare(t, tc.name, tc.query) {
			failed = append(failed, tc.name)
		}
	}
	if len(failed) > 0 {
		t.Fatalf("Go captures disagree with C for steps with >3 captures in cases %v; see logs above", failed)
	}
}
