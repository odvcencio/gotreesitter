//go:build gts_parsercorephase0

package admission_test

import (
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// This file is gts_parsercorephase0-tagged (positive opt-in, matching
// admission_scorecard_test.go and the other large-grammar-loading tests),
// not !gts_no_parsercorephase0 like admission_route_equality_leaf_tiling_test.go.
// Loading the swift grammar alone -- regardless of route, verified with the
// production route too -- retains roughly 20 MB past a full
// DrainArenaPools+PurgeEmbeddedLanguageCache+runtime.GC() cycle. That is a
// pre-existing characteristic reproduced identically on origin/main with
// none of this tranche's changes present; it is unrelated to the B1 tiling
// fix. No always-on (untagged) test loads swift today, so
// TestArenaGCRetentionAfterRelease (benchmark_warm_reuse_test.go) has never
// observed it. Keeping this witness pin out of the untagged suite avoids
// tripping that whole-process heap budget over an unrelated, pre-existing
// retention characteristic.

// These Swift witnesses used to produce clean compact trees for ambiguous
// trailing shift operators. With the pinned tables the compact scheduler
// declines, and the legacy fallback reports the syntax error.
func TestCompactRouteSwiftShiftComparisonGapIsNotATilingDefect(t *testing.T) {
	t.Cleanup(func() { grammars.PurgeEmbeddedLanguageCache() })
	witnesses := loadRouteEqualityWitnesses(t)
	for _, id := range []string{"swift_log_1", "swift_log_2"} {
		id := id
		t.Run(id, func(t *testing.T) {
			witness, ok := witnesses[id]
			if !ok {
				t.Fatalf("witness %q is missing from %s", id, compactT3RouteEqualityWitnessManifestPath)
			}
			entry := grammars.DetectLanguageByName(witness.Language)
			if entry == nil {
				t.Fatalf("witness %q: language %q is not registered", id, witness.Language)
			}
			lang := entry.Language()
			source := []byte(witness.SourceUTF8)

			gts.ResetAdmissionCandidateCounters()
			parser := gts.NewParser(lang)
			parser.SetAdmissionCandidateRoute(true)
			parser.SetCompactCertificationTelemetry(true)
			tree, err := parser.Parse(source)
			if err != nil {
				t.Fatalf("witness %q: parse: %v", id, err)
			}
			defer tree.Release()

			routed, fallback := gts.AdmissionCandidateCounters()
			if routed != 0 || fallback != 1 {
				t.Fatalf("witness %q: route counters routed=%d fallback=%d, want routed=0 fallback=1", id, routed, fallback)
			}
			if reason := gts.AdmissionCandidateLastFallbackReason(); !strings.Contains(reason, "did not accept EOF") {
				t.Fatalf("witness %q: fallback reason = %q, want compact EOF decline", id, reason)
			}
			if !tree.RootNode().HasError() {
				t.Fatalf("witness %q: fallback tree is clean; pinned C reports an error", id)
			}
		})
	}
}
