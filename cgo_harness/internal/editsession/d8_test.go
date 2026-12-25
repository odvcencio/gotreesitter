package editsession

import (
	"slices"
	"testing"
)

func d8Input() D8Input {
	return D8Input{
		GoIncrementalDigest: "A", GoFreshDigest: "A",
		CIncrementalDigest: "A", CFreshDigest: "A",
		GoIncrementalAvailable: true, GoFreshAvailable: true,
		CIncrementalAvailable: true, CFreshAvailable: true,
	}
}

func TestD8StepDecision(t *testing.T) {
	tests := []struct {
		name       string
		mutate     func(*D8Input)
		comparison D8Comparison
		pass       bool
		failed     []string
		missing    []string
		split      bool
	}{
		{
			name:       "clean all match",
			comparison: D8ComparisonClean, pass: true,
		},
		{
			name: "clean C split is diagnostic only",
			mutate: func(in *D8Input) {
				in.CIncrementalDigest = "B"
			},
			comparison: D8ComparisonClean, pass: true,
		},
		{
			name: "clean Go incremental diverges from Go fresh",
			mutate: func(in *D8Input) {
				in.GoIncrementalDigest = "B"
			},
			comparison: D8ComparisonClean, pass: false,
			failed: []string{"go_incremental_equals_go_fresh"},
		},
		{
			name: "clean Go fresh diverges from C fresh",
			mutate: func(in *D8Input) {
				in.GoFreshDigest = "B"
				in.GoIncrementalDigest = "B"
			},
			comparison: D8ComparisonClean, pass: false,
			failed: []string{"go_fresh_equals_c_fresh"},
		},
		{
			name: "no certificate C split stays diagnostic",
			mutate: func(in *D8Input) {
				// ErrReuse defaults to false: no certificate.
				in.GoIncrementalHasError, in.GoFreshHasError = true, true
				in.CIncrementalHasError, in.CFreshHasError = true, true
				in.CIncrementalDigest = "B"
				in.GoIncrementalDigest = "B"
				in.GoFreshDigest = "B"
				in.CFreshDigest = "B"
			},
			comparison: D8ComparisonClean, pass: true,
		},
		{
			name: "ErrReuse C A/B with Go A/B passes",
			mutate: func(in *D8Input) {
				in.ErrReuse = true
				in.GoIncrementalHasError, in.GoFreshHasError = true, true
				in.CIncrementalHasError, in.CFreshHasError = true, true
				in.CIncrementalDigest = "A"
				in.CFreshDigest = "B"
				in.GoIncrementalDigest = "A"
				in.GoFreshDigest = "B"
			},
			comparison: D8ComparisonErrReuse, pass: true, split: true,
		},
		{
			name: "ErrReuse C A/B with Go B/B fails",
			mutate: func(in *D8Input) {
				in.ErrReuse = true
				in.GoIncrementalHasError, in.GoFreshHasError = true, true
				in.CIncrementalHasError, in.CFreshHasError = true, true
				in.CIncrementalDigest = "A"
				in.CFreshDigest = "B"
				in.GoIncrementalDigest = "B"
				in.GoFreshDigest = "B"
			},
			comparison: D8ComparisonErrReuse, pass: false,
			failed: []string{"go_incremental_equals_c_incremental"},
			split:  true,
		},
		{
			name: "ErrReuse repair with C's incremental tree fails",
			mutate: func(in *D8Input) {
				in.ErrReuse = true
				in.CIncrementalDigest = "B"
				in.GoIncrementalDigest = "B"
			},
			comparison: D8ComparisonClean, pass: false,
			failed: []string{"go_incremental_equals_go_fresh"},
		},
		{
			name: "ErrReuse repair in which only incremental C has an error",
			mutate: func(in *D8Input) {
				in.ErrReuse = true
				in.CIncrementalHasError = true
				in.CIncrementalDigest = "B"
			},
			comparison: D8ComparisonClean, pass: true,
		},
		{
			name: "ErrReuse new-only error via Go fresh",
			mutate: func(in *D8Input) {
				in.ErrReuse = true
				in.GoFreshHasError = true
				in.CFreshHasError = true
				in.GoIncrementalHasError = true
				in.CIncrementalHasError = true
			},
			comparison: D8ComparisonErrReuse, pass: true,
		},
		{
			name: "ErrReuse clean step uses clean comparison",
			mutate: func(in *D8Input) {
				in.ErrReuse = true
				in.CIncrementalDigest = "B"
			},
			comparison: D8ComparisonClean, pass: true,
		},
		{
			name: "missing incremental C on ErrReuse error step fails",
			mutate: func(in *D8Input) {
				in.ErrReuse = true
				in.GoIncrementalHasError, in.GoFreshHasError, in.CFreshHasError = true, true, true
				in.CIncrementalAvailable = false
				in.CIncrementalDigest = ""
			},
			comparison: D8ComparisonErrReuse, pass: false,
			missing: []string{"c_incremental_digest"},
		},
		{
			name: "missing incremental C on clean step is not required",
			mutate: func(in *D8Input) {
				in.CIncrementalAvailable = false
				in.CIncrementalDigest = ""
			},
			comparison: D8ComparisonClean, pass: true,
		},
		{
			name: "missing fresh C fails",
			mutate: func(in *D8Input) {
				in.CFreshAvailable = false
				in.CFreshDigest = ""
			},
			comparison: D8ComparisonClean, pass: false,
			missing: []string{"c_fresh_digest"},
		},
		{
			name: "missing Go fresh fails",
			mutate: func(in *D8Input) {
				in.GoFreshAvailable = false
				in.GoFreshDigest = ""
			},
			comparison: D8ComparisonClean, pass: false,
			missing: []string{"go_fresh_digest"},
		},
		{
			name: "an error that only fresh C has fails",
			mutate: func(in *D8Input) {
				in.ErrReuse = true
				in.CFreshHasError = true // Go fresh is clean, digests still match.
			},
			comparison: D8ComparisonClean, pass: false,
			failed: []string{"go_fresh_error_agrees_c_fresh"},
		},
		{
			name: "incremental error state discrepancy on ErrReuse step fails",
			mutate: func(in *D8Input) {
				in.ErrReuse = true
				in.GoIncrementalHasError = true
				// C incremental reports no error.
			},
			comparison: D8ComparisonErrReuse, pass: false,
			failed: []string{"go_incremental_error_agrees_c_incremental"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := d8Input()
			if tc.mutate != nil {
				tc.mutate(&in)
			}
			got := DecideD8(in)
			if got.Comparison != tc.comparison {
				t.Fatalf("Comparison = %q, want %q (verdict %+v)", got.Comparison, tc.comparison, got)
			}
			if got.Pass != tc.pass {
				t.Fatalf("Pass = %v, want %v (verdict %+v)", got.Pass, tc.pass, got)
			}
			if !slices.Equal(got.FailedComparisons, tc.failed) {
				t.Fatalf("FailedComparisons = %v, want %v", got.FailedComparisons, tc.failed)
			}
			if !slices.Equal(got.Missing, tc.missing) {
				t.Fatalf("Missing = %v, want %v", got.Missing, tc.missing)
			}
			if got.CPermittedSplit != tc.split {
				t.Fatalf("CPermittedSplit = %v, want %v (verdict %+v)", got.CPermittedSplit, tc.split, got)
			}
		})
	}
}
