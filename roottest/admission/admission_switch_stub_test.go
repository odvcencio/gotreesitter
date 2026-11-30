package admission_test

import (
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
)

// TestAdmissionSwitchDefaultBuildFallsBackLoudly proves the fail-closed
// contract after compact scheduler retirement: with the switch on, an eligible
// fresh full parse attempts the retired candidate route, is declined loudly,
// bumps the fallback counter, and returns the correct production tree.
func TestAdmissionSwitchDefaultBuildFallsBackLoudly(t *testing.T) {
	restore := gts.AdmissionCandidateRouteDefault()
	defer gts.SetAdmissionCandidateRouteDefault(restore)
	gts.SetAdmissionCandidateRouteDefault(false)
	gts.ResetAdmissionCandidateCounters()

	parser, source := newAdmissionDFAParser(t)
	parser.SetAdmissionCandidateRoute(true)
	routedBefore, fallbackBefore := gts.AdmissionCandidateCounters()
	tree, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()
	requireCleanFullTree(t, tree, source, "default-build-fallback")

	routedAfter, fallbackAfter := gts.AdmissionCandidateCounters()
	if routedAfter != routedBefore {
		t.Fatalf("default build must not route to the candidate: routed %d -> %d", routedBefore, routedAfter)
	}
	if fallbackAfter != fallbackBefore+1 {
		t.Fatalf("default build must fall back loudly: fallback %d -> %d", fallbackBefore, fallbackAfter)
	}
	if reason := gts.AdmissionCandidateLastFallbackReason(); !strings.Contains(reason, "compiled out") {
		t.Fatalf("fallback reason must name the missing engine, got %q", reason)
	}
}
