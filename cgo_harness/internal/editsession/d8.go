package editsession

// D8Comparison identifies which D8 comparison a step was judged under
// (docs/v1-design.md D8). C is pinned tree-sitter; this helper only applies
// that policy to digests already obtained from Go and C parses.
type D8Comparison string

const (
	// D8ComparisonClean requires Go incremental = Go fresh and
	// Go fresh = fresh C.
	D8ComparisonClean D8Comparison = "clean"
	// D8ComparisonErrReuse requires Go incremental = incremental C and
	// Go fresh = fresh C. C's own two results may differ.
	D8ComparisonErrReuse D8Comparison = "err_reuse"
)

// D8Input carries every fact DecideD8 may use for one edit-session step:
// the certificate mode, the old tree's and each result's error state, the
// four tree digests, and whether each digest is available.
type D8Input struct {
	// ErrReuse is true when the grammar's certificate carries ErrReuse.
	ErrReuse        bool
	OldTreeHasError bool

	GoIncrementalHasError bool
	GoFreshHasError       bool
	CIncrementalHasError  bool
	CFreshHasError        bool

	GoIncrementalDigest string
	GoFreshDigest       string
	CIncrementalDigest  string
	CFreshDigest        string

	GoIncrementalAvailable bool
	GoFreshAvailable       bool
	CIncrementalAvailable  bool
	CFreshAvailable        bool
}

// D8Verdict is the outcome of DecideD8: the comparison applied, the literal
// pairwise observations, and each failed or missing required comparison.
type D8Verdict struct {
	Comparison D8Comparison
	Pass       bool

	GoIncrementalEqualsFresh        bool
	CIncrementalEqualsFresh         bool
	GoFreshEqualsCFresh             bool
	GoIncrementalEqualsCIncremental bool
	GoIncrementalEqualsCFresh       bool

	GoFreshErrorAgreesCFresh             bool
	GoIncrementalErrorAgreesCIncremental bool

	CIncrementalAvailable bool
	CFreshAvailable       bool

	// CPermittedSplit reports an ErrReuse error step where pinned C's
	// incremental and fresh digests differ. That split is permitted
	// evidence, not a failure, when the required comparisons pass.
	CPermittedSplit bool

	FailedComparisons []string
	Missing           []string
}

// DecideD8 applies the D8 decision table:
//
//   - Clean, or a step without the ErrReuse certificate: Go incremental =
//     Go fresh and fresh Go = fresh C. Incremental C is diagnostic only.
//   - ErrReuse with an old or resulting error tree (in Go or C, so an
//     error-state discrepancy cannot select the weaker clean comparison):
//     Go incremental = incremental C and Go fresh = fresh C.
//   - A missing required digest fails the step.
//
// Error-state agreement is checked against the corresponding C tree
// whenever that C digest is available.
func DecideD8(in D8Input) D8Verdict {
	v := D8Verdict{
		CIncrementalAvailable:                in.CIncrementalAvailable,
		CFreshAvailable:                      in.CFreshAvailable,
		GoIncrementalEqualsFresh:             in.GoIncrementalAvailable && in.GoFreshAvailable && in.GoIncrementalDigest == in.GoFreshDigest,
		CIncrementalEqualsFresh:              in.CIncrementalAvailable && in.CFreshAvailable && in.CIncrementalDigest == in.CFreshDigest,
		GoFreshEqualsCFresh:                  in.GoFreshAvailable && in.CFreshAvailable && in.GoFreshDigest == in.CFreshDigest,
		GoIncrementalEqualsCIncremental:      in.GoIncrementalAvailable && in.CIncrementalAvailable && in.GoIncrementalDigest == in.CIncrementalDigest,
		GoIncrementalEqualsCFresh:            in.GoIncrementalAvailable && in.CFreshAvailable && in.GoIncrementalDigest == in.CFreshDigest,
		GoFreshErrorAgreesCFresh:             in.GoFreshHasError == in.CFreshHasError,
		GoIncrementalErrorAgreesCIncremental: in.GoIncrementalHasError == in.CIncrementalHasError,
	}

	errorStep := in.ErrReuse && (in.OldTreeHasError || in.GoIncrementalHasError || in.GoFreshHasError || in.CIncrementalHasError || in.CFreshHasError)
	if errorStep {
		v.Comparison = D8ComparisonErrReuse
	} else {
		v.Comparison = D8ComparisonClean
	}
	v.CPermittedSplit = v.Comparison == D8ComparisonErrReuse && in.CIncrementalAvailable && in.CFreshAvailable && !v.CIncrementalEqualsFresh

	missing := func(name string, available bool) {
		if !available {
			v.Missing = append(v.Missing, name)
		}
	}
	missing("go_incremental_digest", in.GoIncrementalAvailable)
	missing("go_fresh_digest", in.GoFreshAvailable)
	if v.Comparison == D8ComparisonErrReuse {
		missing("c_incremental_digest", in.CIncrementalAvailable)
	}
	missing("c_fresh_digest", in.CFreshAvailable)

	fail := func(name string) {
		v.FailedComparisons = append(v.FailedComparisons, name)
	}
	if v.Comparison == D8ComparisonErrReuse {
		if in.GoIncrementalAvailable && in.CIncrementalAvailable && !v.GoIncrementalEqualsCIncremental {
			fail("go_incremental_equals_c_incremental")
		}
	} else {
		if in.GoIncrementalAvailable && in.GoFreshAvailable && !v.GoIncrementalEqualsFresh {
			fail("go_incremental_equals_go_fresh")
		}
	}
	if in.GoFreshAvailable && in.CFreshAvailable && !v.GoFreshEqualsCFresh {
		fail("go_fresh_equals_c_fresh")
	}
	if in.CFreshAvailable && !v.GoFreshErrorAgreesCFresh {
		fail("go_fresh_error_agrees_c_fresh")
	}
	if v.Comparison == D8ComparisonErrReuse && in.CIncrementalAvailable && !v.GoIncrementalErrorAgreesCIncremental {
		fail("go_incremental_error_agrees_c_incremental")
	}

	v.Pass = len(v.Missing) == 0 && len(v.FailedComparisons) == 0
	return v
}
