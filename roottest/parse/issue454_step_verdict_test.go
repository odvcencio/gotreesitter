package parse_test

import "testing"

// TestIssue454StepVerdict pins the committed-regression step classification:
// these inputs keep main's exact incremental-equals-fresh requirement, so
// a divergence is a failure unless a pinned-C replay records that C's
// incremental and fresh results differ for the input and the D8 error
// split allows it.
func TestIssue454StepVerdict(t *testing.T) {
	clean := issue454StepFacts{errReuse: true, incrFullSpan: true}
	mut := func(f func(*issue454StepFacts)) issue454StepFacts { c := clean; f(&c); return c }
	cases := []struct {
		name          string
		facts         issue454StepFacts
		wantProblem   bool
		wantInvariant bool
	}{
		{name: "clean equal", facts: clean},
		{name: "hidden incremental error node on clean history", facts: mut(func(f *issue454StepFacts) {
			f.incrHasErrorNode = true
			f.incrHasError = false
			f.divergence = "root type differs"
		}), wantProblem: true},
		{name: "error step divergence without C witness", facts: mut(func(f *issue454StepFacts) {
			f.oldErr = true
			f.freshErr = true
			f.incrHasErrorNode = true
			f.incrHasError = true
			f.divergence = "root type differs"
		}), wantProblem: true},
		{name: "error step divergence with allowed C witness", facts: mut(func(f *issue454StepFacts) {
			f.oldErr = true
			f.freshErr = true
			f.incrHasErrorNode = true
			f.incrHasError = true
			f.cSplitWitness = true
			f.divergence = "root type differs"
		}), wantInvariant: true},
		{name: "error step with C witness but errreuse off", facts: mut(func(f *issue454StepFacts) {
			f.oldErr = true
			f.errReuse = false
			f.cSplitWitness = true
			f.divergence = "root type differs"
		}), wantProblem: true},
		{name: "error step with C witness but truncated span", facts: mut(func(f *issue454StepFacts) {
			f.oldErr = true
			f.freshErr = true
			f.incrHasError = true
			f.incrFullSpan = false
			f.cSplitWitness = true
			f.divergence = "root type differs"
		}), wantProblem: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			invariantOnly, problem := issue454StepVerdict(tc.facts)
			if tc.wantProblem {
				if problem == "" {
					t.Fatalf("verdict accepted, want problem (invariantOnly=%t)", invariantOnly)
				}
				if invariantOnly {
					t.Fatalf("invalid verdict also marked invariant-only")
				}
				return
			}
			if problem != "" {
				t.Fatalf("problem=%q, want accepted", problem)
			}
			if invariantOnly != tc.wantInvariant {
				t.Fatalf("invariantOnly=%t, want %t", invariantOnly, tc.wantInvariant)
			}
		})
	}
}
