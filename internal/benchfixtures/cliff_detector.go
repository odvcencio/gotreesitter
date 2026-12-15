package benchfixtures

import (
	"fmt"
	"math"
)

// CliffFrontier describes one parser route on one exact source file.
type CliffFrontier struct {
	MaxLive    uint64  `json:"max_live"`
	MultiShare float64 `json:"multi_share"`
	Measured   bool    `json:"measured"`
}

// CliffFailures applies the cliff rule of the performance gate in docs/v1-design.md.
// MultiShare is a fraction in [0, 1]. A declined route has no frontier verdict.
func CliffFailures(goRoute, cOracle CliffFrontier) []string {
	if !goRoute.Measured || !cOracle.Measured {
		return nil
	}
	var failures []string
	// Overflow-safe 2*cOracle.MaxLive+2: saturate at MaxUint64 when the
	// true value would overflow, so any real Go MaxLive is at or below
	// the allowance and cannot spuriously exceed a wrapped-around bound.
	var maxAllowed uint64
	if cOracle.MaxLive <= (math.MaxUint64-2)/2 {
		maxAllowed = 2*cOracle.MaxLive + 2
	} else {
		maxAllowed = math.MaxUint64
	}
	if goRoute.MaxLive > maxAllowed {
		failures = append(failures, fmt.Sprintf("Go live stacks %d exceed 2*C versions+2 (%d)", goRoute.MaxLive, maxAllowed))
	}
	goInvalid := math.IsNaN(goRoute.MultiShare) || goRoute.MultiShare < 0 || goRoute.MultiShare > 1
	cInvalid := math.IsNaN(cOracle.MultiShare) || cOracle.MultiShare < 0 || cOracle.MultiShare > 1
	if goInvalid {
		failures = append(failures, fmt.Sprintf("Go multi-stack share %v is invalid: NaN or outside [0, 1]", goRoute.MultiShare))
	}
	if cInvalid {
		failures = append(failures, fmt.Sprintf("C multi-stack share %v is invalid: NaN or outside [0, 1]", cOracle.MultiShare))
	}
	if !goInvalid && !cInvalid && goRoute.MultiShare > cOracle.MultiShare+0.15 {
		failures = append(failures, fmt.Sprintf("Go multi-stack share %.2f%% exceeds C %.2f%% by more than 15 points", 100*goRoute.MultiShare, 100*cOracle.MultiShare))
	}
	return failures
}
