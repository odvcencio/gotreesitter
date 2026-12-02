package gotreesitter_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/odvcencio/gotreesitter/internal/ccore"
	"github.com/odvcencio/gotreesitter/internal/frozengo"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified/certifiedtest"
	"github.com/odvcencio/gotreesitter/internal/sched"
)

// These tests exercise the Phase-3 admission switch through the public API. They
// are build-agnostic: they assert routing EVENTS (a full parse either serves the
// candidate route or falls back), not which engine served the parse, so they
// hold in both the default and the gts_parsercorephase0 builds. The digest and
// engine-identity proofs live in the tagged internal tests.

func admissionRoutingEvents(t *testing.T) uint64 {
	t.Helper()
	routed, fallback := gts.AdmissionCandidateCounters()
	return routed + fallback
}

// newAdmissionDFAParser returns a parser for the first candidate DFA-backed
// language whose smoke sample parses to a clean, full-span tree in production.
// The DFA Parse path is the one the admission switch can route.
func newAdmissionDFAParser(t *testing.T) (*gts.Parser, []byte) {
	t.Helper()
	for _, name := range []string{"go", "lua", "toml", "ini", "json5", "css"} {
		entry := grammars.DetectLanguageByName(name)
		if entry == nil {
			continue
		}
		lang := entry.Language()
		if name == "go" {
			// The shipped go blob and uncertified custom languages are served
			// by internal/ccore by default. These tests drive the older
			// engine's routing, so they use the frozen artifact and exclude its
			// blob from ccore for the duration of the test.
			lang = frozengo.Language()
			if sha, ok := lang.GrammarBlobSHA256(); ok {
				t.Cleanup(certifiedtest.Install(0, nil, [][32]byte{sha}))
			}
		}
		if grammars.EvaluateParseSupport(*entry, lang).Backend != grammars.ParseBackendDFA {
			continue
		}
		source := []byte(grammars.ParseSmokeSample(name))
		probe := gts.NewParser(lang)
		probe.SetAdmissionCandidateRoute(false)
		tree, err := probe.Parse(source)
		if err != nil || tree == nil || tree.RootNode() == nil {
			continue
		}
		clean := tree.RootNode().EndByte() == uint32(len(source)) && !tree.RootNode().HasError()
		tree.Release()
		if !clean {
			continue
		}
		return gts.NewParser(lang), source
	}
	t.Skip("no clean DFA-backed language available for the routing test")
	return nil, nil
}

func requireCleanFullTree(t *testing.T, tree *gts.Tree, source []byte, label string) {
	t.Helper()
	if tree == nil || tree.RootNode() == nil {
		t.Fatalf("%s: nil tree/root", label)
	}
	root := tree.RootNode()
	if root.EndByte() != uint32(len(source)) {
		t.Fatalf("%s: truncated root end=%d source=%d", label, root.EndByte(), len(source))
	}
	if root.HasError() {
		t.Fatalf("%s: tree has error nodes", label)
	}
}

// TestAdmissionSwitchDefaultLeavesParseOnProduction proves the shipped default
// (off) routes no parse through the candidate and moves no counter.
func TestAdmissionSwitchDefaultLeavesParseOnProduction(t *testing.T) {
	restore := gts.AdmissionCandidateRouteDefault()
	defer gts.SetAdmissionCandidateRouteDefault(restore)
	gts.SetAdmissionCandidateRouteDefault(false)
	gts.ResetAdmissionCandidateCountersForTest()

	parser, source := newAdmissionDFAParser(t)
	before := admissionRoutingEvents(t)
	tree, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()
	requireCleanFullTree(t, tree, source, "default-off")
	if got := admissionRoutingEvents(t); got != before {
		t.Fatalf("default-off moved a routing counter: %d -> %d", before, got)
	}
}

// TestAdmissionSwitchPerParserOnRoutesFreshParse proves a per-Parser override
// makes a fresh DFA Parse consult the candidate route exactly once.
func TestAdmissionSwitchPerParserOnRoutesFreshParse(t *testing.T) {
	restore := gts.AdmissionCandidateRouteDefault()
	defer gts.SetAdmissionCandidateRouteDefault(restore)
	gts.SetAdmissionCandidateRouteDefault(false)
	gts.ResetAdmissionCandidateCountersForTest()

	parser, source := newAdmissionDFAParser(t)
	parser.SetAdmissionCandidateRoute(true)
	before := admissionRoutingEvents(t)
	tree, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()
	requireCleanFullTree(t, tree, source, "per-parser-on")
	if got := admissionRoutingEvents(t); got != before+1 {
		t.Fatalf("per-parser-on expected one routing event: %d -> %d", before, got)
	}
}

// TestAdmissionSwitchPerParserOffOverridesGlobalOn proves precedence: a per-
// Parser off wins over a global-on default and consults no candidate route.
func TestAdmissionSwitchPerParserOffOverridesGlobalOn(t *testing.T) {
	restore := gts.AdmissionCandidateRouteDefault()
	defer gts.SetAdmissionCandidateRouteDefault(restore)
	gts.SetAdmissionCandidateRouteDefault(true)
	gts.ResetAdmissionCandidateCountersForTest()

	parser, source := newAdmissionDFAParser(t)
	parser.SetAdmissionCandidateRoute(false)
	before := admissionRoutingEvents(t)
	tree, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()
	requireCleanFullTree(t, tree, source, "per-parser-off")
	if got := admissionRoutingEvents(t); got != before {
		t.Fatalf("per-parser-off must override global-on and move no counter: %d -> %d", before, got)
	}
}

// TestAdmissionSwitchGlobalOnRoutesFreshParse proves the global default alone
// (no per-Parser override) routes a fresh DFA Parse.
func TestAdmissionSwitchGlobalOnRoutesFreshParse(t *testing.T) {
	restore := gts.AdmissionCandidateRouteDefault()
	defer gts.SetAdmissionCandidateRouteDefault(restore)
	gts.SetAdmissionCandidateRouteDefault(true)
	gts.ResetAdmissionCandidateCountersForTest()

	parser, source := newAdmissionDFAParser(t)
	before := admissionRoutingEvents(t)
	tree, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()
	requireCleanFullTree(t, tree, source, "global-on")
	if got := admissionRoutingEvents(t); got != before+1 {
		t.Fatalf("global-on expected one routing event: %d -> %d", before, got)
	}
}

// Reuse attempts leave full-parse counters unchanged. Eligible EOF appends
// discard the old EOF reductions and count one fresh full-parse attempt.
func TestAdmissionSwitchParseIncrementalDoesNotCountFullCandidate(t *testing.T) {
	restore := gts.AdmissionCandidateRouteDefault()
	defer gts.SetAdmissionCandidateRouteDefault(restore)
	gts.SetAdmissionCandidateRouteDefault(true)
	gts.ResetAdmissionCandidateCountersForTest()

	for _, atEOF := range []bool{false, true} {
		parser, source := newAdmissionDFAParser(t)
		oldTree, err := parser.Parse(source)
		if err != nil {
			t.Fatalf("fresh parse: %v", err)
		}
		defer oldTree.Release()
		before := admissionRoutingEvents(t)

		edited, edit := admissionSpaceInsertion(t, source, atEOF)
		oldTree.Edit(edit)
		newTree, err := parser.ParseIncremental(edited, oldTree)
		if err != nil {
			t.Fatalf("incremental parse: %v", err)
		}
		if newTree != nil && newTree != oldTree {
			defer newTree.Release()
		}
		want := before
		if atEOF {
			want++
		}
		if got := admissionRoutingEvents(t); got != want {
			t.Fatalf("ParseIncremental atEOF=%t full-route counts: %d -> %d, want %d", atEOF, before, got, want)
		}
		requireCleanFullTree(t, newTree, edited, "incremental")
	}
}

// Scanner refusal requires a fresh result without a second full-parse event.
func TestAdmissionSwitchScannerFallbackDoesNotCountFullCandidate(t *testing.T) {
	for _, profiled := range []bool{false, true} {
		t.Run(fmt.Sprint(profiled), func(t *testing.T) {
			gts.ResetAdmissionCandidateCountersForTest()
			parser := gts.NewParser(grammars.YamlLanguage())
			parser.SetAdmissionCandidateRoute(true)
			source, edited := []byte("[\n"), []byte("[]\n")
			old, err := parser.Parse(source)
			if err != nil {
				t.Fatal(err)
			}
			defer old.Release()
			routed, fallback := gts.AdmissionCandidateCounters()
			reason := gts.AdmissionCandidateLastFallbackReason()
			old.Edit(gts.InputEdit{
				StartByte: 1, OldEndByte: 1, NewEndByte: 2,
				StartPoint: gts.Point{Column: 1}, OldEndPoint: gts.Point{Column: 1}, NewEndPoint: gts.Point{Column: 2},
			})
			var next *gts.Tree
			if profiled {
				next, _, err = parser.ParseIncrementalProfiled(edited, old)
			} else {
				next, err = parser.ParseIncremental(edited, old)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer next.Release()
			if gotRouted, gotFallback := gts.AdmissionCandidateCounters(); gotRouted != routed || gotFallback != fallback || gts.AdmissionCandidateLastFallbackReason() != reason {
				t.Fatalf("scanner fallback changed full admission events: %d/%d -> %d/%d", routed, fallback, gotRouted, gotFallback)
			}
			fresh, err := parser.Parse(edited)
			if err != nil {
				t.Fatal(err)
			}
			defer fresh.Release()
			requireIncrementalDeepTreeMatchesFresh(t, next, fresh, fresh.Language())
			if gotRouted, gotFallback := gts.AdmissionCandidateCounters(); gotRouted+gotFallback != routed+fallback+1 {
				t.Fatal("counter suppression leaked into the following public fresh parse")
			}
		})
	}
}

// TestAdmissionSwitchCustomTokenSourceNeverConsultsCandidate proves that a
// caller-supplied token source is never eligible: the seam declines before any
// candidate attempt, so no counter moves.
func TestAdmissionSwitchCustomTokenSourceNeverConsultsCandidate(t *testing.T) {
	// Find any registered token-source-backed language (java is one).
	var entry *grammars.LangEntry
	for _, name := range []string{"java", "go", "typescript", "tsx", "javascript"} {
		e := grammars.DetectLanguageByName(name)
		if e != nil && e.TokenSourceFactory != nil {
			entry = e
			break
		}
	}
	if entry == nil {
		t.Skip("no token-source-backed language registered for the custom source test")
	}
	restore := gts.AdmissionCandidateRouteDefault()
	defer gts.SetAdmissionCandidateRouteDefault(restore)
	gts.SetAdmissionCandidateRouteDefault(true)
	gts.ResetAdmissionCandidateCountersForTest()

	lang := entry.Language()
	source := []byte(grammars.ParseSmokeSample(entry.Name))
	parser := gts.NewParser(lang)
	parser.SetAdmissionCandidateRoute(true)
	before := admissionRoutingEvents(t)
	tree, err := parser.ParseWithTokenSource(source, entry.TokenSourceFactory(source, lang))
	if err != nil {
		t.Fatalf("token-source parse: %v", err)
	}
	defer tree.Release()
	if got := admissionRoutingEvents(t); got != before {
		t.Fatalf("custom token source consulted the candidate route: %d -> %d", before, got)
	}
}

// TestAdmissionSwitchDeclinesWhenIncludedRangesSet proves the candidate route
// declines when included ranges are configured: the compact runner lexes the
// whole source and cannot honor ranges, so the parse stays on production.
func TestAdmissionSwitchDeclinesWhenIncludedRangesSet(t *testing.T) {
	restore := gts.AdmissionCandidateRouteDefault()
	defer gts.SetAdmissionCandidateRouteDefault(restore)
	gts.SetAdmissionCandidateRouteDefault(true)
	gts.ResetAdmissionCandidateCountersForTest()

	parser, source := newAdmissionDFAParser(t)
	parser.SetIncludedRanges([]gts.Range{{StartByte: 0, EndByte: uint32(len(source)), EndPoint: pointForOffset(source, len(source))}})
	before := admissionRoutingEvents(t)
	tree, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()
	if got := admissionRoutingEvents(t); got != before {
		t.Fatalf("included ranges must keep the parse on production: %d -> %d", before, got)
	}
}

// TestAdmissionSwitchConsultsCandidateWhenTimeoutSetButNotExpired proves
// that, since tranche B8 wired the scheduler's own deadline poll, a live but
// unexpired timeout no longer declines eligibility outright: the parse now
// consults the candidate route (one routing event) and still returns a clean
// tree. Like the rest of this file it asserts the routing EVENT, not which
// engine served the parse, so it holds under every build (including
// -tags gts_no_parsercorephase0, where the engine itself is a stub that
// always declines: the event still fires, just as a fallback).
func TestAdmissionSwitchConsultsCandidateWhenTimeoutSetButNotExpired(t *testing.T) {
	restore := gts.AdmissionCandidateRouteDefault()
	defer gts.SetAdmissionCandidateRouteDefault(restore)
	gts.SetAdmissionCandidateRouteDefault(true)
	gts.ResetAdmissionCandidateCountersForTest()

	parser, source := newAdmissionDFAParser(t)
	parser.SetTimeoutMicros(1_000_000)
	before := admissionRoutingEvents(t)
	tree, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()
	requireCleanFullTree(t, tree, source, "timeout-armed-but-not-tripped")
	if got := tree.ParseStopReason(); got == gts.ParseStopTimeout {
		t.Fatalf("a generous timeout must not trip: ParseStopReason() = %q", got)
	}
	if got := admissionRoutingEvents(t); got != before+1 {
		t.Fatalf("a live but unexpired timeout must be eligible (exactly one routing event): %d -> %d", before, got)
	}
}

// TestAdmissionSwitchConsultsCandidateWhenCancellationFlagSetButNotTripped is
// the cancellation-flag counterpart of
// TestAdmissionSwitchConsultsCandidateWhenTimeoutSetButNotExpired.
func TestAdmissionSwitchConsultsCandidateWhenCancellationFlagSetButNotTripped(t *testing.T) {
	restore := gts.AdmissionCandidateRouteDefault()
	defer gts.SetAdmissionCandidateRouteDefault(restore)
	gts.SetAdmissionCandidateRouteDefault(true)
	gts.ResetAdmissionCandidateCountersForTest()

	parser, source := newAdmissionDFAParser(t)
	var flag uint32
	parser.SetCancellationFlag(&flag)
	before := admissionRoutingEvents(t)
	tree, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()
	requireCleanFullTree(t, tree, source, "cancellation-armed-but-not-tripped")
	if got := tree.ParseStopReason(); got == gts.ParseStopCancelled {
		t.Fatalf("an unset cancellation flag must not trip: ParseStopReason() = %q", got)
	}
	if got := admissionRoutingEvents(t); got != before+1 {
		t.Fatalf("a live but untripped cancellation flag must be eligible (exactly one routing event): %d -> %d", before, got)
	}
}

// TestAdmissionSwitchInternalSubParsersPinnedToProduction proves that recovery,
// snippet, and injection sub-parsers are born pinned to the production route:
// even with the global default forced on, they are ineligible to route a
// compact fragment into recovery splicing or an injection subtree.
func TestAdmissionSwitchInternalSubParsersPinnedToProduction(t *testing.T) {
	restore := gts.AdmissionCandidateRouteDefault()
	defer gts.SetAdmissionCandidateRouteDefault(restore)
	gts.SetAdmissionCandidateRouteDefault(true) // global ON, the future-flip state

	entry := grammars.DetectLanguageByName("go")
	if entry == nil {
		t.Skip("go grammar not registered")
	}
	lang := entry.Language()

	snippet := gts.AcquireSnippetParserForTest(lang)
	defer gts.ReleaseSnippetParserForTest(snippet)
	if !gts.ParserPinnedToProductionForTest(snippet) {
		t.Fatal("recovery/snippet parser is not pinned to production")
	}
	if gts.ParserAdmissionEligibleForTest(snippet) {
		t.Fatal("recovery/snippet parser is eligible to route under global ON")
	}

	child := gts.InjectionChildParserForTest(lang)
	if !gts.ParserPinnedToProductionForTest(child) {
		t.Fatal("injection child parser is not pinned to production")
	}
	if gts.ParserAdmissionEligibleForTest(child) {
		t.Fatal("injection child parser is eligible to route under global ON")
	}
}

// TestAdmissionSwitchPooledParserScrubsRouteState proves ParserPool.applyDefaults
// clears the per-Parser override so a pooled parser follows the default again.
func TestAdmissionSwitchPooledParserScrubsRouteState(t *testing.T) {
	restore := gts.AdmissionCandidateRouteDefault()
	defer gts.SetAdmissionCandidateRouteDefault(restore)
	gts.SetAdmissionCandidateRouteDefault(false)

	entry := grammars.DetectLanguageByName("go")
	if entry == nil {
		t.Skip("go grammar not registered")
	}
	pool := gts.NewParserPool(entry.Language())
	// A checked-out parser forced off, then returned, must not leak that override.
	p1 := gts.ParserPoolCheckoutForTest(pool)
	p1.SetAdmissionCandidateRoute(false)
	gts.ParserPoolReleaseForTest(pool, p1)

	gts.SetAdmissionCandidateRouteDefault(true)
	gts.ResetAdmissionCandidateCountersForTest()
	p2 := gts.ParserPoolCheckoutForTest(pool)
	defer gts.ParserPoolReleaseForTest(pool, p2)
	if !gts.ParserAdmissionEligibleForTest(p2) {
		t.Fatal("pooled parser did not scrub its route override; a forced-off override leaked across checkouts")
	}
}

// TestAdmissionSwitchEnvVarContract proves GTS_ADMISSION_CANDIDATE seeds the
// process-wide default: init calls this same parser at package load.
//
// The compact route is OFF by default, so an unset or unrecognized value
// resolves OFF; only an explicit on value opts back in (the escape hatch).
func TestAdmissionSwitchEnvVarContract(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{"1", true}, {"true", true}, {"on", true}, {"yes", true}, {"YES", true},
		{"On", true}, {"Yes", true},
		{"", false}, {"nonsense", false},
		{"0", false}, {"false", false}, {"off", false}, {"no", false}, {"NO", false},
		{"Off", false}, {"No", false}, {"False", false}, {"OFF", false},
		{" off ", false}, {"Off\t", false},
	} {
		t.Setenv("GTS_ADMISSION_CANDIDATE", tc.value)
		if got := gts.AdmissionCandidateEnvEnabledForTest(); got != tc.want {
			t.Fatalf("GTS_ADMISSION_CANDIDATE=%q enabled=%v want %v", tc.value, got, tc.want)
		}
	}
}

// TestAdmissionSwitchDeclinesWhenLoggerAttached proves the candidate route
// preserves callback fidelity: with a logger attached and the switch on, the
// parse stays on production (no routing event) so every logger callback fires.
func TestAdmissionSwitchDeclinesWhenLoggerAttached(t *testing.T) {
	restore := gts.AdmissionCandidateRouteDefault()
	defer gts.SetAdmissionCandidateRouteDefault(restore)
	gts.SetAdmissionCandidateRouteDefault(true)
	gts.ResetAdmissionCandidateCountersForTest()

	parser, source := newAdmissionDFAParser(t)
	parser.SetLogger(func(gts.ParserLogType, string) {})
	before := admissionRoutingEvents(t)
	tree, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()
	requireCleanFullTree(t, tree, source, "logger-attached")
	if got := admissionRoutingEvents(t); got != before {
		t.Fatalf("an attached logger must keep the parse on production: %d -> %d", before, got)
	}
}

// TestAdmissionCandidateMemoryBudgetContractPreserved proves the automatic
// large-input memory budget contract survives tranche B9's removal of the
// source-length eligibility decline.
//
// Before tranche B9, the switch declined every input at or above
// parseRuntimeMemoryMinSourceBytes (64 KiB) outright: the compact scheduler
// never attempted them, so it never needed to poll the budget itself. Tranche
// B9 removed that decline; a large input now attempts the candidate route
// like any other. The tranche B8 scheduler stop-control poll is what keeps
// the contract intact: it compares the compact core's own deterministic
// StorageBytes() against the same soft budget production's arena/scratch
// accounting honors, declines (falls back to production) when the budget is
// exceeded, and releases the compact core's storage before returning -- so a
// pathological large input still stops at the configured budget and still
// reports ParseStopMemoryBudget, just via a different mechanism than before.
func TestAdmissionCandidateMemoryBudgetContractPreserved(t *testing.T) {
	minBudgetSourceBytes := gts.ParseRuntimeMemoryMinSourceBytesForTest()

	restore := gts.AdmissionCandidateRouteDefault()
	defer gts.SetAdmissionCandidateRouteDefault(restore)
	gts.SetAdmissionCandidateRouteDefault(true)

	lang := grammars.GoLanguage()

	// Positive control: a small clean source routes.
	small := []byte(grammars.ParseSmokeSample("go"))
	if len(small) == 0 || len(small) >= minBudgetSourceBytes {
		t.Skipf("go smoke sample unsuitable for the control (%d bytes)", len(small))
	}
	gts.ResetAdmissionCandidateCountersForTest()
	smallParser := gts.NewParser(lang)
	smallTree, err := smallParser.Parse(small)
	if err != nil {
		t.Fatalf("small parse: %v", err)
	}
	smallTree.Release()
	compiledOut := false
	if routed, _ := gts.AdmissionCandidateCounters(); routed == 0 {
		// In the emergency opt-out build (-tags gts_no_parsercorephase0) the
		// compact engine is compiled out, so every eligible parse fails closed and
		// the routed counter cannot move. The budget contract this test proves
		// still holds trivially (every parse stays on production), so record that
		// and skip the routing-specific assertions below rather than fail.
		if reason := gts.AdmissionCandidateLastFallbackReason(); strings.Contains(reason, "compiled out") {
			compiledOut = true
		} else {
			t.Fatalf("small clean source did not route to the candidate; routed=%d", routed)
		}
	}

	// A clean source well above the former 64 KiB floor now routes too: no
	// eligibility decline stops it by length alone (tranche B9).
	var big bytes.Buffer
	big.WriteString("package p\n\nfunc f() {\n")
	for big.Len() < minBudgetSourceBytes+(1<<15) {
		big.WriteString("\t_ = 1\n")
	}
	big.WriteString("}\n")
	if big.Len() < minBudgetSourceBytes {
		t.Fatalf("large control source too small: %d", big.Len())
	}
	gts.ResetAdmissionCandidateCountersForTest()
	bigParser := gts.NewParser(lang)
	bigTree, err := bigParser.Parse(big.Bytes())
	if err != nil {
		t.Fatalf("large parse: %v", err)
	}
	bigTree.Release()
	if routed, fallback := gts.AdmissionCandidateCounters(); !compiledOut && (routed != 1 || fallback != 0) {
		t.Fatalf("source of %d bytes (>= %d former floor) did not route cleanly to the candidate: routed=%d fallback=%d reason=%q",
			big.Len(), minBudgetSourceBytes, routed, fallback, gts.AdmissionCandidateLastFallbackReason())
	}

	// With a low budget, a pathological large source stops at
	// ParseStopMemoryBudget directly on the certified core route without
	// falling back to legacy, and drops any over-budget core parser rather than
	// pooling its storage.
	t.Setenv("GOT_PARSE_MEMORY_BUDGET_MB", "1")
	gts.ResetParseEnvConfigCacheForTests()
	defer gts.ResetParseEnvConfigCacheForTests()
	gts.DrainArenaPools()

	var huge bytes.Buffer
	huge.WriteString("package p\nfunc f() {\n")
	for i := 0; i < 20000; i++ {
		huge.WriteString("var x = 1\n")
	}
	huge.WriteString("}\n")
	gts.ResetAdmissionCandidateCountersForTest()
	hugeParser := gts.NewParser(lang)
	hugeTree, err := hugeParser.Parse(huge.Bytes())
	if err != nil {
		t.Fatalf("huge parse: %v", err)
	}
	defer hugeTree.Release()
	if got := hugeTree.ParseStopReason(); got != gts.ParseStopMemoryBudget {
		t.Fatalf("ParseStopReason() = %q, want %q", got, gts.ParseStopMemoryBudget)
	}
	if routed, fallback := gts.AdmissionCandidateCounters(); routed != 1 || fallback != 0 || !gts.CcoreTestFromCore(hugeTree) {
		t.Fatalf("budgeted huge source: routed=%d fallback=%d fromCore=%t (want core-served stop with no fallback)", routed, fallback, gts.CcoreTestFromCore(hugeTree))
	}
	// StorageBytes reads 0 after any Reset regardless of retained capacity
	// (it counts live length, not backing-array size), so it cannot detect a
	// decline that reset length but left a large arena retained -- assert
	// FootprintBytes instead, which reads real capacity. requireCompactFootprintReleased
	// bounds it well under the pre-fix retained level (157-193MB measured for
	// this decline class before the retention-cap gate existed).
	requireCompactFootprintReleased(t, hugeParser, "stop-control memory-budget decline")
}

// compactFootprintReleasedCapBytes bounds a "genuinely released" reading in
// the tests below. It intentionally sits above internal/parsercorephase0's
// own coreRetentionCapBytes (48 MiB): these tests assert the OUTCOME
// (retention stays in the same order of magnitude as production's own
// steady-state ~12-15MB, not the 157-193MB measured before the tranche B9
// retention-cap gate), not the exact internal threshold, so the two can
// evolve independently without coupling this test to that constant's value.
//
// Only one of the three requireCompactFootprintReleased call sites below is
// load-bearing against a deleted release call. Measured on the development
// host with release disabled: the stop-control decline's witness peaks
// around 1 MiB, and the acceptance-gate decline's witness peaks under
// 0.1 MiB -- both already well under this cap whether or not release runs,
// so their own assertions pass either way and prove only the OUTPUT (a
// small footprint), not that release produced it. The
// materialization-decline witness peaks around 77 MiB un-released, so it
// is the one call site here that actually fails when the release call is
// removed. Keep that witness large enough to clear this cap if it is ever
// resized.
const compactFootprintReleasedCapBytes = 64 << 20 // 64 MiB

// requireCompactFootprintReleased asserts p's cached admission-candidate
// runner's compact-core FootprintBytes (real retained capacity, not live
// length) stays well under the pre-fix retained level after a decline,
// proving the tranche B9 storage-release gate for the class of decline
// label names.
func requireCompactFootprintReleased(t *testing.T, p *gts.Parser, label string) {
	t.Helper()
	if got := gts.AdmissionCandidateCompactFootprintBytesForTest(p); got > compactFootprintReleasedCapBytes {
		t.Fatalf("%s: compact footprint retained after decline: %d bytes (want <= %d, released before production's fallback ran)",
			label, got, compactFootprintReleasedCapBytes)
	}
}

// TestAdmissionCandidateGoTypeConversionFailsClosed proves the compact candidate
// route FAILS CLOSED on the Go generic-instantiation / type-conversion GLR
// conflict the Phase-3 admission flip surfaced. On the ambiguous construct
// `Foo[int](a)` (a type conversion of a generic type versus a call of an index
// expression) production and the tree-sitter-go C oracle resolve
// type_conversion_expression(generic_type). The compact scheduler forks the same
// conflict but cannot rank the two arms by dynamic precedence, so it declines the
// unauthorized tie fold (see Core.condenseWithOutcomeAtomic) instead of silently keeping
// one arm by insertion order. The parse then falls back to production.
//
// This was a tracked correctness divergence (call_expression(index_expression)
// routed with no fallback). The fix is loud and explicit here: the candidate must
// decline (route counter stays 0, fallback counter moves) and the returned tree
// must equal production byte for byte. If a future change routes this input, the
// route/fallback assertion fails and directs the maintainer to re-verify the
// whole conflict family in TestAdmissionGenericConflictFamilyNoDivergence.
func TestAdmissionCandidateGoTypeConversionFailsClosed(t *testing.T) {
	src := "package p\n\n" +
		"type Foo[T any] struct {\n\tV T\n}\n\n" +
		"func f() {\n" +
		"\ta := Foo[int]{}\n" +
		"\tb := Foo[int](a)\n" +
		"\t_ = a\n" +
		"\t_ = b\n" +
		"}\n"
	lang := frozengo.Language()
	if sha, ok := lang.GrammarBlobSHA256(); ok {
		t.Cleanup(certifiedtest.Install(0, nil, [][32]byte{sha}))
	}

	prod := gts.NewParser(lang)
	prod.SetAdmissionCandidateRoute(false)
	prodTree, err := prod.Parse([]byte(src))
	if err != nil {
		t.Fatalf("production parse: %v", err)
	}
	defer prodTree.Release()
	prodSExpr := prodTree.RootNode().SExpr(lang)
	if !strings.Contains(prodSExpr, "type_conversion_expression") {
		t.Fatalf("production reference lost type_conversion_expression; the C-oracle witness changed: %s", prodSExpr)
	}

	gts.ResetAdmissionCandidateCountersForTest()
	cand := gts.NewParser(lang)
	cand.SetAdmissionCandidateRoute(true)
	candTree, err := cand.Parse([]byte(src))
	if err != nil {
		t.Fatalf("candidate parse: %v", err)
	}
	defer candTree.Release()
	routed, fallback := gts.AdmissionCandidateCounters()
	candSExpr := candTree.RootNode().SExpr(lang)

	// Fail-closed proof 1: the candidate declined this conflict input.
	if routed != 0 {
		t.Fatalf("conflict input routed (routed=%d fallback=%d); the compact route must fail closed on the "+
			"generic-instantiation / type-conversion conflict. Re-verify TestAdmissionGenericConflictFamilyNoDivergence.\n"+
			"  candidate: %s", routed, fallback, candSExpr)
	}
	// Fail-closed proof 2: the decline moved the fallback counter (the parse ran
	// production, it did not merely skip).
	if fallback == 0 {
		t.Fatalf("candidate declined but the fallback counter did not move (routed=%d fallback=%d); "+
			"the fail-closed path is not exercised", routed, fallback)
	}
	// Fail-closed proof 3: the returned tree is exactly production's tree.
	if candSExpr != prodSExpr {
		t.Fatalf("declined candidate tree diverges from production:\n  production: %s\n  candidate:  %s",
			prodSExpr, candSExpr)
	}
}

// admissionSpaceInsertion inserts before the last byte for an interior edit,
// or after it for an EOF append. Both change the source length, so neither
// can be served by the same-width token-invariant probe.
func admissionSpaceInsertion(t *testing.T, source []byte, atEOF bool) ([]byte, gts.InputEdit) {
	t.Helper()
	if len(source) == 0 {
		t.Fatal("space-insertion fixture is empty")
	}
	offset := len(source)
	if !atEOF {
		offset--
	}
	edited := make([]byte, 0, len(source)+1)
	edited = append(edited, source[:offset]...)
	edited = append(edited, ' ')
	edited = append(edited, source[offset:]...)
	point := pointForOffset(source, offset)
	return edited, gts.InputEdit{
		StartByte: uint32(offset), OldEndByte: uint32(offset), NewEndByte: uint32(offset + 1),
		StartPoint: point, OldEndPoint: point, NewEndPoint: gts.Point{Row: point.Row, Column: point.Column + 1},
	}
}

// TestSchedRequestModesMatchCompactStarts compares the capability table with
// the routes that the root package takes today. For each public call it
// builds the complete internal/sched request, runs the call with the
// admission switch on, and checks that the compact engine starts exactly when
// the request needs no open flag.
func TestSchedRequestModesMatchCompactStarts(t *testing.T) {
	restore := gts.AdmissionCandidateRouteDefault()
	defer gts.SetAdmissionCandidateRouteDefault(restore)
	gts.SetAdmissionCandidateRouteDefault(true)
	gts.ResetAdmissionCandidateCountersForTest()

	base, source := newAdmissionDFAParser(t)
	lang := base.Language()
	newParser := func(configure func(*gts.Parser)) *gts.Parser {
		p := gts.NewParser(lang)
		if configure != nil {
			configure(p)
		}
		return p
	}
	check := func(name string, req sched.Request, started bool) {
		t.Helper()
		if started != sched.Supports(req) {
			t.Fatalf("%s: compact started=%v, but request modes=%#x open=%#x", name, started, req.Modes, req.OpenModes())
		}
		t.Logf("%-52s compact started=%-5v modes=%#05x open=%#05x", name, started, req.Modes, req.OpenModes())
	}
	fresh := func(name string, p *gts.Parser, entry sched.Mode, parse func(*gts.Parser) (*gts.Tree, error)) {
		t.Helper()
		req := p.SchedRequestForTest(entry, nil)
		before := admissionRoutingEvents(t)
		tree, err := parse(p)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		tree.Release()
		check(name, req, admissionRoutingEvents(t) != before)
	}
	parse := func(p *gts.Parser) (*gts.Tree, error) { return p.Parse(source) }
	var cancel uint32

	fresh("Parse", newParser(nil), 0, parse)
	compactCompiledIn := !strings.Contains(gts.AdmissionCandidateLastFallbackReason(), "compiled out")
	fresh("ParseStrict", newParser(nil), sched.Strict, func(p *gts.Parser) (*gts.Tree, error) { return p.ParseStrict(source) })
	fresh("ParseUTF16", newParser(nil), sched.UTF16, func(p *gts.Parser) (*gts.Tree, error) {
		return p.ParseUTF16(utf16.Encode([]rune(string(source))))
	})
	fresh("ParseWith", newParser(nil), 0, func(p *gts.Parser) (*gts.Tree, error) {
		result, err := p.ParseWith(source)
		return result.Tree, err
	})
	fresh("timeout", newParser(func(p *gts.Parser) { p.SetTimeoutMicros(60_000_000) }), 0, parse)
	fresh("cancellation flag", newParser(func(p *gts.Parser) { p.SetCancellationFlag(&cancel) }), 0, parse)
	fresh("included ranges", newParser(func(p *gts.Parser) {
		p.SetIncludedRanges([]gts.Range{{StartByte: 0, EndByte: uint32(len(source)), EndPoint: pointForOffset(source, len(source))}})
	}), 0, parse)
	fresh("logger", newParser(func(p *gts.Parser) { p.SetLogger(func(gts.ParserLogType, string) {}) }), 0, parse)
	fresh("ambiguity profile", newParser(func(p *gts.Parser) { p.SetAmbiguityProfile(gts.NewAmbiguityProfile()) }), 0, parse)
	fresh("work limits", newParser(func(p *gts.Parser) {
		p.SetParseWorkLimits(gts.ParseWorkLimits{IterationLimit: 1 << 30})
	}), 0, parse)
	fresh("ParseNoTreeBenchmarkOnly", newParser(nil), sched.Measurement, func(p *gts.Parser) (*gts.Tree, error) {
		return p.ParseNoTreeBenchmarkOnly(source)
	})
	fresh("ParseNoResultCompatibilityBenchmarkOnly", newParser(nil), sched.Measurement, func(p *gts.Parser) (*gts.Tree, error) {
		return p.ParseNoResultCompatibilityBenchmarkOnly(source)
	})
	for _, name := range []string{"java", "go", "typescript", "tsx", "javascript"} {
		entry := grammars.DetectLanguageByName(name)
		if entry == nil || entry.TokenSourceFactory == nil {
			continue
		}
		tsLang := entry.Language()
		tsSource := []byte(grammars.ParseSmokeSample(entry.Name))
		fresh("ParseWithTokenSource "+name, gts.NewParser(tsLang), sched.TokenSource, func(p *gts.Parser) (*gts.Tree, error) {
			return p.ParseWithTokenSource(tsSource, entry.TokenSourceFactory(tsSource, tsLang))
		})
		break
	}
	forestLang := frozengo.Language()
	forestLang.WantsForest = true
	forestParse := func(p *gts.Parser) (*gts.Tree, error) { return p.Parse(source) }
	fresh("forest default", gts.NewParser(forestLang), 0, forestParse)
	forced := gts.NewParser(forestLang)
	forced.SetAdmissionCandidateRoute(true)
	fresh("forest with forced candidate", forced, 0, forestParse)

	if !compactCompiledIn {
		t.Log("compact engine compiled out; incremental checks skipped")
		return
	}
	// Exercise reuse and EOF fresh fallback separately. Both edits change
	// length, so the same-width token-invariant probe does not apply.
	incremental := func(name string, p *gts.Parser, entry sched.Mode, input []byte, parseOld func(*gts.Parser) (*gts.Tree, error),
		reparse func(*gts.Parser, *gts.Tree, []byte) (*gts.Tree, error)) {
		t.Helper()
		for _, atEOF := range []bool{false, true} {
			old, err := parseOld(p)
			if err != nil {
				t.Fatalf("%s: fresh parse: %v", name, err)
			}
			defer old.Release()
			edited, edit := admissionSpaceInsertion(t, input, atEOF)
			old.Edit(edit)
			req := p.SchedRequestForTest(entry, old)
			before := admissionRoutingEvents(t)
			tree, err := reparse(p, old, edited)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if tree != old {
				defer tree.Release()
			}
			rt := tree.ParseRuntime()
			if atEOF {
				// The fallback discards oldTree, so scanner and old-tree reuse
				// flags do not constrain its fresh parse request.
				check(name+" (EOF fresh)", p.SchedRequestForTest(0, nil), admissionRoutingEvents(t) != before)
				if rt.CompactIncrementalReuseRoute {
					t.Fatalf("%s: EOF append reused the old tree", name)
				}
			} else {
				check(name+" (interior reuse)", req, rt.CompactIncrementalReuseRoute || rt.CompactIncrementalFullRecoveryRoute || rt.CompactIncrementalFallbackReason != "")
			}
		}
	}
	reparse := func(p *gts.Parser, old *gts.Tree, edited []byte) (*gts.Tree, error) {
		return p.ParseIncremental(edited, old)
	}
	incremental("ParseIncremental on a compact tree", newParser(nil), sched.Incremental, source, parse, reparse)
	incremental("ParseIncrementalProfiled on a compact tree", newParser(nil), sched.Incremental|sched.Profiling, source, parse,
		func(p *gts.Parser, old *gts.Tree, edited []byte) (*gts.Tree, error) {
			tree, _, err := p.ParseIncrementalProfiled(edited, old)
			return tree, err
		})
	incremental("ParseIncremental on a legacy tree", newParser(nil), sched.Incremental, source,
		func(p *gts.Parser) (*gts.Tree, error) {
			p.SetAdmissionCandidateRoute(false)
			defer p.ClearAdmissionCandidateRoute()
			return p.Parse(source)
		}, reparse)
	for _, name := range []string{"python", "css", "yaml", "markdown", "rust"} {
		entry := grammars.DetectLanguageByName(name)
		if entry == nil {
			continue
		}
		scannerLang := entry.Language()
		if scannerLang == nil || scannerLang.ExternalScanner == nil {
			continue
		}
		if stateless, ok := scannerLang.ExternalScanner.(gts.StatelessExternalScanner); ok && stateless.ExternalScannerIsStateless() {
			continue
		}
		scannerSource := []byte(grammars.ParseSmokeSample(name))
		scannerParser := gts.NewParser(scannerLang)
		scannerParser.SetCompactCertificationTelemetry(true)
		incremental("ParseIncremental with a stateful scanner ("+name+")", scannerParser, sched.Incremental, scannerSource,
			func(p *gts.Parser) (*gts.Tree, error) { return p.Parse(scannerSource) },
			reparse)
		break
	}
}

const ccoreAllModes = 1 | 2 | 4
const ccoreModesIncr = ccoreAllModes | 8

func ccoreCertifyAll() func() {
	return gts.CcoreTestCertify(ccoreAllModes, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")
}

func ccoreRouteLang(t testing.TB, name string) *gts.Language {
	t.Helper()
	e := grammars.DetectLanguageByName(name)
	if e == nil || e.Language() == nil {
		t.Fatalf("language %q unavailable: the test would compare nothing", name)
	}
	return e.Language()
}

// The engine exit census separately measures all 206 locked samples. This
// quick CI check exercises a core serve, an early refusal, and Go's default.
func TestAdmissionCcoreDefaultPerformanceSanity(t *testing.T) {
	if testing.Short() {
		t.Skip("performance sanity gate skipped under -short")
	}
	const (
		maxRatio        = 1.15
		maxDeclineRatio = 1.10
		rounds          = 25
		batch           = 8
	)
	procs := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(procs)
	compactDefault := gts.AdmissionCandidateRouteDefault()
	gts.SetAdmissionCandidateRouteDefault(false)
	defer gts.SetAdmissionCandidateRouteDefault(compactDefault)

	for _, tc := range []struct {
		name, language string
		observer       bool
	}{
		{"json", "json", false},
		{"json_observer", "json", true},
		{"python", "python", false},
		{"go", "go", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lang := ccoreRouteLang(t, tc.language)
			source, err := os.ReadFile(filepath.Join("internal", "benchfixtures", "testdata", "real", tc.language))
			if err != nil {
				t.Fatal(err)
			}
			blob, _ := lang.GrammarBlobSHA256()
			_, hasCertificate := certified.Blobs[blob]
			if tc.language == "json" && !hasCertificate {
				t.Fatal("JSON must supply a certified core route for the sanity check")
			}

			legacy := gts.NewParser(lang)
			legacy.SetAdmissionCandidateRoute(false)
			candidate := gts.NewParser(lang)
			legacy.SetCompactCertificationTelemetry(tc.observer)
			candidate.SetCompactCertificationTelemetry(tc.observer)
			decline := ""
			if tc.observer {
				decline = "observer"
			}
			checkPublicPerformanceRoute(t, legacy, source, false, "")
			checkPublicPerformanceRoute(t, candidate, source, hasCertificate && !tc.observer, decline)

			timed := func(p *gts.Parser) time.Duration {
				var elapsed time.Duration
				for i := 0; i < batch; i++ {
					start := time.Now()
					tree, err := p.Parse(source)
					elapsed += time.Since(start)
					if err != nil || tree == nil {
						t.Fatalf("timed parse: tree=%v err=%v", tree != nil, err)
					}
					tree.Release()
				}
				return elapsed
			}
			timed(legacy)
			timed(candidate)
			ratios := make([]float64, 0, rounds)
			for i := 0; i < rounds; i++ {
				var base, current time.Duration
				if i%2 == 0 {
					base, current = timed(legacy), timed(candidate)
				} else {
					current, base = timed(candidate), timed(legacy)
				}
				ratios = append(ratios, float64(current)/float64(base))
			}
			ratio := medianFloat64(ratios)
			t.Logf("public default/forced legacy median = %.3f over %d paired samples", ratio, rounds)
			limit := maxRatio
			if decline != "" {
				limit = maxDeclineRatio
			}
			if ratio > limit {
				t.Fatalf("public default/forced legacy median %.3f exceeds %.2f", ratio, limit)
			}
		})
	}
}

func medianFloat64(xs []float64) float64 {
	ys := append([]float64(nil), xs...)
	sort.Float64s(ys)
	n := len(ys)
	if n%2 == 1 {
		return ys[n/2]
	}
	return (ys[n/2-1] + ys[n/2]) / 2
}

func checkPublicPerformanceRoute(t *testing.T, parser *gts.Parser, source []byte, core bool, decline string) {
	t.Helper()
	before, freshBefore, incrementalBefore := bind.RouteCounters()
	tree, err := parser.Parse(source)
	if err != nil || tree == nil {
		t.Fatalf("route witness: tree=%v err=%v", tree != nil, err)
	}
	defer tree.Release()
	root := tree.RootNode()
	if tree.ParseStopReason() != gts.ParseStopAccepted || root == nil || root.HasError() || root.EndByte() != uint32(len(source)) {
		t.Fatalf("route witness must accept all %d bytes", len(source))
	}
	after, freshAfter, incrementalAfter := bind.RouteCounters()
	wantFresh := int64(0)
	if core {
		wantFresh = 1
	}
	if gts.CcoreTestFromCore(tree) != core || freshAfter-freshBefore != wantFresh || incrementalAfter != incrementalBefore {
		t.Fatalf("route witness: core=%v fresh=%d incremental=%d, want core=%v fresh=%d",
			gts.CcoreTestFromCore(tree), freshAfter-freshBefore, incrementalAfter-incrementalBefore, core, wantFresh)
	}
	for reason, count := range after {
		if reason != decline && count != before[reason] {
			t.Fatalf("unexpected core refusal %q", reason)
		}
	}
	if decline != "" && after[decline] != before[decline]+1 {
		t.Fatalf("route witness did not record one %q refusal", decline)
	}
}

func ccoreRouteParser(lang *gts.Language) *gts.Parser {
	p := gts.NewParser(lang)
	p.SetAdmissionCandidateRoute(true)
	return p
}

func ccoreJSONSource(n int) []byte {
	var b strings.Builder
	b.WriteString("[\n")
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteString(",\n")
		}
		fmt.Fprintf(&b, "  {\"k\": %d, \"v\": [1, 2, \"x\"]}", i)
	}
	b.WriteString("\n]\n")
	return []byte(b.String())
}

func ccoreInsert(src []byte, at int, b byte) ([]byte, gts.InputEdit) {
	out := append(append(append([]byte(nil), src[:at]...), b), src[at:]...)
	p0 := ccorePoint(src, at)
	return out, gts.InputEdit{StartByte: uint32(at), OldEndByte: uint32(at), NewEndByte: uint32(at + 1),
		StartPoint: p0, OldEndPoint: p0, NewEndPoint: ccorePoint(out, at+1)}
}

func ccorePoint(src []byte, at int) gts.Point {
	var pt gts.Point
	for _, b := range src[:at] {
		if b == '\n' {
			pt.Row, pt.Column = pt.Row+1, 0
		} else {
			pt.Column++
		}
	}
	return pt
}

func ccoreSExpr(tree *gts.Tree, lang *gts.Language) string { return tree.RootNode().SExpr(lang) }

func ccoreRouteSample(t testing.TB, name string) ([]byte, string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("internal", "benchfixtures", "real_corpus.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest v1InvariantCorpusManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, row := range manifest.Entries {
		if row.Language == name && row.Role == "sample" && row.CommittedPath != "" {
			src, err := os.ReadFile(filepath.Join("internal", "benchfixtures", row.CommittedPath))
			if err != nil {
				t.Fatal(err)
			}
			return src, "r4"
		}
	}
	return []byte(grammars.ParseSmokeSample(name)), "smoke"
}

func ccoreDeepJSON(depth int) []byte {
	return []byte(strings.Repeat("[", depth) + "1" + strings.Repeat("]", depth) + "\n")
}

func ccoreWideJSON(n int) []byte {
	var b strings.Builder
	b.WriteString("[")
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, "%d", i)
	}
	b.WriteString("]\n")
	return []byte(b.String())
}

func ccorePythonSource(minBytes int) []byte {
	var b strings.Builder
	for i := 0; b.Len() < minBytes; i++ {
		fmt.Fprintf(&b, "def f%d(a):\n    return a + %d\n\n", i, i)
	}
	return []byte(b.String())
}

func TestCcoreRouteChargesTheWholeFootprintDuringConversion(t *testing.T) {
	defer gts.CcoreTestViewsOn(false)()
	lang := ccoreRouteLang(t, "json")
	for _, c := range []struct {
		name string
		src  []byte
	}{{"deep", ccoreDeepJSON(2000)}, {"wide", ccoreWideJSON(30000)}} {
		t.Run(c.name, func(t *testing.T) {
			defer ccoreCertifyAll()()
			// The ledger counts the capacity a request starts with and every array it makes, so a
			// parser or an arena taken warm from a pool changes the total. The probe run and the
			// budget run both start cold: the pools are drained before each, so the totals are
			// equal and the test does not depend on what the collector did to the pools.
			cold := func() { gts.CcoreTestDrainPool(lang); gts.DrainArenaPools() }
			probe := func() (parse, total int) {
				var base, alloc, held int64
				stop := gts.CcoreTestAccountProbe(func(b, a, _, h int64) { base, alloc, held = b, a, h })
				cold()
				p := ccoreRouteParser(lang)
				p.SetMemoryBudgetBytes(1 << 40) // a limit that is never reached keeps the ledger on
				tr, err := p.Parse(c.src)
				stop()
				total, parse = int(base+alloc), int(base+alloc-held)
				if err != nil || tr == nil || !gts.CcoreTestFromCore(tr) {
					t.Fatalf("no budget: parse %v, linked %t", err, tr != nil && gts.CcoreTestFromCore(tr))
				}
				tr.Release()
				return
			}
			parse, total := probe()
			if total <= parse+1 {
				t.Fatalf("conversion added nothing to the footprint: parse %d, total %d", parse, total)
			}
			budget := int64(total - 1) // the parse passes it; the conversion does not
			var routed *gts.Tree
			var decl map[string]int64
			var served int64
			for attempt := 0; attempt < 5; attempt++ {
				cold()
				rp := ccoreRouteParser(lang)
				rp.SetMemoryBudgetBytes(budget)
				gts.CcoreTestReset()
				var err error
				routed, err = rp.Parse(c.src)
				if err != nil || routed == nil {
					t.Fatalf("parse: %v", err)
				}
				decl, served = gts.CcoreTestCounters()
				if routed.ParseRuntime().StopReason == gts.ParseStopMemoryBudget {
					break
				}
				routed.Release()
				parse, total = probe()
				budget = int64(total - 1)
			}
			defer routed.Release()
			if served != 1 || len(decl) != 0 || !gts.CcoreTestFromCore(routed) {
				t.Errorf("budget %d (parse %d, total %d): core served %d, declines %v, fromCore %t", budget, parse, total, served, decl, gts.CcoreTestFromCore(routed))
			}
			if routed.ParseRuntime().StopReason != gts.ParseStopMemoryBudget || !routed.ParseStoppedEarly() {
				t.Errorf("routed stop %q early=%t, want %q", routed.ParseRuntime().StopReason, routed.ParseStoppedEarly(), gts.ParseStopMemoryBudget)
			}
			if root := routed.RootNode(); root == nil || !root.IsError() || !root.HasError() || root.EndByte() != 0 {
				t.Errorf("stopped tree root = %v, want empty ERROR root", root)
			}
			t.Logf("%s: parse footprint %d, conversion total %d, routed stop %q", c.name, parse, total, routed.ParseRuntime().StopReason)
		})
	}
}

func TestCcoreRouteServesFreshAndOwnsNothing(t *testing.T) {
	lang := ccoreCopyLanguage(ccoreRouteLang(t, "json"))
	gts.CcoreTestSetBlob(lang, [32]byte{1})
	defer ccoreCertifyAll()()
	src := ccoreJSONSource(200)
	p := ccoreRouteParser(lang)
	gts.CcoreTestReset()
	tree, err := p.Parse(src)
	if err != nil || tree == nil || !gts.CcoreTestFromCore(tree) {
		t.Fatalf("Parse: %v", err)
	}
	defer tree.Release()
	if n := gts.CcoreTestPooledRecords(lang); n != 0 {
		t.Fatalf("the core's arena holds %d records after the call", n)
	}
	edited, edit := ccoreInsert(src, 40, ' ')
	tree.Edit(edit) // the public tree's own edit
	next, err := p.ParseIncremental(edited, tree)
	if err != nil || next == nil || next == tree || !gts.CcoreTestFromCore(next) {
		t.Fatalf("ParseIncremental: %v", err)
	}
	defer next.Release()
	if decl, served := gts.CcoreTestCounters(); served != 2 || len(decl) != 0 {
		t.Fatalf("served %d fresh parses, declines %v; want 2 (the parse and the reparse)", served, decl)
	}
	fresh, _ := ccoreRouteParser(lang).Parse(edited)
	defer fresh.Release()
	if ccoreSExpr(next, lang) != ccoreSExpr(fresh, lang) {
		t.Fatal("the reparse differs from the fresh parse")
	}
	cp := next.Copy()
	defer cp.Release()
	if cp.RootNode().Child(0).ParseState() != next.RootNode().Child(0).ParseState() {
		t.Fatal("a copy of a core tree lost the meaning of ParseState")
	}
}

func TestCcoreRouteEnforcesEveryMemoryLimit(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(3000)
	defer ccoreCertifyAll()()
	check := func(name string, configure func(*gts.Parser)) {
		t.Helper()
		// 1. the route alone: the core returns an empty stopped tree directly
		rp := ccoreRouteParser(lang)
		configure(rp)
		gts.CcoreTestReset()
		tr, ok := gts.CcoreTestFullParse(rp, src)
		decl, served := gts.CcoreTestCounters()
		if tr == nil || !ok || served != 1 || len(decl) != 0 || tr.ParseStopReason() != gts.ParseStopMemoryBudget || !gts.CcoreTestFromCore(tr) {
			t.Errorf("%s: route alone: tree %t, ok %t, core served %d, declines %v, reason %v; want core empty stopped tree for memory", name, tr != nil, ok, served, decl, tr)
		}
		if tr != nil {
			if root := tr.RootNode(); root == nil || !root.IsError() || !root.HasError() || root.EndByte() != 0 {
				t.Errorf("%s: route alone: want empty ERROR root", name)
			}
			tr.Release()
		}
		// 2. the certified arm through Parse: the core serves the stop directly without falling back
		cp := ccoreRouteParser(lang)
		configure(cp)
		gts.CcoreTestReset()
		got, err := cp.Parse(src)
		decl, served = gts.CcoreTestCounters()
		if err != nil || got == nil {
			t.Fatalf("%s: parse: %v", name, err)
		}
		defer got.Release()
		reason := got.ParseRuntime().StopReason
		if served != 1 || len(decl) != 0 || !gts.CcoreTestFromCore(got) {
			t.Errorf("%s: certified arm: core served %d, declines %v, tree from core %t; want core served directly with no declines", name, served, decl, gts.CcoreTestFromCore(got))
		}
		if reason != gts.ParseStopMemoryBudget {
			t.Errorf("%s: certified arm stop reason %q; want %q", name, reason, gts.ParseStopMemoryBudget)
		}
	}
	check("SetMemoryBudgetBytes", func(p *gts.Parser) { p.SetMemoryBudgetBytes(1 << 20) })
	t.Run("budget from the environment", func(t *testing.T) {
		t.Setenv("GOT_PARSE_MEMORY_BUDGET_MB", "1")
		gts.ResetParseEnvConfigCacheForTests()
		t.Cleanup(gts.ResetParseEnvConfigCacheForTests)
		check("GOT_PARSE_MEMORY_BUDGET_MB", func(*gts.Parser) {})
	})
	// GOT_PARSE_MEMORY_HARD_CEILING_MB is the present engine's heap-growth backstop, armed
	// around the whole routed attempt (TestCcoreRouteHardCeilingSeesMemoryOutsideTheCoreAccounting).
	budget, _, hooked, atBudget := gts.CcoreTestLimits(gts.NewParser(lang), len(src))
	if budget <= 0 || !hooked || atBudget != gts.ParseStopMemoryBudget {
		t.Errorf("default budget %d, hook %t, poll at the budget gives %q", budget, hooked, atBudget)
	}
}

func TestCcoreRouteBudgetsMatchThePresentEngineInFreshProcesses(t *testing.T) {
	if os.Getenv("CCORE_BUDGET_PROCESSES") == "" {
		t.Skip("starts nine test processes; set CCORE_BUDGET_PROCESSES=1")
	}
	run := func(arm string, mib int, views bool) map[string]string {
		cmd := exec.Command(os.Args[0], "-test.run=^TestCcoreRouteBudgetChild$", "-test.count=1", "-test.v")
		var env []string
		for _, kv := range os.Environ() { // a control variable inherited from the caller must not reach the child
			if !strings.HasPrefix(kv, "CCORE_BUDGET_CHILD=") && !strings.HasPrefix(kv, "CCORE_BUDGET_MIB=") && !strings.HasPrefix(kv, "CCORE_BUDGET_VIEWS=") {
				env = append(env, kv)
			}
		}
		cmd.Env = append(env, "CCORE_BUDGET_CHILD="+arm, fmt.Sprintf("CCORE_BUDGET_MIB=%d", mib), fmt.Sprintf("CCORE_BUDGET_VIEWS=%t", views), "GTS_TEST_CCORE_ROUTE=0", "GOMAXPROCS=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %d MiB: %v\n%s", arm, mib, err, out)
		}
		res := map[string]string{}
		for _, l := range strings.Split(string(out), "\n") {
			for _, key := range []string{"CCBUDGET ", "CCTREES ", "CCCORE ", "CCSERVED "} {
				if strings.HasPrefix(l, key) {
					res[key] = strings.TrimPrefix(l, key)
				}
			}
		}
		if res["CCBUDGET "] == "" || res["CCTREES "] == "" || res["CCCORE "] == "" || res["CCSERVED "] == "" {
			t.Fatalf("%s %d MiB: incomplete result lines\n%s", arm, mib, out)
		}
		return res
	}
	compared, viewsServed := 0, 0
	emptyErrHash := sha256.Sum256([]byte("(ERROR)"))
	emptyErrTree := fmt.Sprintf("0/0/true/%x", emptyErrHash[:4])
	for _, mib := range []int{3, 4, 8} {
		off := run("off", mib, false)
		// The uncertified arm hides the certificate, declines with not_certified,
		// and matches the route-off run identically.
		uncert := run("uncertified", mib, false)
		if uncert["CCBUDGET "] != off["CCBUDGET "] {
			t.Errorf("%d MiB, arm uncertified: reasons %s, route off gives %s", mib, uncert["CCBUDGET "], off["CCBUDGET "])
		}
		if uncert["CCTREES "] != off["CCTREES "] {
			t.Errorf("%d MiB, arm uncertified: trees differ:\n got %s\nwant %s", mib, uncert["CCTREES "], off["CCTREES "])
		}
		if want := "served=0 stop_memory_budget=0 other=6"; uncert["CCCORE "] != want {
			t.Errorf("%d MiB, arm uncertified: core counters %q, want %q", mib, uncert["CCCORE "], want)
		}
		compared++
		if !strings.Contains(off["CCBUDGET "], "memory_budget") {
			t.Errorf("%d MiB: the present engine never stopped for memory (%s); the case proves nothing", mib, off["CCBUDGET "])
		}
		offReasons, offTrees := strings.Split(off["CCBUDGET "], ","), strings.Split(off["CCTREES "], ",")
		accepted := ""
		for i, r := range offReasons {
			if r == string(gts.ParseStopAccepted) {
				accepted = offTrees[i]
			}
		}
		// Certified arms (both eager conversion and lazy views) serve every request
		// directly on the core without falling back to the present engine: either the
		// accepted tree (matching route-off) or a core empty stopped tree on
		// memory_budget.
		for _, viewsMode := range []bool{false, true} {
			label := "certified-eager"
			if viewsMode {
				label = "certified-views"
			}
			got := run("certified", mib, viewsMode)
			var served, stopped, other int
			fmt.Sscanf(got["CCCORE "], "served=%d stop_memory_budget=%d other=%d", &served, &stopped, &other)
			if served != 6 || stopped != 0 || other != 0 || got["CCSERVED "] != "111111" {
				t.Errorf("%d MiB, %s: core counters %q mask %q; want all 6 served by core with no declines", mib, label, got["CCCORE "], got["CCSERVED "])
			}
			reasons, trees := strings.Split(got["CCBUDGET "], ","), strings.Split(got["CCTREES "], ",")
			if len(reasons) != 6 || len(trees) != 6 {
				t.Fatalf("%d MiB, %s: incomplete result: %v %v", mib, label, reasons, trees)
			}
			memStops := 0
			for i := range reasons {
				switch reasons[i] {
				case string(gts.ParseStopAccepted):
					if viewsMode {
						viewsServed++
					}
					if accepted == "" || trees[i] != accepted {
						t.Errorf("%d MiB, %s, request %d: accepted tree %s, want %s", mib, label, i, trees[i], accepted)
					}
				case string(gts.ParseStopMemoryBudget):
					memStops++
					if trees[i] != emptyErrTree {
						t.Errorf("%d MiB, %s, request %d: memory_budget tree %s, want empty stopped ERROR tree %s", mib, label, i, trees[i], emptyErrTree)
					}
				default:
					t.Errorf("%d MiB, %s, request %d: unexpected stop reason %q", mib, label, i, reasons[i])
				}
			}
			if !viewsMode && mib <= 4 && memStops == 0 {
				t.Errorf("%d MiB, %s: expected at least one memory_budget stop", mib, label)
			}
			compared++
		}
	}
	if compared == 0 {
		t.Fatal("nothing was compared")
	}
	t.Logf("with views the core served %d of 18 requests under these budgets", viewsServed)
	fmt.Printf("CCCOUNT test=TestCcoreRouteBudgetsMatchThePresentEngineInFreshProcesses set=budget checked=%d\n", compared)
}

func TestCcoreRouteBudgetChild(t *testing.T) {
	arm := os.Getenv("CCORE_BUDGET_CHILD")
	if arm == "" {
		t.Skip("run by TestCcoreRouteBudgetsMatchThePresentEngineInFreshProcesses")
	}
	var mib int
	fmt.Sscan(os.Getenv("CCORE_BUDGET_MIB"), &mib)
	if arm == "certified" {
		defer ccoreCertifyAll()()
	}
	defer gts.CcoreTestViewsOn(os.Getenv("CCORE_BUDGET_VIEWS") == "true")()
	lang := ccoreRouteLang(t, "json")
	if arm == "uncertified" {
		// json has a certificate in the generated list and custom/uncertified
		// blobs now default to ccore. Exclude this synthetic blob via the test
		// certification so this arm exercises the declined-with-not_certified path.
		lang = ccoreCopyLanguage(lang)
		gts.CcoreTestSetBlob(lang, [32]byte{1})
		defer certifiedtest.Install(0, nil, [][32]byte{{1}})()
	}
	src := ccoreJSONSource(3000)
	var out, trees []string
	servedMask := ""
	gts.CcoreTestReset()
	for i := 0; i < 6; i++ {
		p := gts.NewParser(lang)
		p.SetAdmissionCandidateRoute(arm != "off")
		p.SetMemoryBudgetBytes(int64(mib) << 20)
		tr, err := p.Parse(src)
		if err != nil || tr == nil {
			out = append(out, "err")
			trees = append(trees, "err")
			servedMask += "0"
			continue
		}
		if gts.CcoreTestFromCore(tr) {
			servedMask += "1"
		} else {
			servedMask += "0"
		}
		out = append(out, string(tr.ParseRuntime().StopReason))
		root := tr.RootNode()
		h := sha256.Sum256([]byte(ccoreSExpr(tr, lang)))
		trees = append(trees, fmt.Sprintf("%d/%d/%t/%x", root.EndByte(), root.ChildCount(), root.HasError(), h[:4]))
		tr.Release()
	}
	decl, served := gts.CcoreTestCounters()
	other := int64(0)
	for k, v := range decl {
		if k != "stop_memory_budget" {
			other += v
		}
	}
	fmt.Printf("CCBUDGET %s\nCCTREES %s\nCCCORE served=%d stop_memory_budget=%d other=%d\nCCSERVED %s\n", strings.Join(out, ","), strings.Join(trees, ","), served, decl["stop_memory_budget"], other, servedMask)
}

func TestCcoreFieldLookupPassesOverAHiddenChildWithoutVisibleDescendants(t *testing.T) {
	got, found := gts.CcoreTestHiddenInvisibleFieldShape()
	if !found || got != 3 {
		t.Fatalf("lookup of field 1 gave node %d (found %t), want the second child, node 3", got, found)
	}
}

func TestCcoreFieldLookupReturnsTheOccurrenceOfAnInlineLeaf(t *testing.T) {
	path, ok := gts.CcoreTestFieldOccurrence()
	if !ok || len(path) != 1 || path[0] != 1 {
		t.Fatalf("field 1 gave path %v (found %t), want [1]: the leaf inside the hidden child, public child 1", path, ok)
	}
}

// ccoreSkipUnderRace skips a test in a build with the race detector. It reads
// the race build tag: the build information of a test binary does not carry
// the -race setting.
func ccoreSkipUnderRace(t *testing.T, why string) {
	t.Helper()
	if raceEnabled {
		t.Skip(why)
	}
}

func ccoreObjectJSON(pairs int) []byte {
	var b strings.Builder
	b.WriteString("{")
	for i := 0; i < pairs; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, "\"k%d\":%d", i, i)
	}
	b.WriteString("}\n")
	return []byte(b.String())
}

func ccoreNestedArrays(n int) []byte {
	return []byte(strings.Repeat("[", n) + strings.Repeat("]", n) + "\n")
}

func TestCcoreLedgerEqualsTheRealAllocation(t *testing.T) {
	ccoreSkipUnderRace(t, "the race detector adds allocations of its own to the TotalAlloc bound")
	defer ccoreCertifyAll()()
	lang := ccoreRouteLang(t, "json")
	for _, c := range []struct {
		name string
		src  []byte
	}{
		{"array of 300000", ccoreWideJSON(300000)},
		{"2000 nested arrays", ccoreNestedArrays(2000)},
		{"object of 60000 pairs", ccoreObjectJSON(60000)},
		{"20000 unbalanced brackets", []byte(strings.Repeat("[", 20000))},
	} {
		t.Run(c.name, func(t *testing.T) {
			var at0, at1 runtime.MemStats
			stopLease := gts.CcoreTestParserLease(func(_ uintptr, before bool) {
				if before {
					runtime.ReadMemStats(&at0)
				}
			})
			defer stopLease()
			var total int64
			stopAcc := gts.CcoreTestAccountProbe(func(b, a, _, _ int64) { runtime.ReadMemStats(&at1); total = b + a })
			defer stopAcc()
			gts.CcoreTestDrainPool(lang)
			gts.DrainArenaPools()
			p := ccoreRouteParser(lang)
			p.SetMemoryBudgetBytes(1 << 40)
			gts.CcoreTestReset()
			tr, ok := gts.CcoreTestFullParse(p, c.src)
			if tr != nil {
				tr.Release()
			}
			if total == 0 {
				t.Fatalf("the account hook never ran (ok %t): the request did not reach the end of the conversion", ok)
			}
			real := int64(at1.TotalAlloc - at0.TotalAlloc)
			t.Logf("counted %d, allocated %d (%.1f%%)", total, real, 100*float64(total)/float64(real))
			if float64(total) < 0.90*float64(real) || float64(total) > 1.05*float64(real)+16384 {
				t.Fatalf("counted %d bytes for %d bytes really allocated; want 0.90 x allocated <= counted <= 1.05 x allocated + 16384", total, real)
			}
		})
	}
}

func ccoreCertifyIncr() func() {
	return gts.CcoreTestCertify(ccoreModesIncr, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")
}

func ccoreWalkDigest(tree *gts.Tree, lang *gts.Language) string {
	h := sha256.New()
	var visit func(n *gts.Node, field string)
	visit = func(n *gts.Node, field string) {
		s, e := n.StartPoint(), n.EndPoint()
		fmt.Fprintf(h, "%s|%d|%d|%d.%d|%d.%d|%v|%v|%v|%s;", n.Type(lang), n.StartByte(), n.EndByte(), s.Row, s.Column, e.Row, e.Column, n.IsNamed(), n.IsMissing(), n.HasError(), field)
		for i := 0; i < n.ChildCount(); i++ {
			visit(n.Child(i), n.FieldNameForChild(i, lang))
		}
	}
	visit(tree.RootNode(), "")
	return fmt.Sprintf("%x", h.Sum(nil))
}

func ccoreReplace(src []byte, at int, b byte) ([]byte, gts.InputEdit) {
	out := append([]byte(nil), src...)
	out[at] = b
	p0 := ccorePoint(src, at)
	return out, gts.InputEdit{StartByte: uint32(at), OldEndByte: uint32(at + 1), NewEndByte: uint32(at + 1),
		StartPoint: p0, OldEndPoint: ccorePoint(src, at+1), NewEndPoint: ccorePoint(out, at+1)}
}

func ccoreDeleteByte(src []byte, at int) ([]byte, gts.InputEdit) {
	out := append(append([]byte(nil), src[:at]...), src[at+1:]...)
	p0 := ccorePoint(src, at)
	return out, gts.InputEdit{StartByte: uint32(at), OldEndByte: uint32(at + 1), NewEndByte: uint32(at),
		StartPoint: p0, OldEndPoint: ccorePoint(src, at+1), NewEndPoint: p0}
}

func ccoreGateSource(lang string, n int) []byte {
	switch lang {
	case "json":
		return ccoreJSONSource(n / 12)
	case "python":
		return ccorePythonSource(n)
	}
	var b strings.Builder
	for i := 0; b.Len() < n; i++ {
		if lang == "c" {
			fmt.Fprintf(&b, "int f%d(int a) { return a + %d; }\n", i, i)
		} else {
			fmt.Fprintf(&b, "function f%d(a: number): number { return a + %d; }\n", i, i)
		}
	}
	return []byte(b.String())
}

func TestCcoreInvariantGateThroughTheRoute(t *testing.T) {
	defer ccoreCertifyIncr()()
	for _, name := range []string{"json", "python", "c", "typescript"} {
		t.Run(name, func(t *testing.T) {
			lang := ccoreRouteLang(t, name)
			src := ccoreGateSource(name, 4000)
			p, fp := ccoreRouteParser(lang), ccoreRouteParser(lang)
			gts.CcoreTestReset()
			tree, err := p.Parse(src)
			if err != nil || tree == nil || !gts.CcoreTestFromCore(tree) {
				t.Fatalf("setup: %v", err)
			}
			steps, errSteps := 0, 0
			for i := 0; i < 72; i++ {
				at := 3 + (i*131)%(len(src)-8)
				for at < len(src)-3 && !(src[at] >= '0' && src[at] <= '8') {
					at++
				}
				var next []byte
				var e gts.InputEdit
				switch {
				case i%12 == 5: // a syntax break
					next, e = ccoreInsert(src, 4, '}')
				case i%12 == 6: // and its repair
					next, e = ccoreDeleteByte(src, 4)
				case i%3 == 0:
					next, e = ccoreReplace(src, at, src[at]+1)
				case i%3 == 1:
					next, e = ccoreInsert(src, at, '1')
				default:
					next, e = ccoreInsert(src, at, '2')
				}
				tree.Edit(e)
				nt, err := p.ParseIncremental(next, tree)
				if err != nil || nt == nil {
					t.Fatalf("step %d: %v", i, err)
				}
				fresh, err := fp.Parse(next)
				if err != nil {
					t.Fatal(err)
				}
				if ccoreWalkDigest(nt, lang) != ccoreWalkDigest(fresh, lang) {
					t.Fatalf("step %d: the incremental tree differs from a fresh parse", i)
				}
				root := nt.RootNode()
				if root.Type(lang) == "ERROR" && !root.HasError() {
					t.Fatalf("step %d: an ERROR root without HasError", i)
				}
				if root.HasError() {
					errSteps++
				}
				if int(root.EndByte()) != len(next) {
					t.Fatalf("step %d: the root ends at %d, the input has %d bytes", i, root.EndByte(), len(next))
				}
				fresh.Release()
				tree.Release()
				tree, src = nt, next
				steps++
			}
			// A reparse without edits returns the same tree and allocates nothing. Each closure
			// checks for a parse error and releases a handle that is not the tree it started with.
			var out *gts.Tree
			var reparseErr error
			routeAllocs := testing.AllocsPerRun(50, func() {
				var o *gts.Tree
				o, err := p.ParseIncremental(src, tree)
				if err != nil && reparseErr == nil {
					reparseErr = err
				}
				if o != nil {
					out = o
					o.Release() // every non-nil handle, also the old tree itself: the unchanged-tree path adds one each call
				}
			})
			if reparseErr != nil {
				t.Fatalf("a reparse without edits: %v", reparseErr)
			}
			if out != tree {
				t.Errorf("a reparse without edits returned another tree")
			}
			if n := gts.TreeExtraHandles(tree); n != 0 {
				t.Errorf("%d handles of the tree are outstanding after the measured reparses", n)
			}
			if routeAllocs != 0 {
				t.Errorf("a reparse without edits allocated %v times, want 0", routeAllocs)
			}
			off := ccoreRouteParser(lang)
			off.SetAdmissionCandidateRoute(false)
			presentTree, perr := off.Parse(src)
			if perr != nil || presentTree == nil {
				t.Fatalf("present engine parse: %v", perr)
			}
			var presentErr error
			presentAllocs := testing.AllocsPerRun(50, func() {
				o, err := off.ParseIncremental(src, presentTree)
				if err != nil && presentErr == nil {
					presentErr = err
				}
				if o != nil {
					o.Release()
				}
			})
			if presentErr != nil {
				t.Fatalf("present engine reparse without edits: %v", presentErr)
			}
			t.Logf("CCNOEDITALLOC lang=%s route_allocs_per_reparse=%v present_engine_allocs_per_reparse=%v steps=%d error_steps=%d", name, routeAllocs, presentAllocs, steps, errSteps)
			if n := gts.TreeExtraHandles(presentTree); n != 0 {
				t.Errorf("%d handles of the present engine's tree are outstanding after the measured reparses", n)
			}
			presentTree.Release()
			tree.Release()
			if errSteps == 0 {
				t.Errorf("no step had an error: the break steps proved nothing")
			}
		})
	}
}

func TestCcoreFieldLookupEqualsTheNodeReaders(t *testing.T) {
	defer ccoreCertifyAll()()
	for _, name := range []string{"json", "python", "c", "typescript"} {
		t.Run(name, func(t *testing.T) {
			lang := ccoreRouteLang(t, name)
			gts.CcoreTestReset()
			// the gate input, and one text with equal leaves next to each other under different fields
			// (equal inline leaves share one record, so a lookup must name the occurrence)
			dup := map[string]string{
				"json":       `[1,1,[1,1],{"a":"a","b":"b"},[[1,1],[1,1]],{"a":{"a":{"a":"a"}}}]`,
				"python":     "a = a\nf(a, a)\nx = a + a\nx[a] = a\nb = a if a else a\nc = [a for a in a]\nd = {a: a}\na, a = a, a\nprint(a, a)\na.a.a(a)\nlambda a: a\nclass a(a): a = a\ndef a(a=a, *a, **a): return a\nfor a in a: a\nwith a as a: a\nimport a as a\nassert a, a\na[a:a]\na += a\nnot a == a\ntry:\n    a\nexcept a as a:\n    a\n",
				"c":          "int g(int a) { a = a; if (a == a) { return a + a; } x[a] = a; f(a, a); return a ? a : a; }\nint a = a;\nstruct a { int a; } a;\nvoid a(a a, a a) { a.a = a->a; a(a)(a); while (a) a++; for (a = a; a < a; a++) a; switch (a) { case a: a; } *a = &a; a = (a)a; a = sizeof(a); }\n",
				"typescript": "function g(a: number) { a = a; if (a == a) { return a + a; } x[a] = a; f(a, a); return a ? a : a; }\nclass a extends a { a: a = a; a(a: a): a { return a.a(a); } }\ninterface a { a: a; a(a: a): a }\nconst {a, a: a} = a; let [a, a] = a;\na => a; (a) => a; a<a>(a); new a(a); a as a; a!.a; a?.a; for (a of a) a; for (a in a) a; type a = a | a;\nimport a, {a as a} from 'a';\n",
			}[name]
			sample, _ := ccoreRouteSample(t, name)
			for _, src := range [][]byte{ccoreGateSource(name, 4000), []byte(dup), sample} {
				tree, err := ccoreRouteParser(lang).Parse(src)
				if err != nil || tree == nil || !gts.CcoreTestFromCore(tree) {
					t.Fatalf("setup: not served by the core: %v", err)
				}
				ccoreCompareFieldLookup(t, tree, lang, len(src) > 1000)
				tree.Release()
			}
		})
	}
}

func TestCcoreFieldLookupEqualsTheNodeReadersOnAnInlineLeafInAHiddenChild(t *testing.T) {
	path, ok := gts.CcoreTestFieldOccurrence()
	if !ok || len(path) != 1 || path[0] != 1 {
		t.Fatalf("conversion answered path %v (found %t); the readers' answer is public child 1", path, ok)
	}
}

func ccoreCompareFieldLookup(t *testing.T, tree *gts.Tree, lang *gts.Language, big bool) {
	t.Helper()
	{
		{
			nodes, lookups, diffs := gts.CcoreTestFieldLookupVsReaders(tree, lang)
			for _, d := range diffs {
				t.Error(d)
			}
			if (big && nodes < 100) || lookups < nodes {
				t.Fatalf("too little compared: %d nodes, %d lookups", nodes, lookups)
			}
			t.Logf("%d nodes, %d lookups compared, %d differences", nodes, lookups, len(diffs))
		}
	}
}

func TestCcoreDroppedTreeCopyIsCollectable(t *testing.T) {
	ccoreDroppedTreeCopyIsCollectable(t)
}

func TestCcoreViewsDroppedTreeCopyIsCollectable(t *testing.T) {
	defer gts.CcoreTestViewsOn(true)()
	ccoreDroppedTreeCopyIsCollectable(t)
}

func ccoreDroppedTreeCopyIsCollectable(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	defer ccoreCertifyIncr()()
	src := ccoreJSONSource(120)
	keep, err := ccoreRouteParser(lang).Parse(src) // stays alive: the copy is made from it
	if err != nil || keep == nil || !gts.CcoreTestFromCore(keep) {
		t.Fatalf("setup: %v", err)
	}
	defer keep.Release()
	if pre, err := ccoreRouteParser(lang).Parse(src); err == nil { // a released tree puts an arena in the pool
		pre.Release()
	}
	var freed atomic.Int32
	func() {
		cp := keep.Copy()
		ct := gts.CcoreTestCoreTree(cp)
		if ct == nil {
			t.Fatal("setup: the copy has no core tree")
		}
		runtime.SetFinalizer(ct, func(*ccore.Tree) { freed.Add(1) })
	}()
	for i := 0; i < 300 && freed.Load() < 1; i++ {
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
	if freed.Load() != 1 {
		t.Fatal("the core tree of a dropped copy was not collected")
	}
}

type heapScanner struct {
	gts.ExternalScanner
	keep unsafe.Pointer // *func(n int)
}

func ccoreKeepFn(f func(n int)) unsafe.Pointer { return unsafe.Pointer(&f) }
func ccoreCallKeep(p unsafe.Pointer, n int)    { (*(*func(int))(p))(n) }
func ccoreCountFn(f func() int) unsafe.Pointer { return unsafe.Pointer(&f) }
func ccoreCallCount(p unsafe.Pointer) int      { return (*(*func() int)(p))() }

func (h heapScanner) Scan(payload any, lex *gts.ExternalLexer, valid []bool) bool {
	ccoreCallKeep(h.keep, 1<<20)
	return h.ExternalScanner.Scan(payload, lex, valid)
}

// GOT_PARSE_MEMORY_HARD_CEILING_MB is the present engine's heap-growth backstop: a
// scanner that allocates outside the core's accounting stops the routed parse.
func TestCcoreRouteHardCeilingSeesMemoryOutsideTheCoreAccounting(t *testing.T) {
	py := ccoreRouteLang(t, "python")
	src := ccorePythonSource(80 << 10)
	t.Setenv("GOT_PARSE_MEMORY_HARD_CEILING_MB", "48")
	gts.ResetParseEnvConfigCacheForTests()
	t.Cleanup(gts.ResetParseEnvConfigCacheForTests)
	defer ccoreCertifyAll()()
	lang := ccoreCopyLanguage(py)
	// The scanner keeps 1 MiB per call, but at most holdCap MiB in all. The core stops at its
	// first forced sample, after 256 calls. The request then falls back to the present
	// engine, which runs the same scanner: without the cap that parse kept one MiB for each of
	// the 31,509 calls of the input (about 31 GiB). The first run in a process got that memory
	// as fresh, untouched pages; a second run had to reuse and clear it and did not finish.
	const holdCap = 320
	var hold [][]byte
	lang.ExternalScanner = ccoreWrapped(py, func(in gts.ExternalScanner) gts.ExternalScanner {
		return heapScanner{ExternalScanner: in, keep: ccoreKeepFn(func(n int) {
			if len(hold) < holdCap {
				hold = append(hold, make([]byte, n))
			}
		})}
	})
	rp := ccoreRouteParser(lang)
	gts.CcoreTestReset()
	// The ceiling measures heap growth from the live heap when the request starts. Memory
	// that an earlier test or an earlier run of this test left as garbage would sit in that
	// baseline; the collector then frees it in the middle of the parse and the growth stays
	// below the ceiling although the scanner holds 300 MiB. Collect first.
	runtime.GC()
	runtime.GC()
	heldAtFirstSample, samples := -1, 0
	defer gts.CcoreTestPollProbe(func(total int64, sample bool, converting bool) {
		if sample {
			if samples++; samples == 1 {
				heldAtFirstSample = len(hold)
			}
		}
	})()
	tr, err := rp.Parse(src)
	if err != nil || tr == nil {
		t.Fatalf("parse: %v", err)
	}
	decl, served := gts.CcoreTestCounters()
	held := len(hold)
	hold = nil
	if served != 1 || len(decl) != 0 || tr.ParseRuntime().StopReason != gts.ParseStopMemoryBudget || !gts.CcoreTestFromCore(tr) {
		t.Fatalf("the scanner held %d MiB outside the accounting; core served %d, declines %v, stop %q, fromCore %t", held, served, decl, tr.ParseRuntime().StopReason, gts.CcoreTestFromCore(tr))
	}
	// The stop must come from the first forced heap sample inside the parse, not from the
	// check after the conversion.
	if heldAtFirstSample < 49 || heldAtFirstSample > holdCap {
		t.Fatalf("first forced sample saw %d MiB held (%d samples), want the sample inside the parse with more than 48 MiB", heldAtFirstSample, samples)
	}
	t.Logf("scanner held %d MiB at the first forced sample; routed result stop %q", heldAtFirstSample, tr.ParseRuntime().StopReason)
}

func ccoreCopyLanguage(l *gts.Language) *gts.Language {
	c := reflect.New(reflect.TypeOf(l).Elem())
	c.Elem().Set(reflect.ValueOf(l).Elem()) // a struct copy, as a caller's `c := *l` makes (reflect keeps go vet quiet)
	return c.Interface().(*gts.Language)
}

func TestCcoreJSONEndOfInputFlagCannotBeToldApart(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	sha, ok := lang.GrammarBlobSHA256()
	if !ok || fmt.Sprintf("%x", sha) != "ad656555b6909bc8efbf40eceb2ac98121f7abdf707c829c9dc03ebe6d83bfbf" {
		t.Fatalf("unexpected JSON blob: %x, present=%t", sha, ok)
	}
	flagged := ccoreCopyLanguage(lang)
	flagged.LexStates = append([]gts.LexState(nil), lang.LexStates...)
	seen := make(map[int]bool)
	for _, state := range lang.LexStates {
		if state.EOF >= 0 && !seen[state.EOF] {
			seen[state.EOF] = true
			target := &flagged.LexStates[state.EOF]
			if target.AcceptToken == 0 && !target.Skip && !target.AcceptEOF {
				target.AcceptEOF = true
			}
		}
	}
	if !flagged.LexStates[21].AcceptEOF || lang.LexStates[21].AcceptEOF {
		t.Fatal("JSON end-of-input state changed")
	}
	defer ccoreCertifyAll()()
	inputs := []string{"", " ", "\n\n", "1", "-", "1.", "1e", "true", "tru", "nul", "\"", "\"abc", "\"a\\", "[", "[1", "[1,", "[1,]", "{", "{\"a\"", "{\"a\":", "{\"a\":1", "{\"a\":1,", "/", "/*", "// c", "[1] ", "[1]x", "\x00", "[\"\xff\"]", "[[[[[[[[1]]]]]]]]", string(ccoreJSONSource(30))}
	for _, input := range inputs {
		parse := func(l *gts.Language) string {
			gts.CcoreTestReset()
			tree, err := ccoreRouteParser(l).Parse([]byte(input))
			if err != nil || tree == nil {
				t.Fatalf("%q: %v", input, err)
			}
			defer tree.Release()
			if _, served := gts.CcoreTestCounters(); served != 1 {
				t.Fatalf("%q: core did not serve the parse", input)
			}
			return ccoreWalkDigest(tree, l)
		}
		if got, want := parse(lang), parse(flagged); got != want {
			t.Fatalf("%q: end-of-input flag changed the tree: %s != %s", input, got, want)
		}
	}
}

func ccoreWrapped(l *gts.Language, wrap func(gts.ExternalScanner) gts.ExternalScanner) gts.ExternalScanner {
	return gts.CcoreTestWrapScanner(l.ExternalScanner, wrap)
}

func ccoreColdRun(t *testing.T, lang *gts.Language, src []byte, budget int64) (base, alloc, charged, held int64, polls []ccorePoll, served bool, decl map[string]int64) {
	t.Helper()
	gts.CcoreTestDrainPool(lang)
	gts.DrainArenaPools()
	stop1 := gts.CcoreTestAccountProbe(func(b, a, c, h int64) { base, alloc, charged, held = b, a, c, h })
	defer stop1()
	stop2 := gts.CcoreTestPollProbe(func(total int64, sample, conv bool) { polls = append(polls, ccorePoll{total, sample, conv}) })
	defer stop2()
	p := ccoreRouteParser(lang)
	p.SetMemoryBudgetBytes(budget)
	gts.CcoreTestReset()
	tr, ok := gts.CcoreTestFullParse(p, src)
	if tr != nil {
		tr.Release()
	}
	var n int64
	decl, n = gts.CcoreTestCounters()
	return base, alloc, charged, held, polls, ok && n == 1, decl
}

type ccorePoll struct {
	total      int64
	sample     bool
	converting bool
}

func TestCcoreRoutePeakHeapIsAtMostThePresentEnginesPlusG(t *testing.T) {
	ccoreSkipUnderRace(t, "the race detector adds allocations of its own to the TotalAlloc bounds")
	defer ccoreCertifyAll()()
	json := ccoreRouteLang(t, "json")
	py := ccoreRouteLang(t, "python")
	type input struct {
		name string
		lang *gts.Language
		src  []byte
	}
	inputs := []input{
		{"array of 300000", json, ccoreWideJSON(300000)},
		{"2000 nested arrays", json, ccoreNestedArrays(2000)},
		{"object of 60000 pairs", json, ccoreObjectJSON(60000)},
		{"20000 unbalanced brackets", json, []byte(strings.Repeat("[", 20000))},
		{"python of 80 KiB", py, ccorePythonSource(80 << 10)},
	}
	old := debug.SetGCPercent(-1)
	defer debug.SetGCPercent(old)
	alloc := func() uint64 { var m runtime.MemStats; runtime.ReadMemStats(&m); return m.TotalAlloc }
	for _, in := range inputs {
		base, a, _, _, _, served, decl := ccoreColdRun(t, in.lang, in.src, 1<<40)
		if !served {
			t.Errorf("%s: not served by the core (%v)", in.name, decl)
			continue
		}
		full := base + a
		for _, frac := range []int64{4, 2} {
			budget := full / frac
			gts.DrainArenaPools()
			runtime.GC()
			pp := gts.NewParser(in.lang)
			pp.SetAdmissionCandidateRoute(false)
			pp.SetMemoryBudgetBytes(budget)
			a0 := alloc()
			present, err := pp.Parse(in.src)
			presentGrown := int64(alloc() - a0)
			if err != nil || present == nil {
				t.Fatalf("%s: present engine: %v", in.name, err)
			}
			reason := present.ParseRuntime().StopReason
			present.Release()
			var routeGrown int64
			gts.CcoreTestDrainPool(in.lang)
			gts.DrainArenaPools()
			runtime.GC()
			rp := ccoreRouteParser(in.lang)
			rp.SetMemoryBudgetBytes(budget)
			gts.CcoreTestReset()
			b0 := alloc()
			tr, ok := gts.CcoreTestFullParse(rp, in.src)
			routeGrown = int64(alloc() - b0)
			var routeStop gts.ParseStopReason
			if tr != nil {
				routeStop = tr.ParseStopReason()
				tr.Release()
			}
			d, _ := gts.CcoreTestCounters()
			t.Logf("%s, budget 1/%d of %d: present engine %q allocated %d; route %q allocated %d (declines %v)", in.name, frac, full, reason, presentGrown, routeStop, routeGrown, d)
			if !ok || routeStop != gts.ParseStopMemoryBudget || len(d) != 0 {
				t.Errorf("%s, budget %d: the route served %t stop %q, declines %v; want core-served memory_budget stop", in.name, budget, ok, routeStop, d)
			}
			if routeGrown > presentGrown+262144 {
				t.Errorf("%s, budget %d: the route allocated %d bytes, the present engine %d (stop %q); want the route at most %d", in.name, budget, routeGrown, presentGrown, reason, presentGrown+262144)
			}
		}
	}
}

func TestCcoreLedgerEqualsTheRealAllocationOnAReparse(t *testing.T) {
	defer gts.CcoreTestViewsOn(false)()
	ccoreSkipUnderRace(t, "the race detector adds allocations of its own to the TotalAlloc bound")
	defer ccoreCertifyIncr()()
	lang := ccoreRouteLang(t, "json")
	for _, c := range []struct {
		name string
		src  []byte
	}{
		{"array of 100000", ccoreWideJSON(100000)},
		{"object of 30000 pairs", ccoreObjectJSON(30000)},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := ccoreRouteParser(lang)
			p.SetMemoryBudgetBytes(1 << 40)
			gts.CcoreTestReset()
			old, err := p.Parse(c.src)
			if err != nil || old == nil || !gts.CcoreTestFromCore(old) {
				t.Fatalf("setup: %v", err)
			}
			defer old.Release()
			at := bytes.IndexByte(c.src[len(c.src)/2:], '1') + len(c.src)/2 // a digit in the middle
			next, e := ccoreReplace(c.src, at, c.src[at]+1)
			old.Edit(e)
			var at0, at1 runtime.MemStats
			stopLease := gts.CcoreTestParserLease(func(_ uintptr, before bool) {
				if before {
					runtime.ReadMemStats(&at0)
				}
			})
			defer stopLease()
			var charged int64
			// Exclude the old store, which was allocated before this request.
			oldPages := int64(gts.CcoreTestStoreBytes(old))
			stopAcc := gts.CcoreTestAccountProbe(func(b, a, _, _ int64) { runtime.ReadMemStats(&at1); charged = b + a - oldPages })
			defer stopAcc()
			gts.CcoreTestDrainPool(lang)
			gts.DrainArenaPools()
			nt, err := p.ParseIncremental(next, old)
			if err != nil || nt == nil {
				t.Fatal(err)
			}
			defer nt.Release()
			if _, served := ccoreIncrCount(t); served != 1 {
				t.Fatalf("the reparse was not served incrementally (%d)", served)
			}
			if charged == 0 {
				t.Fatal("the account hook never ran")
			}
			real := int64(at1.TotalAlloc - at0.TotalAlloc)
			t.Logf("reparse: charged %d, allocated %d (%.1f%%)", charged, real, 100*float64(charged)/float64(real))
			if float64(charged) < 0.90*float64(real) || float64(charged) > 1.05*float64(real)+16384 {
				t.Fatalf("charged %d bytes for %d bytes really allocated; want 0.90 x allocated <= charged <= 1.05 x allocated + 16384", charged, real)
			}
		})
	}
}

func init() {
	py := grammars.DetectLanguageByName("python").Language()
	inner := gts.CcoreTestInnermostScanner(py.ExternalScanner)
	payload := inner.Create()
	inner.Destroy(payload)
	scanmode.RegisterScanner(heapScanner{}, payload, true, func(v any) (any, []byte, bool) { return v, nil, true })
	scanmode.RegisterScanner(gradPanicScanner{}, (*gradPanicPayload)(nil), true, func(v any) (any, []byte, bool) { return v, nil, true })
}

func TestCcoreDefaultServesJSON(t *testing.T) {
	if os.Getenv("GTS_TEST_CCORE_ROUTE") == "1" {
		t.Skip("the route-on run certifies every language")
	}
	lang := ccoreRouteLang(t, "json")
	p := gts.NewParser(lang)
	for i, src := range [][]byte{[]byte(`[123,456]`), []byte(`[123,]`)} {
		tree, err := p.Parse(src)
		if err != nil || tree == nil || !gts.CcoreTestFromCore(tree) {
			t.Fatalf("default parse %q was not served: %v", src, err)
		}
		if tree.RootNode().HasError() != (i == 1) {
			t.Fatalf("unexpected error state for %q", src)
		}
		tree.Release()
	}
	src := []byte(`[123,456]`)
	tree, err := p.Parse(src)
	if err != nil || tree == nil {
		t.Fatal(err)
	}
	defer tree.Release()
	_, _, counts := gts.CcoreTestViewCounters()
	before := counts["shortcut_reparses"]
	nextSrc, edit := ccoreReplace(src, 2, '4')
	tree.Edit(edit)
	next, err := p.ParseIncremental(nextSrc, tree)
	if err != nil || next == nil || !gts.CcoreTestFromCore(next) {
		t.Fatalf("reparse: %v", err)
	}
	defer next.Release()
	_, incremental := gts.CcoreTestIncr()
	_, _, counts = gts.CcoreTestViewCounters()
	if incremental == 0 || counts["shortcut_reparses"] != before+1 {
		t.Fatal("reparse did not use the incremental shortcut")
	}
	p.SetAdmissionCandidateRoute(false)
	legacy, err := p.Parse(src)
	if err != nil || legacy == nil || gts.CcoreTestFromCore(legacy) {
		t.Fatalf("opt-out parse: %v", err)
	}
	legacy.Release()
	// Uncertified/custom languages are served by internal/ccore by default (Q1).
	uncertified, err := gts.NewParser(ccoreUncertifiedJSONLanguage(t)).Parse(src)
	if err != nil || uncertified == nil || !gts.CcoreTestFromCore(uncertified) {
		t.Fatalf("parse of an uncertified custom blob should use core: %v", err)
	}
	uncertified.Release()
	// An explicitly excluded uncertified blob is still declined.
	exclLang := ccoreCopyLanguage(lang)
	gts.CcoreTestSetBlob(exclLang, [32]byte{9})
	restoreExcl := certifiedtest.Install(0, nil, [][32]byte{{9}})
	excluded, err := gts.NewParser(exclLang).Parse(src)
	restoreExcl()
	if err != nil || excluded == nil || gts.CcoreTestFromCore(excluded) {
		t.Fatalf("parse of an explicitly excluded blob: %v", err)
	}
	excluded.Release()
}

func ccoreUncertifiedJSONLanguage(t *testing.T) *gts.Language {
	t.Helper()
	lang := ccoreCopyLanguage(ccoreRouteLang(t, "json"))
	gts.CcoreTestSetBlob(lang, [32]byte{})
	return lang
}

// A reparse without edits returns the old tree for a grammar without a
// certificate, on the first call (which records the answer on the language) and
// on every later one (which reads it), and a parser that opted out of the core
// does not hand back a tree the core built.
//
// The body runs in a child process: there no test certification was ever
// installed, as in production, so the short first test of the reparse answers.
func TestCcoreUnchangedReparseWithACertificateInTheBuild(t *testing.T) {
	if os.Getenv("GTS_TEST_CCORE_ROUTE") == "1" {
		t.Skip("the route-on run certifies every language")
	}
	if os.Getenv("GTS_TEST_CCORE_UNCHANGED_CHILD") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestCcoreUnchangedReparseWithACertificateInTheBuild$", "-test.count=1")
		cmd.Env = append(os.Environ(), "GTS_TEST_CCORE_UNCHANGED_CHILD=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("child: %v\n%s", err, out)
		}
		return
	}
	if gts.CcoreTestEverTest() {
		t.Fatal("setup: a test certification was installed in the child process")
	}
	uncertified := gts.NewParser(ccoreUncertifiedJSONLanguage(t))
	src := []byte(`[123,456]`)
	tree, err := uncertified.Parse(src)
	if err != nil || tree == nil || !gts.CcoreTestFromCore(tree) {
		t.Fatalf("parse of an uncertified custom blob should use core: %v", err)
	}
	defer tree.Release()
	for i := 0; i < 3; i++ {
		again, err := uncertified.ParseIncremental(src, tree)
		if err != nil || again != tree {
			t.Fatalf("reparse %d without edits of an uncertified custom grammar did not return the old tree: %v", i, err)
		}
	}
	optedOut := gts.NewParser(ccoreUncertifiedJSONLanguage(t))
	optedOut.SetAdmissionCandidateRoute(false)
	legacyTree, err := optedOut.Parse(src)
	if err != nil || legacyTree == nil || gts.CcoreTestFromCore(legacyTree) {
		t.Fatalf("opt-out parse of an uncertified custom blob: %v", err)
	}
	defer legacyTree.Release()
	for i := 0; i < 3; i++ {
		again, err := optedOut.ParseIncremental(src, legacyTree)
		if err != nil || again != legacyTree {
			t.Fatalf("reparse %d without edits of an opted-out grammar did not return the old tree: %v", i, err)
		}
	}

	js := gts.NewParser(ccoreRouteLang(t, "json"))
	jsrc := []byte(`[123,456]`)
	core, err := js.Parse(jsrc)
	if err != nil || core == nil || !gts.CcoreTestFromCore(core) {
		t.Fatalf("json parse was not served by the core: %v", err)
	}
	defer core.Release()
	same, err := js.ParseIncremental(jsrc, core)
	if err != nil || same != core {
		t.Fatalf("a reparse without edits by the core's own parser did not return the old tree: %v", err)
	}
	js.SetAdmissionCandidateRoute(false)
	other, err := js.ParseIncremental(jsrc, core)
	if err != nil || other == nil {
		t.Fatalf("reparse after opting out: %v", err)
	}
	if other == core || gts.CcoreTestFromCore(other) {
		t.Fatal("a parser that opted out of the core handed back a tree the core built")
	}
	other.Release()
}

func TestCcoreDefaultIgnoresCandidateDefaultOff(t *testing.T) {
	if os.Getenv("GTS_TEST_CCORE_ENV_CHILD") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestCcoreDefaultIgnoresCandidateDefaultOff$", "-test.count=1")
		cmd.Env = append(os.Environ(), "GTS_ADMISSION_CANDIDATE=0", "GTS_TEST_CCORE_ENV_CHILD=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("child: %v\n%s", err, out)
		}
		return
	}
	if gts.AdmissionCandidateRouteDefault() {
		t.Fatal("environment did not disable the candidate default")
	}
	for _, setDefault := range []bool{false, true} {
		if setDefault {
			gts.SetAdmissionCandidateRouteDefault(false)
		}
		tree, err := gts.NewParser(ccoreRouteLang(t, "json")).Parse([]byte(`{"x":1}`))
		if err != nil || tree == nil || !gts.CcoreTestFromCore(tree) {
			t.Fatalf("default-off parse: %v", err)
		}
		tree.Release()
	}
}

func TestCcorePanicInConversionFallsBack(t *testing.T) {
	defer gts.CcoreTestViewsOn(false)()
	json := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(3000)
	defer ccoreCertifyAll()()
	var requests, poolReturns int
	defer gts.CcoreTestParserLease(func(_ uintptr, before bool) {
		if before {
			requests++
		} else {
			poolReturns++
		}
	})()
	defer gts.CcoreTestPanicInConversion(2048)()
	gts.CcoreTestReset()
	tr, err := ccoreRouteParser(json).Parse(src)
	if err != nil || tr == nil {
		t.Fatalf("parse: %v", err)
	}
	defer tr.Release()
	decl, served := gts.CcoreTestCounters()
	if served != 0 || decl["panic"] != 1 || gts.CcoreTestFromCore(tr) {
		t.Fatalf("served %d, declines %v", served, decl)
	}
	if requests != 1 || poolReturns != 0 {
		t.Fatalf("parser leases=%d, pool returns=%d; want one lease and no returns", requests, poolReturns)
	}
}

func TestCcoreReparseDeclineAttemptsOnce(t *testing.T) {
	defer gts.CcoreTestViewsOn(false)()
	defer ccoreCertifyAll()()
	lang := ccoreRouteLang(t, "json")
	for _, profiled := range []bool{false, true} {
		t.Run(fmt.Sprintf("profiled=%t", profiled), func(t *testing.T) {
			p := ccoreRouteParser(lang)
			src := ccoreJSONSource(400)
			old, err := p.Parse(src)
			if err != nil || old == nil {
				t.Fatalf("old parse: %v", err)
			}
			defer old.Release()
			end := uint32(len(src))
			old.Edit(gts.InputEdit{StartByte: end, OldEndByte: end, NewEndByte: end + 1})
			changed := append(append([]byte(nil), src...), ' ')
			attempts := 0
			defer gts.CcoreTestParserLease(func(_ uintptr, before bool) {
				if before {
					attempts++
				}
			})()
			restorePanic := gts.CcoreTestPanicInConversion(1024)
			defer restorePanic()
			gts.CcoreTestReset()
			var tree *gts.Tree
			if profiled {
				tree, _, err = p.ParseIncrementalProfiled(changed, old)
			} else {
				tree, err = p.ParseIncremental(changed, old)
			}
			if err != nil || tree == nil {
				t.Fatalf("reparse: %v", err)
			}
			defer tree.Release()
			decl, _ := gts.CcoreTestCounters()
			if attempts != 1 || decl["panic"] != 1 {
				t.Fatalf("attempts=%d declines=%v, want one attempt and one panic decline", attempts, decl)
			}
			restorePanic()
			again, err := p.Parse(changed)
			if err != nil || again == nil || !gts.CcoreTestFromCore(again) {
				t.Fatalf("later parse did not use core: %v", err)
			}
			again.Release()
		})
	}
}

func ccoreIncrCount(t *testing.T) (map[string]int64, int64) {
	t.Helper()
	return gts.CcoreTestIncr()
}

func TestCcoreIncrProfile(t *testing.T) {
	defer ccoreCertifyIncr()()
	shippedLang := ccoreRouteLang(t, "json")
	// Use a synthetic blob identity when testing the non-ErrReuse fresh
	// fallback profile so the test stays independent of JSON's shipped ErrReuse
	// certificate.
	noErrReuseLang := ccoreCopyLanguage(shippedLang)
	gts.CcoreTestSetBlob(noErrReuseLang, [32]byte{2})
	cases := []struct {
		name        string
		lang        *gts.Language
		oldHasError bool
		recordEdit  bool
		reason      string
	}{
		{name: "error=false", lang: shippedLang, recordEdit: true},
		{name: "error=true", lang: noErrReuseLang, oldHasError: true, recordEdit: true, reason: "ccore_fresh"},
		{name: "error=true/err_reuse=true", lang: shippedLang, oldHasError: true, recordEdit: true},
		{name: "missing_edit", lang: shippedLang, reason: "missing_edit_for_length_change"},
	}
	for _, useOptions := range []bool{false, true} {
		for _, tc := range cases {
			t.Run(fmt.Sprintf("options=%t/%s", useOptions, tc.name), func(t *testing.T) {
				p := ccoreRouteParser(tc.lang)
				src := ccoreJSONSource(300)
				if tc.oldHasError {
					src, _ = ccoreInsert(src, 20, '}')
				}
				old, err := p.Parse(src)
				if err != nil || old == nil || old.RootNode().HasError() != tc.oldHasError {
					t.Fatalf("old tree: %v", err)
				}
				defer old.Release()
				next, edit := ccoreInsert(src, 25, ' ')
				if tc.recordEdit {
					old.Edit(edit)
				}
				var tree *gts.Tree
				var profile gts.IncrementalParseProfile
				if useOptions {
					result, err := p.ParseWith(next, gts.WithOldTree(old), gts.WithProfiling())
					if err != nil || !result.ProfileAvailable {
						t.Fatalf("ParseWith: %v", err)
					}
					tree, profile = result.Tree, result.Profile
				} else {
					tree, profile, err = p.ParseIncrementalProfiled(next, old)
					if err != nil {
						t.Fatal(err)
					}
				}
				if tree == nil {
					t.Fatal("nil tree")
				}
				defer tree.Release()
				nodes, bytes, incremental := gts.CcoreTestReuse(tree)
				if runtimeReuse := tree.ParseRuntime().IncrementalOldTreeReuseRoute; runtimeReuse != incremental {
					t.Fatalf("runtime old-tree reuse = %t, core reported incremental = %t", runtimeReuse, incremental)
				}
				if tc.reason != "" {
					if incremental || !profile.ReuseUnsupported || profile.ReuseUnsupportedReason != tc.reason || profile.OldTreeReuseRoute || profile.ReusedSubtrees != 0 || profile.ReusedBytes != 0 {
						t.Fatalf("fresh core profile: %+v", profile)
					}
				} else if !incremental || nodes == 0 || bytes == 0 || profile.ReusedSubtrees != uint64(nodes) || profile.ReusedBytes != bytes || profile.ReuseUnsupported || profile.ReuseUnsupportedReason != "" || !profile.OldTreeReuseRoute {
					t.Fatalf("incremental core reuse=(%d, %d, %t) profile=%+v", nodes, bytes, incremental, profile)
				}
			})
		}
	}
}

func TestCcoreIncrSessionEqualsFresh(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	defer ccoreCertifyIncr()()
	src := ccoreJSONSource(300)
	p, fp := ccoreRouteParser(lang), ccoreRouteParser(lang)
	gts.CcoreTestReset()
	tree, err := p.Parse(src)
	if err != nil || tree == nil {
		t.Fatal(err)
	}
	steps, reused := 0, uint64(0)
	for i := 0; i < 60; i++ {
		var next []byte
		var e gts.InputEdit
		at := 5 + (i*131)%(len(src)-10)
		for at < len(src)-3 && !(src[at] >= '0' && src[at] <= '8') { // a digit: every edit below keeps the text valid json
			at++
		}
		switch i % 3 {
		case 0: // same-length replacement
			next, e = ccoreReplace(src, at, src[at]+1)
		case 1: // a typed character
			next, e = ccoreInsert(src, at, '1')
		default: // a deleted byte (the digit before a digit, or a typed one)
			if src[at+1] >= '0' && src[at+1] <= '9' {
				next, e = ccoreDeleteByte(src, at)
			} else {
				next, e = ccoreInsert(src, at, '2')
			}
		}
		tree.Edit(e)
		nt, err := p.ParseIncremental(next, tree)
		if err != nil || nt == nil {
			t.Fatal(err)
		}
		fresh, err := fp.Parse(next)
		if err != nil {
			t.Fatal(err)
		}
		if ccoreWalkDigest(nt, lang) != ccoreWalkDigest(fresh, lang) {
			t.Fatalf("step %d: the incremental tree differs from a fresh parse", i)
		}
		if has, edits, broken := gts.CcoreTestLink(nt); !has || edits != 0 || broken {
			t.Fatalf("step %d: new tree link has=%v edits=%d broken=%v", i, has, edits, broken)
		}
		if _, b, incr := gts.CcoreTestReuse(nt); incr {
			reused += b
		}
		fresh.Release()
		tree.Release()
		tree, src = nt, next
		steps++
	}
	tree.Release()
	fb, served := ccoreIncrCount(t)
	if served != int64(steps) || len(fb) != 0 || reused == 0 {
		t.Fatalf("steps %d: served incrementally %d, fallbacks %v, reused bytes %d", steps, served, fb, reused)
	}
}

// Each case in which a reparse is a fresh core parse, with its counter.
func TestCcoreIncrFallbackCases(t *testing.T) {
	defer gts.CcoreTestViewsOn(false)()
	lang := ccoreCopyLanguage(ccoreRouteLang(t, "json"))
	gts.CcoreTestSetBlob(lang, [32]byte{1})
	base := ccoreJSONSource(40)
	type tc struct {
		name  string
		modes uint8
		want  string // fallback counter that must be 1 ("" : served incrementally)
		setup func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree)
	}
	cases := []tc{
		{"clean", ccoreModesIncr, "", func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree) {
			out, e := ccoreInsert(src, 20, ' ')
			tree.Edit(e)
			return out, tree
		}},
		{"incr_not_certified", ccoreAllModes, "incr_not_certified", func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree) {
			out, e := ccoreInsert(src, 20, ' ')
			tree.Edit(e)
			return out, tree
		}},
		{"edit_over_budget", ccoreModesIncr, "edits_not_carried", func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree) {
			// A budget one byte above the pages the tree holds: the first page the edit
			// claims is refused, the store of the core tree is poisoned, the edit does not
			// reach it, and the reparse is a fresh parse by the core in a new store (counted
			// as edits_not_carried, no route decline) that equals the present engine's.
			pages := gts.CcoreTestEditBudget(tree, 1)
			gts.CcoreTestEditBudget(tree, int64(pages)+1)
			out, e := ccoreInsert(src, 20, ' ')
			tree.Edit(e)
			if _, _, broken := gts.CcoreTestLink(tree); !broken {
				t.Fatal("an edit whose pages the budget refuses did not mark the link as broken")
			}
			return out, tree
		}},
		{"old_tree_foreign", ccoreModesIncr, "old_tree_foreign", func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree) {
			gts.CcoreTestStripCore(tree) // a tree whose core tree is gone: as one from the present engine
			out, e := ccoreInsert(src, 20, ' ')
			tree.Edit(e)
			return out, tree
		}},
		{"edits_not_carried", ccoreModesIncr, "edits_not_carried", func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree) {
			out, e := ccoreInsert(src, 20, ' ')
			tree.Edit(e)
			gts.CcoreTestBreakLink(tree) // the edit did not reach the core tree
			return out, tree
		}},
		{"edit_mismatch", ccoreModesIncr, "edit_mismatch", func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree) {
			out, e := ccoreInsert(src, 20, ' ')
			out[300] = ' ' // a change the edit does not describe
			tree.Edit(e)
			return out, tree
		}},
		{"edit_mismatch_in_the_gap", ccoreModesIncr, "edit_mismatch", func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree) {
			// Two recorded replacements that keep the length, and a third change between them
			// that no edit describes. Comparing only the text before the first edit and after
			// the last one accepts this; the unchanged number between them would be reused.
			var at []int
			for i := 30; i < len(src)-8 && len(at) < 3; i++ {
				if src[i] >= '0' && src[i] <= '8' && (len(at) == 0 || i > at[len(at)-1]+40) {
					at = append(at, i)
				}
			}
			if len(at) < 3 {
				t.Fatal("setup: no three digits")
			}
			out := append([]byte(nil), src...)
			out[at[1]]++ // the change nobody recorded
			out[at[0]]++
			out[at[2]]++
			for _, i := range []int{at[0], at[2]} {
				tree.Edit(gts.InputEdit{StartByte: uint32(i), OldEndByte: uint32(i + 1), NewEndByte: uint32(i + 1),
					StartPoint: ccorePoint(src, i), OldEndPoint: ccorePoint(src, i+1), NewEndPoint: ccorePoint(out, i+1)})
			}
			return out, tree
		}},
		{"old_has_error", ccoreModesIncr, "old_has_error", func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree) {
			// make a tree with an error first, then edit that one
			bad, e0 := ccoreInsert(src, 20, '}')
			tree.Edit(e0)
			bt, err := p.ParseIncremental(bad, tree)
			if err != nil || !bt.RootNode().HasError() {
				t.Fatalf("setup: %v", err)
			}
			tree.Release()
			gts.CcoreTestReset()
			out, e := ccoreInsert(bad, 25, ' ')
			bt.Edit(e)
			return out, bt
		}},
		{"result_has_error", ccoreModesIncr, "result_has_error", func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree) {
			out, e := ccoreInsert(src, 20, '}')
			tree.Edit(e)
			return out, tree
		}},
		{"old_tree_released", ccoreModesIncr, "old_tree_released", func(t *testing.T, p *gts.Parser, tree *gts.Tree, src []byte) ([]byte, *gts.Tree) {
			out, e := ccoreInsert(src, 20, ' ')
			tree.Edit(e)
			gts.CcoreTestCoreTree(tree).Release() // the core tree's store entry is already released
			return out, tree
		}},
	}
	// With the ErrReuse mode the two error cases are served incrementally.
	for _, c := range cases {
		if c.name == "old_has_error" || c.name == "result_has_error" {
			withBit := c
			withBit.name += "_with_err_reuse"
			withBit.modes |= certified.ErrReuse
			withBit.want = ""
			cases = append(cases, withBit)
		}
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer gts.CcoreTestCertify(c.modes, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")()
			p, fp := ccoreRouteParser(lang), ccoreRouteParser(lang)
			tree, err := p.Parse(base)
			if err != nil {
				t.Fatal(err)
			}
			gts.CcoreTestReset()
			next, tree := c.setup(t, p, tree, base)
			nt, err := p.ParseIncremental(next, tree)
			if err != nil || nt == nil {
				t.Fatal(err)
			}
			fresh, _ := fp.Parse(next)
			if ccoreWalkDigest(nt, lang) != ccoreWalkDigest(fresh, lang) {
				t.Fatal("the result differs from a fresh parse")
			}
			fb, served := ccoreIncrCount(t)
			decl, _ := gts.CcoreTestCounters()
			if len(decl) != 0 {
				t.Fatalf("declines %v", decl)
			}
			if c.want == "" {
				if served != 1 || len(fb) != 0 {
					t.Fatalf("served %d fallbacks %v; want one incremental parse", served, fb)
				}
			} else if served != 0 || fb[c.want] != 1 || len(fb) != 1 {
				t.Fatalf("served %d fallbacks %v; want only %s", served, fb, c.want)
			}
			nt.Release()
			if tree != nt {
				tree.Release()
			}
			fresh.Release()
		})
	}
}

// ccoreEditsDescribe accepts the edit lists that turn the old text into the new one and refuses the rest.
func TestCcoreEditsDescribe(t *testing.T) {
	old := []byte("0123456789")
	ed := func(s, oe, ne uint32) gts.InputEdit {
		return gts.InputEdit{StartByte: s, OldEndByte: oe, NewEndByte: ne}
	}
	cases := []struct {
		name  string
		nw    string
		edits []gts.InputEdit
		ok    bool
	}{
		{"replace", "01234X6789", []gts.InputEdit{ed(5, 6, 6)}, true},
		{"insert", "01234XX56789", []gts.InputEdit{ed(5, 5, 7)}, true},
		{"two", "0Y2345X789", []gts.InputEdit{ed(1, 2, 2), ed(6, 7, 7)}, true},
		{"insert then delete after", "01X2345678", []gts.InputEdit{ed(2, 2, 3), ed(10, 11, 10)}, true},
		{"two with the gap unchanged", "0Y2345X789", []gts.InputEdit{ed(1, 2, 2), ed(6, 7, 7)}, true},
		{"two, a change in the gap between them", "0Y2Z45X789", []gts.InputEdit{ed(1, 2, 2), ed(6, 7, 7)}, false},
		{"two, a change in the gap, same lengths, wide", "0Y23Z5X789", []gts.InputEdit{ed(1, 2, 2), ed(6, 7, 7)}, false},
		{"second edit over the first (overlap)", "0AB3456789", []gts.InputEdit{ed(1, 3, 3), ed(1, 3, 3)}, false},
		{"second edit overlaps the first", "0AB3X56789", []gts.InputEdit{ed(1, 3, 3), ed(2, 5, 5)}, false},
		{"second edit overlaps the first, change outside both", "0AB3456780", []gts.InputEdit{ed(1, 3, 3), ed(2, 5, 5)}, false},
		{"insert inside the text the first edit wrote (overlap)", "0A1B3456789", []gts.InputEdit{ed(1, 3, 3), ed(2, 2, 3)}, false},
		{"touching edits: the second starts where the first ends", "0ABX456789", []gts.InputEdit{ed(1, 3, 3), ed(3, 4, 4)}, true},
		{"edits one byte apart", "0AB3X56789", []gts.InputEdit{ed(1, 3, 3), ed(4, 5, 5)}, true},
		{"touching edits: the second ends where the first starts", "0Y2B456789", []gts.InputEdit{ed(2, 4, 4), ed(1, 2, 2)}, true},
		{"edits one byte apart, the byte between changed", "0AB9X56789", []gts.InputEdit{ed(1, 3, 3), ed(4, 5, 5)}, false},
		{"delete then insert at the same place", "0123X56789", []gts.InputEdit{ed(4, 5, 4), ed(4, 4, 5)}, true},
		{"undescribed change", "01234X6789", []gts.InputEdit{ed(1, 2, 2)}, false},
		{"wrong length", "01234X678", []gts.InputEdit{ed(5, 6, 6)}, false},
		{"no edit, other text", "0123456780", nil, false},
		{"end before start", "0123456789", []gts.InputEdit{ed(5, 4, 4)}, false},
		{"past the end", "0123456789X", []gts.InputEdit{ed(11, 11, 12)}, false},
	}
	for _, c := range cases {
		if got := gts.CcoreTestEditsDescribe(old, []byte(c.nw), c.edits); got != c.ok {
			t.Errorf("%s: got %v, want %v", c.name, got, c.ok)
		}
	}
	for _, n := range []int{64, 65} {
		edits := make([]gts.InputEdit, n)
		if got := gts.CcoreTestEditsDescribe(old, old, edits); got != (n == 64) {
			t.Errorf("%d edits: got %v", n, got)
		}
	}
	// Two recorded replacements that keep the length; the number between them also became a
	// string, and no edit says so.
	oldJSON, newJSON := []byte("[1,0,123,0,3]"), []byte(`[4,0,"x",0,6]`)
	if gts.CcoreTestEditsDescribe(oldJSON, newJSON, []gts.InputEdit{ed(1, 2, 2), ed(11, 12, 12)}) {
		t.Error("a change between two recorded edits was described by them")
	}
	if !gts.CcoreTestEditsDescribe(oldJSON, newJSON, []gts.InputEdit{ed(1, 2, 2), ed(5, 8, 5+3), ed(11, 12, 12)}) {
		t.Error("three edits that cover every change were not accepted")
	}
}

// Copy, edit, reparse, then release the original, the copy and the new tree in
// every order: each tree has its own core tree, the others stay readable while
// one is released, and every core tree is released with its public tree.
func TestCcoreIncrLifecycleOrders(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	defer ccoreCertifyIncr()()
	src := ccoreJSONSource(120)
	at := 41
	for !(src[at] >= '0' && src[at] <= '8') {
		at++
	}
	next, e := ccoreReplace(src, at, src[at]+1)
	fp := ccoreRouteParser(lang)
	f, err := fp.Parse(next)
	if err != nil {
		t.Fatal(err)
	}
	freshDigest := ccoreWalkDigest(f, lang)
	f.Release()
	perms := [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	for _, perm := range perms {
		p := ccoreRouteParser(lang)
		a, err := p.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		b := a.Copy()
		a.Edit(e)
		a2, err := p.ParseIncremental(next, a)
		if err != nil || a2 == nil {
			t.Fatal(err)
		}
		trees := [3]*gts.Tree{a, b, a2}
		cts := [3]*ccore.Tree{gts.CcoreTestCoreTree(a), gts.CcoreTestCoreTree(b), gts.CcoreTestCoreTree(a2)}
		if cts[0] == nil || cts[1] == nil || cts[2] == nil || cts[0] == cts[1] || cts[0] == cts[2] || cts[1] == cts[2] {
			t.Fatalf("%v: the trees do not each have a core tree of their own", perm)
		}
		if ccoreWalkDigest(a2, lang) != freshDigest {
			t.Fatalf("%v: the reparse differs from a fresh parse", perm)
		}
		origDigest := ccoreWalkDigest(b, lang)
		for step, i := range perm {
			trees[i].Release()
			if !cts[i].Released() {
				t.Fatalf("%v: releasing tree %d left its core tree alive", perm, i)
			}
			for _, j := range perm[step+1:] {
				if cts[j].Released() || gts.CcoreTestCoreWalk(cts[j]) == 0 {
					t.Fatalf("%v: releasing tree %d damaged tree %d", perm, i, j)
				}
			}
			if !cts[1].Released() && ccoreWalkDigest(b, lang) != origDigest {
				t.Fatalf("%v: the copy changed", perm)
			}
		}
	}
	// The new tree goes on after the old tree and the copy are released.
	p := ccoreRouteParser(lang)
	gts.CcoreTestReset()
	a, _ := p.Parse(src)
	a.Edit(e)
	a2, _ := p.ParseIncremental(next, a)
	a.Release()
	at2 := 60
	for !(next[at2] >= '0' && next[at2] <= '8') {
		at2++
	}
	next2, e2 := ccoreReplace(next, at2, next[at2]+1)
	a2.Edit(e2)
	a3, err := p.ParseIncremental(next2, a2)
	if err != nil {
		t.Fatal(err)
	}
	if _, served := gts.CcoreTestIncr(); served != 2 {
		t.Fatalf("served %d incremental parses, want 2", served)
	}
	f, _ = fp.Parse(next2)
	if ccoreWalkDigest(a3, lang) != ccoreWalkDigest(f, lang) {
		t.Fatal("second reparse differs from fresh")
	}
	f.Release()
	a2.Release()
	a3.Release()
}

// A public tree that is dropped without Release does not keep its core tree
// reachable, and a pooled core parser does not keep the tree of its last parse.
func TestCcoreIncrDroppedTreeIsCollectable(t *testing.T) {
	ccoreIncrDroppedTreeIsCollectable(t)
}

func TestCcoreViewsIncrDroppedTreeIsCollectable(t *testing.T) {
	defer gts.CcoreTestViewsOn(true)()
	ccoreIncrDroppedTreeIsCollectable(t)
}

func ccoreIncrDroppedTreeIsCollectable(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	defer ccoreCertifyIncr()()
	src := ccoreJSONSource(120)
	var freed atomic.Int32
	{ // a released tree first: its arena goes to the pool, and the next tree takes it from there
		pre, err := ccoreRouteParser(lang).Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		pre.Release()
	}
	func() {
		p := ccoreRouteParser(lang)
		tree, err := p.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		runtime.SetFinalizer(gts.CcoreTestCoreTree(tree), func(*ccore.Tree) { freed.Add(1) })
		at := 41
		for !(src[at] >= '0' && src[at] <= '8') {
			at++
		}
		next, e := ccoreReplace(src, at, src[at]+1)
		tree.Edit(e)
		nt, err := p.ParseIncremental(next, tree) // neither tree is released
		if err != nil {
			t.Fatal(err)
		}
		runtime.SetFinalizer(gts.CcoreTestCoreTree(nt), func(*ccore.Tree) { freed.Add(1) })
	}()
	// Nothing else is parsed or released from here on: the dropped trees must be collectable
	// by themselves, without being retained by the arena pool.
	for i := 0; i < 300 && freed.Load() < 2; i++ {
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
	if freed.Load() != 2 {
		t.Fatalf("%d of 2 core trees were collected after the public trees were dropped", freed.Load())
	}
}

// The store of a long edit chain does not grow: after 1,000 edits through the
// public API (each old tree released) the pages are at most 1.5 times the first tree's.
func TestCcoreIncrStoreBoundAfter1000Edits(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	defer ccoreCertifyIncr()()
	src := ccoreJSONSource(300)
	p := ccoreRouteParser(lang)
	tree, err := p.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	first := gts.CcoreTestStoreBytes(tree)
	maxSeen := first
	for i := 0; i < 1000; i++ {
		at := 5 + (i*977)%(len(src)-10)
		for !(src[at] >= '0' && src[at] <= '8') {
			at++
		}
		next, e := ccoreReplace(src, at, src[at]+1)
		tree.Edit(e)
		nt, err := p.ParseIncremental(next, tree)
		if err != nil {
			t.Fatal(err)
		}
		tree.Release()
		tree, src = nt, next
		if b := gts.CcoreTestStoreBytes(tree); b > maxSeen {
			maxSeen = b
		}
	}
	defer tree.Release()
	if _, served := gts.CcoreTestIncr(); served < 1000 {
		t.Fatalf("served %d of 1000", served)
	}
	if float64(maxSeen) > 1.5*float64(first) {
		t.Fatalf("store pages grew from %d to %d bytes (more than 1.5 times) over 1,000 edits", first, maxSeen)
	}
	t.Logf("store pages: first tree %d bytes, largest %d, last %d", first, maxSeen, gts.CcoreTestStoreBytes(tree))
}

// Readers of a copy on other goroutines while the original is edited and reparsed
// (run under -race).
func TestCcoreIncrConcurrentReaders(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	defer ccoreCertifyIncr()()
	src := ccoreJSONSource(200)
	p := ccoreRouteParser(lang)
	tree, err := p.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	stop := make(chan struct{})
	reader := func(cp *gts.Tree) {
		defer wg.Done()
		ct := gts.CcoreTestCoreTree(cp)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if gts.CcoreTestCoreWalk(ct) == 0 {
				t.Error("empty walk")
				return
			}
		}
	}
	for i := 0; i < 3; i++ {
		cp := tree.Copy()
		wg.Add(1)
		go func() { reader(cp); cp.Release() }()
	}
	for i := 0; i < 40; i++ {
		at := 41 + (i*13)%100
		for !(src[at] >= '0' && src[at] <= '8') {
			at++
		}
		next, e := ccoreReplace(src, at, src[at]+1)
		tree.Edit(e)
		nt, err := p.ParseIncremental(next, tree)
		if err != nil {
			t.Fatal(err)
		}
		tree.Release()
		tree, src = nt, next
	}
	close(stop)
	wg.Wait()
	tree.Release()
}

// ccoreEdit reports whether the core tree
// took the edit and moves the core root; ccoreRoot reads it; ccoreLink is the one
// link (nil for a tree without a core tree).
func TestCcoreIncrSeams(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	defer ccoreCertifyIncr()()
	src := ccoreJSONSource(50)
	p := ccoreRouteParser(lang)
	tree, err := p.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	r0, ok := gts.CcoreTestSeamRoot(tree)
	if !ok || r0 == 0 || gts.CcoreTestSeamLink(tree) != gts.CcoreTestCoreTree(tree) {
		t.Fatalf("root %d ok %v", r0, ok)
	}
	at := 41
	for !(src[at] >= '0' && src[at] <= '8') {
		at++
	}
	_, e := ccoreReplace(src, at, src[at]+1)
	if !gts.CcoreTestSeamEdit(tree, e) {
		t.Fatal("the core tree did not take the edit")
	}
	if r1, _ := gts.CcoreTestSeamRoot(tree); r1 == r0 {
		t.Fatal("the core root did not move after the edit")
	}
	bad := e
	bad.StartByte, bad.OldEndByte = 9, 5 // start after end: refused, and the tree is marked as not carried
	if gts.CcoreTestSeamEdit(tree, bad) {
		t.Fatal("an edit with start after end was taken")
	}
	if _, _, broken := gts.CcoreTestLink(tree); !broken {
		t.Fatal("the refused edit did not mark the link")
	}
	gts.CcoreTestStripCore(tree)
	if gts.CcoreTestSeamLink(tree) != nil || gts.CcoreTestSeamEdit(tree, e) {
		t.Fatal("a tree without a core tree took an edit")
	}
	if _, ok := gts.CcoreTestSeamRoot(tree); ok {
		t.Fatal("a tree without a core tree has a core root")
	}
}

func TestCcoreReclamationIsCountedAgainstTheRequestBudget(t *testing.T) {
	ccoreSkipUnderRace(t, "the race detector changes the allocation sizes this test compares")
	defer ccoreCertifyIncr()()
	lang := ccoreRouteLang(t, "json")
	src := ccoreWideJSON(100000)
	lo, hi := len(src)/5, 4*len(src)/5
	changed := append([]byte(nil), src...)
	for i := lo; i < hi; i++ {
		if changed[i] == '1' {
			changed[i] = '7'
		}
	}
	final, e2 := ccoreReplace(changed, hi+1, changed[hi+1]) // a second, small edit for the reparse that drains
	// scenario: A -> B (the large replacement), release A, then reparse B -> C under a budget.
	var a *gts.Tree
	var m0, m1 runtime.MemStats // heap counters at the start of the request and after its drain
	var convs []bool            // for each limit check, whether the public tree was being built
	scenario := func(budget int64, releaseAt int) (totals []int64, declines map[string]int64, c *gts.Tree, fresh *gts.Tree) {
		p := ccoreRouteParser(lang)
		p.SetMemoryBudgetBytes(1 << 40)
		gts.CcoreTestEmptyPool(lang)
		gts.DrainArenaPools()
		gts.CcoreTestReset()
		var err error
		a, err = p.Parse(src)
		if err != nil || a == nil || !gts.CcoreTestFromCore(a) {
			t.Fatalf("setup: %v", err)
		}
		a.Edit(gts.InputEdit{StartByte: uint32(lo), OldEndByte: uint32(hi), NewEndByte: uint32(hi),
			StartPoint: ccorePoint(src, lo), OldEndPoint: ccorePoint(src, hi), NewEndPoint: ccorePoint(changed, hi)})
		b, err := p.ParseIncremental(changed, a)
		if err != nil || b == nil || !gts.CcoreTestFromCore(b) {
			t.Fatalf("setup: the large replacement was not served by the core: %v", err)
		}
		b.Edit(e2)
		// The buffers of the core parser that the request leases are part of the first
		// check's total. Which pooled parser it gets depends on the scheduler processor
		// (P) that the goroutine runs on: the one that parsed B, the one that parsed only
		// A (about 2 MB smaller), or a new one. An empty pool gives every scenario a new
		// parser, so the totals that the budgets below come from are the same each time.
		gts.CcoreTestEmptyPool(lang)
		p.SetMemoryBudgetBytes(budget)
		stop := gts.CcoreTestPollProbe(func(total int64, sample bool, converting bool) {
			totals = append(totals, total)
			convs = append(convs, converting)
			if len(totals) == 2 && releaseAt == 1 {
				runtime.ReadMemStats(&m1)
			}
			if len(totals) == 1 && releaseAt == 1 {
				runtime.ReadMemStats(&m0)
			}
			if len(totals) == releaseAt {
				// The request holds the store's lease: the release of A cannot be applied now. At
				// call 1 (the start of the request) it is queued ahead of the request's first drain,
				// which frees every record that only A holds. At call 2 (after that drain) it is
				// queued behind the parse and freed by the drain at the exit of the request.
				a.Release()
			}
		})
		gts.CcoreTestReset()
		c, err = p.ParseIncremental(final, b)
		stop()
		if err != nil || c == nil {
			t.Fatalf("reparse: %v", err)
		}
		declines, _ = gts.CcoreTestCounters()
		b.Release()
		pp := gts.NewParser(lang)
		pp.SetAdmissionCandidateRoute(false)
		fresh, _ = pp.Parse(final)
		return
	}
	// The first check is the start of the request (Begin); the second is the one after the drain.
	convs = nil
	totals, _, c0, f0 := scenario(1<<40, 1)
	if !gts.CcoreTestFromCore(c0) {
		t.Fatal("setup: the reparse under a large budget was not served by the core")
	}
	c0.Release()
	f0.Release()
	if len(totals) < 3 {
		t.Fatalf("only %d limit checks ran", len(totals))
	}
	first, afterDrain := totals[0], totals[1]
	if afterDrain-first < 200<<10 {
		t.Fatalf("the drain added %d bytes to the account (%d to %d); the reclamation is not in it", afterDrain-first, first, afterDrain)
	}
	realDrain := int64(m1.TotalAlloc - m0.TotalAlloc)
	t.Logf("drain: counted %d bytes, allocated %d bytes (%.1f%%)", afterDrain-first, realDrain, 100*float64(afterDrain-first)/float64(realDrain))
	if float64(afterDrain-first) < 0.90*float64(realDrain) || float64(afterDrain-first) > 1.05*float64(realDrain)+16384 {
		t.Fatalf("the drain was counted as %d bytes for %d bytes really allocated; want 0.90 x allocated <= counted <= 1.05 x allocated + 16384", afterDrain-first, realDrain)
	}
	budget := first + 64<<10 // above the start of the request, below what the drain's growth adds
	totals2, decl, c1, f1 := scenario(budget, 1)
	defer c1.Release()
	defer f1.Release()
	// The budget sits between the start and the drain only if the request starts where the measured one did.
	if len(totals2) == 0 || totals2[0] != first {
		t.Fatalf("limit checks %v with a budget of %d: the request started at a different total than the measured request (%d)", totals2, budget, first)
	}
	if len(decl) != 0 || c1.ParseStopReason() != gts.ParseStopMemoryBudget || !gts.CcoreTestFromCore(c1) {
		t.Fatalf("budget %d (the request starts at %d, the drain brings it to %d): declines %v, stop %q, core tree %t; want core-served memory_budget stop", budget, first, afterDrain, decl, c1.ParseStopReason(), gts.CcoreTestFromCore(c1))
	}
	// The request ends at the check after the drain: nothing else was reserved for it.
	if len(totals2) != 2 || totals2[1] <= budget {
		t.Fatalf("limit checks %v with a budget of %d; want the request to end at the check after the drain", totals2, budget)
	}
	if root := c1.RootNode(); root == nil || !root.IsError() || !root.HasError() || root.EndByte() != 0 {
		t.Fatalf("stopped reparse root = %v; want empty ERROR root", root)
	}
	t.Logf("the request starts at %d bytes; the drain takes it to %d; with a budget of %d it stops there", first, afterDrain, budget)

	// A release that comes in during the parse is freed by the drain at the exit of the request.
	// That drain is counted too, and the check after it runs before the tree is served.
	convs = nil
	totals3, _, c2, f2 := scenario(1<<40, 2)
	if !gts.CcoreTestFromCore(c2) {
		t.Fatal("setup: the reparse with a release during the parse was not served by the core")
	}
	c2.Release()
	f2.Release()
	last := -1
	for i, conv := range convs {
		if !conv {
			last = i
		}
	}
	if last < 2 {
		t.Fatalf("limit checks %v (conversion %v): no check ran at the exit of the parse", totals3, convs)
	}
	exitDrain := totals3[last] - totals3[last-1]
	if exitDrain < 200<<10 {
		t.Fatalf("the drain at the exit added %d bytes to the account (%d to %d); the cleanup is not in it", exitDrain, totals3[last-1], totals3[last])
	}
	budget2 := totals3[last-1] + 64<<10 // above everything the parse reserved, below what the exit drain adds
	totals4, decl2, c3, f3 := scenario(budget2, 2)
	defer c3.Release()
	defer f3.Release()
	if len(decl2) != 0 || c3.ParseStopReason() != gts.ParseStopMemoryBudget || !gts.CcoreTestFromCore(c3) {
		t.Fatalf("budget %d (the parse ends at %d, the exit drain brings it to %d): declines %v, stop %q, core tree %t; want core-served memory_budget stop", budget2, totals3[last-1], totals3[last], decl2, c3.ParseStopReason(), gts.CcoreTestFromCore(c3))
	}
	// The request ends at the check after the exit drain, not before it.
	if len(totals4) != last+1 || totals4[last] <= budget2 {
		t.Fatalf("limit checks %v with a budget of %d; want the request to end at check %d, the one after the exit drain (%v with no limit)", totals4, budget2, last+1, totals3)
	}
	if root := c3.RootNode(); root == nil || !root.IsError() || !root.HasError() || root.EndByte() != 0 {
		t.Fatalf("stopped exit-drain reparse root = %v; want empty ERROR root", root)
	}
	t.Logf("a release during the parse: the exit drain adds %d bytes; with a budget of %d the request stops after it (%d limit checks)", exitDrain, budget2, len(totals4))
}

// ---- Lazy public trees against the eager conversion ----
//
// The oracle parses with the views switch on and compares every node with the
// eager conversion of a copy of the same core tree, matched by path (the list
// of child indexes from the root). Parts: 1 scalars, 2 structure and fields,
// 4 identity, 5 access orders (the views are first made through position
// lookups and parent chains, through a cursor, or in reverse order).

type ccoreOraclePath struct {
	parent *ccoreOraclePath
	index  int
}

func (p *ccoreOraclePath) String() string {
	var parts []string
	for ; p != nil; p = p.parent {
		parts = append(parts, fmt.Sprint(p.index))
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return "/" + strings.Join(parts, "/")
}

type ccoreOracle struct {
	t      *testing.T
	lang   *gts.Language
	src    []byte
	name   string
	nodes  int
	checks int
	diffs  int
	shown  int
}

func (o *ccoreOracle) fail(p *ccoreOraclePath, format string, args ...any) {
	o.diffs++
	if o.shown < 8 {
		o.shown++
		o.t.Logf("ORACLEDIFF %s path=%s %s", o.name, p, fmt.Sprintf(format, args...))
	}
}

func (o *ccoreOracle) eq(p *ccoreOraclePath, what string, got, want any) {
	o.checks++
	if got != want {
		o.fail(p, "%s: view %v, eager %v", what, got, want)
	}
}

// triple names a node for comparison across trees.
func ccoreOracleTriple(n *gts.Node, lang *gts.Language) string {
	if n == nil {
		return "nil"
	}
	return fmt.Sprintf("%s@%d-%d", n.Type(lang), n.StartByte(), n.EndByte())
}

func (o *ccoreOracle) scalars(p *ccoreOraclePath, v, e *gts.Node) {
	o.eq(p, "Symbol", v.Symbol(), e.Symbol())
	o.eq(p, "Type", v.Type(o.lang), e.Type(o.lang))
	o.eq(p, "IsNamed", v.IsNamed(), e.IsNamed())
	o.eq(p, "IsExtra", v.IsExtra(), e.IsExtra())
	o.eq(p, "IsMissing", v.IsMissing(), e.IsMissing())
	o.eq(p, "IsError", v.IsError(), e.IsError())
	o.eq(p, "HasError", v.HasError(), e.HasError())
	o.eq(p, "HasErrorOrMissing", v.HasErrorOrMissing(), e.HasErrorOrMissing())
	o.eq(p, "HasChanges", v.HasChanges(), e.HasChanges())
	o.eq(p, "ParseState", v.ParseState(), e.ParseState())
	o.eq(p, "PreGotoState", v.PreGotoState(), e.PreGotoState())
	o.eq(p, "StartByte", v.StartByte(), e.StartByte())
	o.eq(p, "EndByte", v.EndByte(), e.EndByte())
	o.eq(p, "StartPoint", v.StartPoint(), e.StartPoint())
	o.eq(p, "EndPoint", v.EndPoint(), e.EndPoint())
	o.eq(p, "Range", v.Range(), e.Range())
	o.eq(p, "ChildCount", v.ChildCount(), e.ChildCount())
	o.eq(p, "NamedChildCount", v.NamedChildCount(), e.NamedChildCount())
	if v.EndByte() <= uint32(len(o.src)) {
		o.eq(p, "Text", v.Text(o.src), e.Text(o.src))
	}
}

// compare walks both trees with an explicit stack (the depth of a tree does not limit it).
func (o *ccoreOracle) compare(vroot, eroot *gts.Node) {
	type pair struct {
		v, e *gts.Node
		p    *ccoreOraclePath
	}
	o.eq(nil, "SExpr", vroot.SExpr(o.lang), eroot.SExpr(o.lang))
	stack := []pair{{vroot, eroot, nil}}
	nf := len(o.lang.FieldNames)
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		v, e, p := cur.v, cur.e, cur.p
		o.nodes++
		o.scalars(p, v, e)
		vk, ek := v.Children(), e.Children()
		o.eq(p, "len(Children)", len(vk), len(ek))
		if len(vk) != len(ek) {
			continue
		}
		wide := len(vk) > 512
		for i := range vk {
			if wide && i >= 32 && i+32 < len(vk) && i%211 != 0 {
				// A node with more than 512 children: the first 32, the last 32 and every 211th get the per-child checks.
				stack = append(stack, pair{vk[i], ek[i], &ccoreOraclePath{p, i}})
				continue
			}
			o.checks++
			if v.Child(i) != vk[i] {
				o.fail(p, "Child(%d) is not the same pointer twice", i)
			}
			if vk[i].Parent() != v {
				o.fail(p, "Parent of child %d is another node", i)
			}
			var wantNext, wantPrev *gts.Node
			if i+1 < len(vk) {
				wantNext = vk[i+1]
			}
			if i > 0 {
				wantPrev = vk[i-1]
			}
			if vk[i].NextSibling() != wantNext {
				o.fail(p, "NextSibling of child %d", i)
			}
			if vk[i].PrevSibling() != wantPrev {
				o.fail(p, "PrevSibling of child %d", i)
			}
			o.eq(p, fmt.Sprintf("FieldNameForChild(%d)", i), v.FieldNameForChild(i, o.lang), e.FieldNameForChild(i, o.lang))
			stack = append(stack, pair{vk[i], ek[i], &ccoreOraclePath{p, i}})
		}
		named := v.NamedChildCount()
		for j := 0; j < named; j++ {
			if wide && j >= 32 && j+32 < named {
				continue
			}
			vn, en := v.NamedChild(j), e.NamedChild(j)
			o.eq(p, fmt.Sprintf("NamedChild(%d)", j), ccoreOracleTriple(vn, o.lang), ccoreOracleTriple(en, o.lang))
			if vn != nil {
				found := false
				for _, k := range vk {
					if k == vn {
						found = true
						break
					}
				}
				o.checks++
				if !found && !wide {
					o.fail(p, "NamedChild(%d) is not one of the children", j)
				}
			}
		}
		if nf > 1 {
			// every field the children carry, and three others that rotate with the node
			seen := map[string]bool{}
			names := []string{}
			for i := range ek {
				if f := e.FieldNameForChild(i, o.lang); f != "" && !seen[f] {
					seen[f] = true
					names = append(names, f)
				}
			}
			for k := 0; k < 3; k++ {
				names = append(names, o.lang.FieldNames[1+(o.nodes+k)%(nf-1)])
			}
			for _, f := range names {
				if f == "" {
					continue
				}
				o.eq(p, "ChildByFieldName("+f+")", ccoreOracleTriple(v.ChildByFieldName(f, o.lang), o.lang), ccoreOracleTriple(e.ChildByFieldName(f, o.lang), o.lang))
			}
		}
	}
}

// ccoreOracleSamples returns the committed sample of each language that has one.
func ccoreOracleSamples(t *testing.T) map[string][]byte {
	raw, err := os.ReadFile(filepath.Join("internal", "benchfixtures", "real_corpus.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Entries []struct {
			Language      string `json:"language"`
			Role          string `json:"role"`
			CommittedPath string `json:"committed_path"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, e := range m.Entries {
		if e.Role != "sample" || e.CommittedPath == "" || out[e.Language] != nil {
			continue
		}
		src, err := os.ReadFile(filepath.Join("internal", "benchfixtures", e.CommittedPath))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Language] = src
	}
	return out
}

// cursors walks a view tree and the eager tree with two tree cursors in step and
// compares the node, its field id and its field name at every step (up to a cap).
func (o *ccoreOracle) cursors(vt, et *gts.Tree) {
	vc, ec := gts.NewTreeCursorFromTree(vt), gts.NewTreeCursorFromTree(et)
	for steps := 0; steps < 300000; steps++ {
		vn, en := vc.CurrentNode(), ec.CurrentNode()
		o.eq(nil, "cursor Symbol", vn.Symbol(), en.Symbol())
		o.eq(nil, "cursor StartByte", vn.StartByte(), en.StartByte())
		o.eq(nil, "cursor EndByte", vn.EndByte(), en.EndByte())
		o.eq(nil, "cursor CurrentFieldID", vc.CurrentFieldID(), ec.CurrentFieldID())
		o.eq(nil, "cursor CurrentFieldName", vc.CurrentFieldName(), ec.CurrentFieldName())
		if a, b := vc.GotoFirstChild(), ec.GotoFirstChild(); a != b {
			o.fail(nil, "GotoFirstChild: view %v, eager %v", a, b)
			return
		} else if a {
			continue
		}
		for {
			a, b := vc.GotoNextSibling(), ec.GotoNextSibling()
			if a != b {
				o.fail(nil, "GotoNextSibling: view %v, eager %v", a, b)
				return
			}
			if a {
				break
			}
			a, b = vc.GotoParent(), ec.GotoParent()
			if a != b {
				o.fail(nil, "GotoParent: view %v, eager %v", a, b)
				return
			}
			if !a {
				return
			}
		}
	}
}

// ccoreOraclePrime makes views of a tree in an order other than the descent of compare.
func ccoreOraclePrime(root *gts.Node, tree *gts.Tree, src []byte, lang *gts.Language, mode int) {
	switch mode {
	case 1: // leaf first: position lookups, then the parent chain to the root
		step := max(1, len(src)/97)
		for at := 0; at < len(src); at += step {
			for n := root.DescendantForByteRange(uint32(at), uint32(at+1)); n != nil; n = n.Parent() {
			}
		}
	case 2: // a cursor over the whole tree
		c := gts.NewTreeCursorFromTree(tree)
		for {
			c.CurrentNode()
			if c.GotoFirstChild() {
				continue
			}
			for !c.GotoNextSibling() {
				if !c.GotoParent() {
					return
				}
			}
		}
	case 4: // NamedChild first, through the one-past-the-end index, before any other descent
		var visit func(n *gts.Node, depth int)
		visit = func(n *gts.Node, depth int) {
			if depth > 2000 {
				return
			}
			count := n.NamedChildCount()
			for i := 0; i <= count; i++ {
				if c := n.NamedChild(i); c != nil && i < count {
					visit(c, depth+1)
				}
			}
		}
		visit(root, 0)
	case 5: // field lookup first
		var visit func(n *gts.Node, depth int)
		visit = func(n *gts.Node, depth int) {
			if depth > 2000 {
				return
			}
			for f := 1; f < len(lang.FieldNames); f++ {
				n.ChildByFieldName(lang.FieldNames[f], lang)
			}
			for i := 0; i < n.ChildCount() && i < 64; i++ {
				visit(n.Child(i), depth+1)
			}
		}
		visit(root, 0)
	case 3: // reverse order
		var visit func(n *gts.Node, depth int)
		visit = func(n *gts.Node, depth int) {
			if depth > 2000 {
				return
			}
			for i := n.ChildCount() - 1; i >= 0; i-- {
				visit(n.Child(i), depth+1)
			}
		}
		visit(root, 0)
	}
}

// ccoreSameConversions reports the conversion counters that changed between two readings.
func ccoreSameConversions(before, after map[string]int64) []string {
	var changed []string
	for k, v := range after {
		if k != "root_only_edits" && v != before[k] {
			changed = append(changed, fmt.Sprintf("%s %d->%d", k, before[k], v))
		}
	}
	return changed
}

// TestCcoreViewsOracle is oracle parts 1, 2, 4 and 5 over the committed sample of every language
// the route serves, in six access orders. CCORE_VIEWS_LANGS=a,b limits the languages; a named
// language that is missing or not served fails. A language the route declines is reported as
// not covered; the test fails if nothing at all was compared. Every read-only comparison must
// leave the tree backed by views and make no whole-tree conversion.
func TestCcoreViewsOracle(t *testing.T) {
	defer ccoreCertifyAll()()
	samples := ccoreOracleSamples(t)
	names := make([]string, 0, len(samples))
	for n := range samples {
		names = append(names, n)
	}
	sort.Strings(names)
	explicit := os.Getenv("CCORE_VIEWS_LANGS") != ""
	if explicit {
		names = strings.Split(os.Getenv("CCORE_VIEWS_LANGS"), ",")
	}
	var nodes, checks, diffs, served int
	var notCovered []string
	for _, name := range names {
		src := samples[name]
		entry := grammars.DetectLanguageByName(name)
		if src == nil || entry == nil || entry.Language() == nil {
			if explicit {
				t.Fatalf("%s: no sample or no grammar", name)
			}
			notCovered = append(notCovered, name+" (no sample)")
			continue
		}
		lang := entry.Language()
		langNodes := 0
		for mode := 0; mode <= 5; mode++ {
			restore := gts.CcoreTestViewsOn(true)
			tree, err := ccoreRouteParser(lang).Parse(src)
			restore()
			if err != nil || tree == nil {
				t.Fatalf("%s: parse: %v", name, err)
			}
			if _, ok := gts.CcoreTestViewHeaders(tree); !ok {
				tree.Release() // the route declined this language
				break
			}
			eager := gts.CcoreTestEager(tree)
			if eager == nil {
				tree.Release()
				t.Errorf("%s: no eager conversion", name)
				break
			}
			_, _, before := gts.CcoreTestViewCounters()
			o := &ccoreOracle{t: t, lang: lang, src: src, name: fmt.Sprintf("%s/order%d", name, mode)}
			if root := tree.RootNode(); root != nil {
				if mode == 2 {
					o.cursors(tree, eager)
				}
				ccoreOraclePrime(root, tree, src, lang, mode)
				o.compare(root, eager.RootNode())
			}
			_, _, after := gts.CcoreTestViewCounters()
			if ch := ccoreSameConversions(before, after); len(ch) != 0 {
				t.Errorf("%s order %d: read-only checks converted the tree: %v", name, mode, ch)
			}
			if _, ok := gts.CcoreTestViewHeaders(tree); !ok {
				t.Errorf("%s order %d: the tree is no longer backed by views after read-only checks", name, mode)
			}
			nodes += o.nodes
			checks += o.checks
			diffs += o.diffs
			langNodes += o.nodes
			if mode == 0 {
				cp := tree.Copy() // identity: a copy has other pointers and equal answers
				if cp.RootNode() == tree.RootNode() || cp.RootNode().SExpr(lang) != tree.RootNode().SExpr(lang) {
					t.Errorf("%s: Copy gives the same root or another tree", name)
				}
				cp.Release()
			}
			eager.Release()
			tree.Release()
		}
		if langNodes == 0 {
			if explicit {
				t.Fatalf("%s: named, but the route did not serve it or nothing was compared", name)
			}
			notCovered = append(notCovered, name)
			continue
		}
		served++
	}
	trees, made, conv := gts.CcoreTestViewCounters()
	fmt.Printf("VIEWSORACLE served=%d nodes=%d checks=%d differences=%d not_covered=%d %v view_trees=%d headers=%d conversions=%v\n", served, nodes, checks, diffs, len(notCovered), notCovered, trees, made, conv)
	if served == 0 || nodes == 0 || checks == 0 {
		t.Fatalf("nothing was checked: served %d, nodes %d, checks %d", served, nodes, checks)
	}
	if diffs != 0 {
		t.Errorf("%d differences between the views and the eager conversion", diffs)
	}
}

// Consumer oracle counters are deltas, so other tests do not affect the report.
type ccoreConsumerStats struct {
	languages, trees, steps, checks, captures, diffs int
	missing                                          []string
	treeBefore, viewBefore                           int64
	convBefore                                       map[string]int64
}

func newCcoreConsumerStats() *ccoreConsumerStats {
	a, b, c := gts.CcoreTestViewCounters()
	return &ccoreConsumerStats{treeBefore: a, viewBefore: b, convBefore: c}
}
func (s *ccoreConsumerStats) report(t *testing.T, arm string) {
	a, b, c := gts.CcoreTestViewCounters()
	for _, k := range []string{"tree_edit_with_views", "node_edit", "adopt", "offset_root", "test", "other"} {
		c[k] -= s.convBefore[k]
	}
	fmt.Printf("%s oracle languages=%d trees=%d steps=%d checks=%d captures=%d differences=%d view_trees=%d views_made=%d conversions=%v not_served=%v\n", arm, s.languages, s.trees, s.steps, s.checks, s.captures, s.diffs, a-s.treeBefore, b-s.viewBefore, c, s.missing)
	if s.languages == 0 || s.trees == 0 || s.checks == 0 {
		t.Errorf("%s oracle compared nothing", arm)
	}
	if s.diffs > 0 {
		t.Errorf("%s oracle found %d differences", arm, s.diffs)
	}
}
func (s *ccoreConsumerStats) compare(t *testing.T, where string, got, want any) {
	s.checks++
	if !reflect.DeepEqual(got, want) {
		s.diffs++
		if s.diffs <= 20 {
			t.Errorf("%s: view=%v eager=%v", where, got, want)
		}
	}
}
func ccoreConsumerNames(samples map[string][]byte) []string {
	names := make([]string, 0, len(samples))
	for n := range samples {
		names = append(names, n)
	}
	sort.Strings(names)
	if v := os.Getenv("CCORE_VIEWS_LANGS"); v != "" {
		names = strings.Split(v, ",")
	}
	return names
}
func ccoreConsumerTree(t *testing.T, lang *gts.Language, src []byte) (*gts.Tree, *gts.Tree) {
	t.Helper()
	restore := gts.CcoreTestViewsOn(true)
	tree, err := ccoreRouteParser(lang).Parse(src)
	restore()
	if err != nil || tree == nil {
		t.Errorf("parse: %v", err)
		return nil, nil
	}
	if _, ok := gts.CcoreTestViewHeaders(tree); !ok {
		tree.Release()
		return nil, nil
	}
	eager := gts.CcoreTestEager(tree)
	if eager == nil {
		t.Error("eager conversion failed")
		tree.Release()
		return nil, nil
	}
	return tree, eager
}

type ccoreCursorSnapshot struct {
	Type, Field, Text    string
	Symbol               gts.Symbol
	Start, End           uint32
	StartPoint, EndPoint gts.Point
	Named                bool
	FieldID              gts.FieldID
	Depth                int
}

func ccoreCursorState(c *gts.TreeCursor, lang *gts.Language) ccoreCursorSnapshot {
	n := c.CurrentNode()
	if n == nil {
		return ccoreCursorSnapshot{}
	}
	return ccoreCursorSnapshot{n.Type(lang), c.CurrentFieldName(), c.CurrentNodeText(), n.Symbol(), n.StartByte(), n.EndByte(), n.StartPoint(), n.EndPoint(), n.IsNamed(), c.CurrentFieldID(), c.Depth()}
}
func ccoreCursorWalk(t *testing.T, s *ccoreConsumerStats, name string, vt, et *gts.Tree, lang *gts.Language, reverse bool, positions []uint32, points []gts.Point) {
	v, e := gts.NewTreeCursorFromTree(vt), gts.NewTreeCursorFromTree(et)
	positionParents := 0
	move := func(label string, vf, ef func() bool) bool {
		a, b := vf(), ef()
		s.compare(t, name+" "+label, a, b)
		s.steps++
		s.compare(t, name+" "+label+" destination", ccoreCursorState(v, lang), ccoreCursorState(e, lang))
		return a && b
	}
	for {
		s.compare(t, name+" cursor", ccoreCursorState(v, lang), ccoreCursorState(e, lang))
		s.compare(t, name+" CurrentNodeType", v.CurrentNodeType(), e.CurrentNodeType())
		s.compare(t, name+" CurrentNodeIsNamed", v.CurrentNodeIsNamed(), e.CurrentNodeIsNamed())
		for _, op := range []struct {
			name string
			fn   func(*gts.TreeCursor) bool
		}{
			{"first named", (*gts.TreeCursor).GotoFirstNamedChild}, {"last named", (*gts.TreeCursor).GotoLastNamedChild},
			{"next named", (*gts.TreeCursor).GotoNextNamedSibling}, {"previous named", (*gts.TreeCursor).GotoPrevNamedSibling},
		} {
			vc, ec := v.Copy(), e.Copy()
			a, b := op.fn(vc), op.fn(ec)
			s.compare(t, name+" "+op.name, a, b)
			s.compare(t, name+" "+op.name+" destination", ccoreCursorState(vc, lang), ccoreCursorState(ec, lang))
		}
		// Test every field present on a child, as well as sentinel and absent IDs.
		ids := []gts.FieldID{0, e.CurrentFieldID()}
		probe := e.Copy()
		if probe.GotoFirstChild() {
			for {
				ids = append(ids, probe.CurrentFieldID())
				if !probe.GotoNextSibling() {
					break
				}
			}
		}
		if positionParents < 8 {
			positionParents++
			for i, pos := range positions {
				vc, ec := v.Copy(), e.Copy()
				a, b := vc.GotoFirstChildForByte(pos), ec.GotoFirstChildForByte(pos)
				s.compare(t, name+" byte index", a, b)
				s.compare(t, name+" byte destination", ccoreCursorState(vc, lang), ccoreCursorState(ec, lang))
				vc, ec = v.Copy(), e.Copy()
				a, b = vc.GotoFirstChildForPoint(points[i]), ec.GotoFirstChildForPoint(points[i])
				s.compare(t, name+" point index", a, b)
				s.compare(t, name+" point destination", ccoreCursorState(vc, lang), ccoreCursorState(ec, lang))
			}
		}
		if len(lang.FieldNames) > 1 {
			ids = append(ids, 1, gts.FieldID(len(lang.FieldNames)-1))
		}
		for _, id := range ids {
			vc, ec := v.Copy(), e.Copy()
			a, b := vc.GotoChildByFieldID(id), ec.GotoChildByFieldID(id)
			s.compare(t, name+" field ID", a, b)
			s.compare(t, name+" field ID destination", ccoreCursorState(vc, lang), ccoreCursorState(ec, lang))
			if int(id) < len(lang.FieldNames) {
				vc, ec = v.Copy(), e.Copy()
				a, b = vc.GotoChildByFieldName(lang.FieldNames[id]), ec.GotoChildByFieldName(lang.FieldNames[id])
				s.compare(t, name+" field name", a, b)
				s.compare(t, name+" field name destination", ccoreCursorState(vc, lang), ccoreCursorState(ec, lang))
			}
		}
		var child, sibling func(*gts.TreeCursor) bool
		if reverse {
			child = (*gts.TreeCursor).GotoLastChild
			sibling = (*gts.TreeCursor).GotoPrevSibling
		} else {
			child = (*gts.TreeCursor).GotoFirstChild
			sibling = (*gts.TreeCursor).GotoNextSibling
		}
		if move("child", func() bool { return child(v) }, func() bool { return child(e) }) {
			continue
		}
		for {
			if move("sibling", func() bool { return sibling(v) }, func() bool { return sibling(e) }) {
				break
			}
			if !move("parent", v.GotoParent, e.GotoParent) {
				goto done
			}
		}
	}
done:
	v.Reset(vt.RootNode())
	e.Reset(et.RootNode())
	s.compare(t, name+" Reset", ccoreCursorState(v, lang), ccoreCursorState(e, lang))
	for i, pos := range positions {
		v.ResetTree(vt)
		e.ResetTree(et)
		a, b := v.GotoFirstChildForByte(pos), e.GotoFirstChildForByte(pos)
		s.compare(t, name+" byte index", a, b)
		s.compare(t, name+" byte destination", ccoreCursorState(v, lang), ccoreCursorState(e, lang))
		v.ResetTree(vt)
		e.ResetTree(et)
		a, b = v.GotoFirstChildForPoint(points[i]), e.GotoFirstChildForPoint(points[i])
		s.compare(t, name+" point index", a, b)
		s.compare(t, name+" point destination", ccoreCursorState(v, lang), ccoreCursorState(e, lang))
	}
}

// Collect boundaries using the eager tree, leaving the view untouched.
func ccoreCursorPositions(root *gts.Node, src []byte) ([]uint32, []gts.Point) {
	const capPositions = 128
	pos := []uint32{0, uint32(len(src))}
	stack := []*gts.Node{root}
	for len(stack) > 0 && len(pos) < capPositions {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		pos = append(pos, n.StartByte(), n.EndByte())
		for i := n.ChildCount() - 1; i >= 0; i-- {
			stack = append(stack, n.Child(i))
		}
	}
	rng := rand.New(rand.NewSource(41))
	for i := 0; i < 32; i++ {
		pos = append(pos, uint32(rng.Intn(len(src)+1)))
	}
	points := make([]gts.Point, len(pos))
	for i, p := range pos {
		for _, b := range src[:min(int(p), len(src))] {
			if b == '\n' {
				points[i].Row++
				points[i].Column = 0
			} else {
				points[i].Column++
			}
		}
	}
	return pos, points
}
func TestCcoreViewsCursorOracle(t *testing.T) {
	defer ccoreCertifyAll()()
	s := newCcoreConsumerStats()
	defer s.report(t, "CURSOR")
	samples := ccoreOracleSamples(t)
	for _, name := range ccoreConsumerNames(samples) {
		entry := grammars.DetectLanguageByName(name)
		src := samples[name]
		if entry == nil || src == nil || entry.Language() == nil {
			s.missing = append(s.missing, name+" (sample or grammar)")
			continue
		}
		lang := entry.Language()
		served := false
		for mode := 0; mode < 2; mode++ {
			view, eager := ccoreConsumerTree(t, lang, src)
			if view == nil {
				break
			}
			served = true
			s.trees++
			pos, points := ccoreCursorPositions(eager.RootNode(), src)
			if mode == 1 {
				stack := []*gts.Node{view.RootNode()}
				for len(stack) > 0 {
					n := stack[len(stack)-1]
					stack = stack[:len(stack)-1]
					for _, c := range n.Children() {
						stack = append(stack, c)
					}
					_ = n.Type(lang)
				}
			}
			ccoreCursorWalk(t, s, fmt.Sprintf("%s/mode%d/forward", name, mode), view, eager, lang, false, pos, points)
			ccoreCursorWalk(t, s, fmt.Sprintf("%s/mode%d/reverse", name, mode), view, eager, lang, true, pos, points)
			view.Release()
			eager.Release()
		}
		if served {
			s.languages++
		} else {
			s.missing = append(s.missing, name+" (route declined)")
		}
	}
}

type ccoreQueryCapture struct {
	Name, Type string
	Start, End uint32
}
type ccoreQueryMatch struct {
	Pattern  int
	Captures []ccoreQueryCapture
}

func ccoreQueryRecords(matches []gts.QueryMatch, lang *gts.Language) ([]ccoreQueryMatch, int) {
	var out []ccoreQueryMatch
	count := 0
	for _, m := range matches {
		r := ccoreQueryMatch{Pattern: m.PatternIndex}
		for _, c := range m.Captures {
			r.Captures = append(r.Captures, ccoreQueryCapture{c.Name, c.Node.Type(lang), c.Node.StartByte(), c.Node.EndByte()})
			count++
		}
		out = append(out, r)
	}
	return out, count
}
func TestCcoreViewsQueryOracle(t *testing.T) {
	defer ccoreCertifyAll()()
	s := newCcoreConsumerStats()
	defer s.report(t, "QUERY")
	samples := ccoreOracleSamples(t)
	for _, name := range ccoreConsumerNames(samples) {
		entry := grammars.DetectLanguageByName(name)
		src := samples[name]
		if entry == nil || src == nil || entry.Language() == nil {
			s.missing = append(s.missing, name+" (sample or grammar)")
			continue
		}
		lang := entry.Language()
		view, eager := ccoreConsumerTree(t, lang, src)
		if view == nil {
			s.missing = append(s.missing, name+" (route declined)")
			continue
		}
		for _, field := range lang.FieldNames {
			if field == "" {
				continue
			}
			for _, pattern := range []string{fmt.Sprintf("(_ %s: (_) @c)", field), fmt.Sprintf("(_ !%s) @n", field)} {
				q, err := gts.NewQuery(pattern, lang)
				if err != nil {
					t.Errorf("%s %q: %v", name, pattern, err)
					continue
				}
				var records [4][]ccoreQueryMatch
				for i, tree := range []*gts.Tree{eager, view} {
					records[2*i], _ = ccoreQueryRecords(q.Execute(tree), lang)
					cursor := q.Exec(tree.RootNode(), lang, src)
					var matches []gts.QueryMatch
					for {
						m, ok := cursor.NextMatch()
						if !ok {
							break
						}
						matches = append(matches, m)
					}
					records[2*i+1], _ = ccoreQueryRecords(matches, lang)
				}
				for i := 1; i < len(records); i++ {
					s.compare(t, fmt.Sprintf("%s %s field mode %d", name, pattern, i), records[0], records[i])
				}
			}
		}
		queries := []struct{ name, source string }{{"highlights", entry.HighlightQuery}, {"tags", entry.TagsQuery}}
		used := false
		for _, item := range queries {
			if strings.TrimSpace(item.source) == "" {
				continue
			}
			q, err := gts.NewQuery(item.source, lang)
			if err != nil {
				t.Errorf("%s %s query compile: %v", name, item.name, err)
				continue
			}
			used = true
			for _, mode := range []string{"execute", "stream", "range"} {
				var vm, em []gts.QueryMatch
				if mode == "execute" {
					vm = q.Execute(view)
					em = q.Execute(eager)
				} else {
					vc, ec := q.Exec(view.RootNode(), lang, src), q.Exec(eager.RootNode(), lang, src)
					if mode == "range" {
						vc.SetByteRange(uint32(len(src)/3), uint32(2*len(src)/3))
						ec.SetByteRange(uint32(len(src)/3), uint32(2*len(src)/3))
					}
					for {
						m, ok := vc.NextMatch()
						if !ok {
							break
						}
						vm = append(vm, m)
					}
					for {
						m, ok := ec.NextMatch()
						if !ok {
							break
						}
						em = append(em, m)
					}
				}
				vr, vc := ccoreQueryRecords(vm, lang)
				er, ec := ccoreQueryRecords(em, lang)
				s.captures += max(vc, ec)
				s.compare(t, name+" "+item.name+" "+mode, vr, er)
			}
		}
		if used {
			s.languages++
			s.trees++
		} else {
			s.missing = append(s.missing, name+" (no compilable shipped query)")
		}
		view.Release()
		eager.Release()
	}
	if s.captures == 0 {
		t.Error("query oracle compared no captures")
	}
}

// TestCcoreMaterializedQueryRangeAndSubnodeParity verifies that materialized
// ccore trees (CcoreTestEager) walk their linked core CST for QueryCursor so
// ranged rootless patterns match lazy views and C (C/query.c:3985-3996),
// preserve existing *Node pointer identity, handle non-root Exec, stay in sync
// across Tree.Edit, and fall back cleanly after Node.Edit releases the core
// tree.
func TestCcoreMaterializedQueryRangeAndSubnodeParity(t *testing.T) {
	defer ccoreCertifyAll()()
	samples := ccoreOracleSamples(t)
	entry := grammars.DetectLanguageByName("nushell")
	src := samples["nushell"]
	if entry == nil || len(src) == 0 || entry.Language() == nil {
		t.Fatal("nushell sample or grammar unavailable")
	}
	lang := entry.Language()
	q, err := gts.NewQuery(entry.HighlightQuery, lang)
	if err != nil {
		t.Fatalf("compile nushell highlights: %v", err)
	}
	collect := func(root *gts.Node, start, end uint32, useRange bool) ([]gts.QueryMatch, []ccoreQueryMatch) {
		cur := q.Exec(root, lang, src)
		if useRange {
			cur.SetByteRange(start, end)
		}
		var matches []gts.QueryMatch
		for {
			m, ok := cur.NextMatch()
			if !ok {
				break
			}
			matches = append(matches, m)
		}
		recs, _ := ccoreQueryRecords(matches, lang)
		return matches, recs
	}
	hasAncestor := func(n, anc *gts.Node) bool {
		for cur := n; cur != nil; cur = cur.Parent() {
			if cur == anc {
				return true
			}
		}
		return false
	}

	t.Run("range_and_pointer_identity", func(t *testing.T) {
		view, eager := ccoreConsumerTree(t, lang, src)
		if view == nil {
			t.Fatal("nushell route declined")
		}
		defer view.Release()
		defer eager.Release()

		start, end := uint32(len(src)/3), uint32(2*len(src)/3)
		_, vr := collect(view.RootNode(), start, end, true)
		em, er := collect(eager.RootNode(), start, end, true)
		if !reflect.DeepEqual(vr, er) {
			t.Fatalf("ranged rootless query mismatch: view=%d matches eager=%d matches", len(vr), len(er))
		}
		if len(em) == 0 {
			t.Fatal("expected non-empty ranged matches")
		}
		for _, m := range em {
			for _, cap := range m.Captures {
				if cap.Node == nil || !hasAncestor(cap.Node, eager.RootNode()) {
					t.Fatalf("captured node %v does not belong to eager root", cap.Node)
				}
			}
		}
	})

	t.Run("subnode_exec", func(t *testing.T) {
		view, eager := ccoreConsumerTree(t, lang, src)
		if view == nil {
			t.Fatal("nushell route declined")
		}
		defer view.Release()
		defer eager.Release()

		var vSub, eSub *gts.Node
		for i := 0; i < eager.RootNode().ChildCount(); i++ {
			c := eager.RootNode().Child(i)
			if c.ChildCount() > 0 && c.EndByte()-c.StartByte() > 100 {
				vSub = view.RootNode().Child(i)
				eSub = c
				break
			}
		}
		if vSub == nil || eSub == nil {
			t.Fatal("no suitable subnode found")
		}
		mid := eSub.StartByte() + (eSub.EndByte()-eSub.StartByte())/2
		_, vr := collect(vSub, eSub.StartByte(), mid, true)
		em, er := collect(eSub, eSub.StartByte(), mid, true)
		if !reflect.DeepEqual(vr, er) {
			t.Fatalf("subnode ranged query mismatch: view=%d eager=%d", len(vr), len(er))
		}
		if len(em) == 0 {
			t.Fatal("expected non-empty subnode matches")
		}
		for _, m := range em {
			for _, cap := range m.Captures {
				if cap.Node == nil || !hasAncestor(cap.Node, eSub) {
					t.Fatalf("subnode captured node %v does not descend from %v", cap.Node, eSub)
				}
			}
		}
	})

	t.Run("tree_edit_and_node_edit", func(t *testing.T) {
		view, eager := ccoreConsumerTree(t, lang, src)
		if view == nil {
			t.Fatal("nushell route declined")
		}
		defer view.Release()
		defer eager.Release()

		edit := gts.InputEdit{
			StartByte:   0,
			OldEndByte:  0,
			NewEndByte:  10,
			StartPoint:  gts.Point{Row: 0, Column: 0},
			OldEndPoint: gts.Point{Row: 0, Column: 0},
			NewEndPoint: gts.Point{Row: 0, Column: 10},
		}
		view.Edit(edit)
		eager.Edit(edit)
		start, end := uint32(len(src)/3)+10, uint32(2*len(src)/3)+10
		_, vr := collect(view.RootNode(), start, end, true)
		_, er := collect(eager.RootNode(), start, end, true)
		if !reflect.DeepEqual(vr, er) {
			t.Fatalf("post-Tree.Edit ranged query mismatch: view=%d eager=%d", len(vr), len(er))
		}

		// Node.Edit mutates materialized nodes without editing the core tree, so
		// it must drop the core link and fall back to the edited *Node spans.
		view2, eager2 := ccoreConsumerTree(t, lang, src)
		if view2 == nil {
			t.Fatal("nushell route declined")
		}
		defer view2.Release()
		defer eager2.Release()

		first := eager2.RootNode().Child(0)
		oldStart, oldEnd := first.StartByte(), first.EndByte()
		shift := uint32(10000)
		nodeEdit := gts.InputEdit{
			StartByte:   0,
			OldEndByte:  0,
			NewEndByte:  shift,
			StartPoint:  gts.Point{Row: 0, Column: 0},
			OldEndPoint: gts.Point{Row: 0, Column: 0},
			NewEndPoint: gts.Point{Row: 0, Column: shift},
		}
		eager2.RootNode().Edit(nodeEdit)
		if gotStart := eager2.RootNode().Child(0).StartByte(); gotStart != oldStart+shift {
			t.Fatalf("Node.Edit did not shift child start: got %d want %d", gotStart, oldStart+shift)
		}
		// Querying the pre-edit range [oldStart, oldEnd) must return 0 matches,
		// while querying the shifted range must find the shifted child's captures.
		_, preRecs := collect(eager2.RootNode(), oldStart, oldEnd, true)
		if len(preRecs) != 0 {
			t.Fatalf("post-Node.Edit query on pre-edit range [%d,%d) returned %d stale matches", oldStart, oldEnd, len(preRecs))
		}
		_, postRecs := collect(eager2.RootNode(), oldStart+shift, oldEnd+shift, true)
		if len(postRecs) == 0 {
			t.Fatalf("post-Node.Edit query on shifted range [%d,%d) returned 0 matches", oldStart+shift, oldEnd+shift)
		}
	})
}

// TestCcoreViewsEditSessions checks that Tree.Edit on a tree
// with only the root view leaves a root equal to the eager conversion of the edited core
// tree, converts nothing, and the reparse equals a fresh parse and passes the oracle.
func TestCcoreViewsEditSessions(t *testing.T) {
	defer ccoreCertifyAll()()
	samples := ccoreOracleSamples(t)
	names := []string{"json", "typescript", "tsx", "python", "go"}
	if only := os.Getenv("CCORE_VIEWS_LANGS"); only != "" {
		names = strings.Split(only, ",")
	}
	served := 0
	for _, name := range names {
		src := samples[name]
		entry := grammars.DetectLanguageByName(name)
		if src == nil || entry == nil || entry.Language() == nil {
			if os.Getenv("CCORE_VIEWS_LANGS") != "" {
				t.Fatalf("%s unavailable", name)
			}
			t.Logf("%s unavailable", name)
			continue
		}
		lang := entry.Language()
		restore := gts.CcoreTestViewsOn(true)
		p := ccoreRouteParser(lang)
		tree, err := p.Parse(src)
		if err != nil || tree == nil {
			restore()
			t.Fatalf("%s: parse: %v", name, err)
		}
		if _, ok := gts.CcoreTestViewHeaders(tree); !ok {
			restore()
			tree.Release()
			if os.Getenv("CCORE_VIEWS_LANGS") != "" {
				t.Fatalf("%s: the route declined it", name)
			}
			t.Logf("%s: the route declined it", name)
			continue
		}
		served++
		_, _, before := gts.CcoreTestViewCounters()
		o := &ccoreOracle{t: t, lang: lang, name: name + "/session"}
		fresh, steps := 0, 0
		for i, step := range benchfixtures.EditingSession(src) {
			steps++
			tree.Edit(step.Edit)
			if made, ok := gts.CcoreTestViewHeaders(tree); !ok || made != 1 {
				t.Fatalf("%s step %d: after Tree.Edit the tree has %d headers (view tree %t), want the root only", name, i+1, made, ok)
			}
			eager := gts.CcoreTestEager(tree)
			if eager == nil {
				t.Fatalf("%s step %d: no eager conversion", name, i+1)
			}
			o.src = step.Source
			o.scalars(nil, tree.RootNode(), eager.RootNode())
			eager.Release()
			next, err := p.ParseIncremental(step.Source, tree)
			if err != nil || next == nil {
				t.Fatalf("%s step %d: reparse: %v", name, i+1, err)
			}
			tree.Release()
			tree = next
			freshTree, err := ccoreRouteParser(lang).Parse(step.Source)
			if err != nil || freshTree == nil {
				t.Fatalf("%s step %d: fresh parse: %v", name, i+1, err)
			}
			cpTree := tree.Copy() // read the whole tree through a copy: reading `tree` would make views below its root
			sexpr := cpTree.RootNode().SExpr(lang)
			cpTree.Release()
			if sexpr != freshTree.RootNode().SExpr(lang) || tree.RootNode().Range() != freshTree.RootNode().Range() {
				fresh++
				t.Errorf("%s step %d: the reparse differs from a fresh parse", name, i+1)
			}
			freshTree.Release()
			if i%12 == 0 { // the full oracle on a copy of the reparsed tree (the copy has its own views)
				cp := tree.Copy()
				eager := gts.CcoreTestEager(tree)
				o.compare(cp.RootNode(), eager.RootNode())
				eager.Release()
				cp.Release()
			}
		}
		_, _, after := gts.CcoreTestViewCounters()
		tree.Release()
		restore()
		if after["tree_edit_with_views"] != before["tree_edit_with_views"] {
			t.Errorf("%s: %d edits converted the tree although no view existed below the root", name, after["tree_edit_with_views"]-before["tree_edit_with_views"])
		}
		if steps == 0 || o.checks == 0 {
			t.Fatalf("%s: no edit-session comparisons", name)
		}
		if got := after["root_only_edits"] - before["root_only_edits"]; got != int64(steps) {
			t.Errorf("%s: %d root-only edits for %d steps", name, got, steps)
		}
		fmt.Printf("VIEWSSESSION lang=%s steps=%d differences=%d reparse_differs=%d root_only_edits=%d\n", name, steps, o.diffs, fresh, after["root_only_edits"]-before["root_only_edits"])
		if o.diffs != 0 {
			t.Errorf("%s: %d differences", name, o.diffs)
		}
	}
	if served == 0 {
		t.Fatal("no edit sessions were compared")
	}
}

// TestCcoreViewsEditKeepsHeldNodes: a node a caller holds stays correct after Tree.Edit. With a
// view below the root, Tree.Edit refreshes the headers that exist from the edited core tree (a
// sparse edit): it converts nothing and makes no header.
func TestCcoreViewsEditKeepsHeldNodes(t *testing.T) {
	defer ccoreCertifyAll()()
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(60)
	restore := gts.CcoreTestViewsOn(true)
	defer restore()
	tree, err := ccoreRouteParser(lang).Parse(src)
	if err != nil || tree == nil {
		t.Fatal(err)
	}
	defer tree.Release()
	held := tree.RootNode().Child(0)          // the array
	last := held.Child(held.ChildCount() - 1) // its closing bracket
	startBefore, endBefore := last.StartByte(), last.EndByte()
	_, _, before := gts.CcoreTestViewCounters()
	madeBefore, _ := gts.CcoreTestViewHeaders(tree)
	out, edit := ccoreInsert(src, 3, ' ')
	tree.Edit(edit)
	_, _, after := gts.CcoreTestViewCounters()
	if after["tree_edit_with_views"] != before["tree_edit_with_views"] || after["sparse_edits"] != before["sparse_edits"]+1 {
		t.Fatalf("conversions by reason: before %v, after %v; want one sparse edit and no conversion", before, after)
	}
	if made, isView := gts.CcoreTestViewHeaders(tree); !isView || made != madeBefore {
		t.Fatalf("after the edit: view tree %t with %d headers, want a view tree with %d", isView, made, madeBefore)
	}
	if held != tree.RootNode().Child(0) {
		t.Errorf("the node held before the edit is not the first child after it")
	}
	if last.StartByte() != startBefore+1 || last.EndByte() != endBefore+1 {
		t.Errorf("a held node did not move with the edit: %d-%d, was %d-%d", last.StartByte(), last.EndByte(), startBefore, endBefore)
	}
	next, err := ccoreRouteParser(lang).ParseIncremental(out, tree)
	if err != nil || next == nil {
		t.Fatal(err)
	}
	defer next.Release()
	fresh, _ := ccoreRouteParser(lang).Parse(out)
	defer fresh.Release()
	if next.RootNode().SExpr(lang) != fresh.RootNode().SExpr(lang) {
		t.Error("the reparse differs from a fresh parse")
	}
}

func TestCcoreViewsEditChangeFlagsMatchPinnedC(t *testing.T) {
	defer ccoreCertifyAll()()
	defer gts.CcoreTestViewsOn(true)()
	lang := ccoreRouteLang(t, "json")

	cases := []struct {
		name          string
		source        string
		edit          gts.InputEdit
		numberIndex   int
		numberChanged bool
	}{
		{name: "empty edit at start", source: "[1]"},
		{
			name: "whitespace replacement before number", source: "[1, 2]",
			edit: gts.InputEdit{
				StartByte: 3, OldEndByte: 4, NewEndByte: 4,
				StartPoint: gts.Point{Column: 3}, OldEndPoint: gts.Point{Column: 4}, NewEndPoint: gts.Point{Column: 4},
			},
			numberIndex: 1, numberChanged: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tree, err := ccoreRouteParser(lang).Parse([]byte(c.source))
			if err != nil || tree == nil || !gts.CcoreTestFromCore(tree) {
				t.Fatalf("core parse: %v", err)
			}
			defer tree.Release()
			root := tree.RootNode()
			array := root.Child(0)
			number := array.NamedChild(c.numberIndex)
			if root.HasChanges() || array.HasChanges() || number.HasChanges() {
				t.Fatal("fresh nodes are marked changed")
			}
			numberRange := number.Range()

			tree.Edit(c.edit)

			if !root.HasChanges() || !array.HasChanges() || number.HasChanges() != c.numberChanged {
				t.Fatalf("changed flags for root, array and number are %t, %t, %t; want true, true, %t",
					root.HasChanges(), array.HasChanges(), number.HasChanges(), c.numberChanged)
			}
			if number.Range() != numberRange || root.Child(0).NamedChild(c.numberIndex) != number {
				t.Fatal("expected the same held number and range after the edit")
			}
		})
	}
}

func TestCcoreViewsShortcut(t *testing.T) {
	defer ccoreCertifyIncr()()
	defer gts.CcoreTestViewsOn(true)()
	lang := ccoreRouteLang(t, "json")
	p := ccoreRouteParser(lang)
	src := []byte(`[123,456]`)
	tree, err := p.Parse(src)
	if err != nil || tree == nil {
		t.Fatalf("parse: %v", err)
	}
	defer func() { tree.Release() }()
	shortcutReparses := func() int64 { _, _, c := gts.CcoreTestViewCounters(); return c["shortcut_reparses"] }
	before := shortcutReparses()
	for i := 0; i < 8; i++ {
		old := tree
		held := old.RootNode().Child(0)
		beforeHeld := held.Range()
		beforeDigest := ccoreWalkDigest(old, lang)
		nextSrc, edit := ccoreReplace(src, 2, byte('2'+(i+1)%7))
		old.Edit(edit)
		oldDigest := ccoreWalkDigest(old, lang)
		if oldDigest != beforeDigest {
			t.Fatal("same-length edit changed old visible tree")
		}
		next, err := p.ParseIncremental(nextSrc, old)
		if err != nil || next == nil {
			t.Fatalf("step %d: %v", i, err)
		}
		if shortcutReparses() != before+int64(i)+1 {
			t.Fatalf("step %d did not use shortcut", i)
		}
		fresh, err := ccoreRouteParser(lang).Parse(nextSrc)
		if err != nil || fresh == nil {
			t.Fatalf("fresh: %v", err)
		}
		if ccoreWalkDigest(next, lang) != ccoreWalkDigest(fresh, lang) {
			t.Fatalf("step %d differs from fresh", i)
		}
		if ccoreWalkDigest(old, lang) != oldDigest || held.Range() != beforeHeld {
			t.Fatalf("step %d changed old tree or held node", i)
		}
		seen := map[*gts.Node]bool{}
		var collect func(*gts.Node)
		collect = func(n *gts.Node) {
			seen[n] = true
			for j := 0; j < n.ChildCount(); j++ {
				collect(n.Child(j))
			}
		}
		collect(old.RootNode())
		var check func(*gts.Node)
		check = func(n *gts.Node) {
			if seen[n] {
				t.Fatal("new tree shares a node with old tree")
			}
			for j := 0; j < n.ChildCount(); j++ {
				check(n.Child(j))
			}
		}
		check(next.RootNode())
		fresh.Release()
		old.Release()
		tree, src = next, nextSrc
	}
	restore := gts.CcoreTestViewsOn(true, true)
	defer restore()
	nextSrc, edit := ccoreReplace(src, 2, '9')
	tree.Edit(edit)
	count := shortcutReparses()
	_, normalBefore := gts.CcoreTestIncr()
	next, err := p.ParseIncremental(nextSrc, tree)
	if err != nil || next == nil {
		t.Fatalf("shortcut off: %v", err)
	}
	defer next.Release()
	if shortcutReparses() != count {
		t.Fatal("shortcut ran while disabled")
	}
	if _, normalAfter := gts.CcoreTestIncr(); normalAfter != normalBefore+1 {
		t.Fatal("disabled shortcut did not run the normal incremental route")
	}
	fresh, err := ccoreRouteParser(lang).Parse(nextSrc)
	if err != nil || fresh == nil {
		t.Fatalf("fresh with shortcut off: %v", err)
	}
	defer fresh.Release()
	if ccoreWalkDigest(next, lang) != ccoreWalkDigest(fresh, lang) {
		t.Fatal("normal incremental result differs from fresh")
	}
}

// TestCcoreViewsDeepTree checks that 30,000 nested brackets parse, walk and convert with views on
// (the eager conversion declines a tree deeper than gts.CcoreTestMaxDepth).
func TestCcoreViewsDeepTree(t *testing.T) {
	defer ccoreCertifyAll()()
	lang := ccoreRouteLang(t, "json")
	const depth = 30000
	src := []byte(strings.Repeat("[", depth) + "1" + strings.Repeat("]", depth) + "\n")
	defer gts.CcoreTestViewsOn(true)()
	gts.CcoreTestReset()
	tree, ok := gts.CcoreTestFullParse(ccoreRouteParser(lang), src)
	if !ok || tree == nil {
		decl, _ := gts.CcoreTestCounters()
		t.Fatalf("a %d-deep tree was declined: %v", depth, decl)
	}
	defer tree.Release()
	walk := func() int {
		n, levels := tree.RootNode(), 0
		for n != nil {
			levels++
			var next *gts.Node
			for i := 0; i < n.ChildCount(); i++ {
				if c := n.Child(i); c.ChildCount() > 0 {
					next = c
					break
				}
			}
			n = next
		}
		return levels
	}
	levels := walk()
	if levels < depth {
		t.Fatalf("walked %d levels, want at least %d", levels, depth)
	}
	if !gts.CcoreTestMaterialize(tree) {
		t.Fatal("not a view tree")
	}
	if again := walk(); again != levels {
		t.Errorf("after the conversion the walk has %d levels, was %d", again, levels)
	}
	cp := tree.Copy()
	cp.Release()
}

// TestCcoreViewsRootEditWalksNothing: Tree.Edit on a routed tree with only the root view neither
// walks the tree nor synchronises the flags of its nodes (the control: an eager tree does).
// TestCcoreViewsOtherEntryPoints: Node.Edit on a view, adoption of a view into a hand-built
// tree, and a root with an offset each convert the view tree in place (counted by reason)
// and then answer as the eager tree answers.
func TestCcoreViewsOtherEntryPoints(t *testing.T) {
	defer ccoreCertifyAll()()
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(40)
	parse := func() (*gts.Tree, *gts.Tree) {
		restore := gts.CcoreTestViewsOn(true)
		tree, err := ccoreRouteParser(lang).Parse(src)
		restore()
		if err != nil || tree == nil {
			t.Fatal(err)
		}
		eager := gts.CcoreTestEager(tree)
		if eager == nil {
			t.Fatal("no eager conversion")
		}
		return tree, eager
	}
	count := func(reason string) int64 { _, _, c := gts.CcoreTestViewCounters(); return c[reason] }
	t.Run("Node.Edit", func(t *testing.T) {
		tree, eager := parse()
		defer tree.Release()
		defer eager.Release()
		before := count("node_edit")
		_, edit := ccoreInsert(src, 3, ' ')
		tree.RootNode().Child(0).Edit(edit)
		eager.RootNode().Child(0).Edit(edit)
		if count("node_edit") != before+1 {
			t.Fatalf("conversions by reason: node_edit %d, want %d", count("node_edit"), before+1)
		}
		o := &ccoreOracle{t: t, lang: lang, src: src, name: "node-edit"}
		o.compare(tree.RootNode().Child(0), eager.RootNode().Child(0))
		if o.diffs != 0 {
			t.Errorf("%d differences after Node.Edit", o.diffs)
		}
	})
	t.Run("adoption", func(t *testing.T) {
		tree, eager := parse()
		defer tree.Release()
		defer eager.Release()
		before := count("adopt")
		arr := tree.RootNode().Child(0)
		kids := []*gts.Node{arr.Child(0), arr.Child(1)}
		parent := gts.NewParentNode(arr.Symbol(), true, kids, nil, 0)
		if count("adopt") != before+1 {
			t.Fatalf("conversions by reason: adopt %d, want %d", count("adopt"), before+1)
		}
		if kids[0].Parent() != parent || kids[1].Parent() != parent {
			t.Errorf("the adopted children do not report the new parent")
		}
	})
	t.Run("offset root", func(t *testing.T) {
		tree, eager := parse()
		defer tree.Release()
		defer eager.Release()
		off := gts.Point{Row: 3, Column: 2}
		before := count("offset_root")
		v, e := tree.RootNodeWithOffset(5, off), eager.RootNodeWithOffset(5, off)
		if count("offset_root") != before+1 {
			t.Fatalf("offset conversion count %d, want %d", count("offset_root"), before+1)
		}
		if _, ok := gts.CcoreTestViewHeaders(tree); !ok {
			t.Fatal("offset converted the original view tree")
		}
		o := &ccoreOracle{t: t, lang: lang, src: src, name: "offset-root"}
		if v.StartByte() != e.StartByte() || v.EndByte() != e.EndByte() || v.StartPoint() != e.StartPoint() || v.SExpr(lang) != e.SExpr(lang) {
			t.Errorf("root with offset: view %d-%d %v, eager %d-%d %v", v.StartByte(), v.EndByte(), v.StartPoint(), e.StartByte(), e.EndByte(), e.StartPoint())
		}
		_ = o
		if tree.RootNode().StartByte() != eager.RootNode().StartByte() {
			t.Errorf("the offset moved the original root")
		}
	})
}

// TestCcoreViewsNamedChildFirstOnHurl: NamedChild is the first descent into a tree whose sample
// has an anonymous visible node that holds named children. The public tree selects the named
// nodes among the visible children in sequence: one past the count is nil, and every node found
// is a child of the node it was asked from, with that node as its parent.
func TestCcoreViewsNamedChildFirstOnHurl(t *testing.T) {
	defer ccoreCertifyAll()()
	lang := ccoreRouteLang(t, "hurl")
	src := ccoreOracleSamples(t)["hurl"]
	if src == nil {
		t.Skip("no hurl sample")
	}
	restore := gts.CcoreTestViewsOn(true)
	tree, err := ccoreRouteParser(lang).Parse(src)
	restore()
	if err != nil || tree == nil {
		t.Fatal(err)
	}
	defer tree.Release()
	if _, ok := gts.CcoreTestViewHeaders(tree); !ok {
		t.Fatal("not a view tree")
	}
	eager := gts.CcoreTestEager(tree)
	defer eager.Release()
	type pair struct{ v, e *gts.Node }
	stack := []pair{{tree.RootNode(), eager.RootNode()}}
	pastEnd, checked := 0, 0
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		count := cur.v.NamedChildCount()
		for i := 0; i <= count; i++ {
			vn, en := cur.v.NamedChild(i), cur.e.NamedChild(i)
			checked++
			if ccoreOracleTriple(vn, lang) != ccoreOracleTriple(en, lang) {
				t.Fatalf("NamedChild(%d) of %s: view %s, eager %s", i, ccoreOracleTriple(cur.v, lang), ccoreOracleTriple(vn, lang), ccoreOracleTriple(en, lang))
			}
			if i == count {
				pastEnd++
			}
			if vn == nil {
				continue
			}
			if vn.Parent() != cur.v {
				t.Fatalf("NamedChild(%d) of %s has another parent", i, ccoreOracleTriple(cur.v, lang))
			}
			stack = append(stack, pair{vn, en})
		}
	}
	// after the named walk, an ordinary descent gives the same pointers with the same parents
	for _, k := range tree.RootNode().Children() {
		if k.Parent() != tree.RootNode() {
			t.Fatal("a child made by the named walk reports another parent")
		}
	}
	t.Logf("hurl: %d NamedChild calls, %d of them one past the count", checked, pastEnd)
}

// A cancellation flag set before a short parse, and a tiny memory budget, stop a routed parse
// with views on as they do with the eager conversion: the last poll runs before the tree is
// published, with the view arena charged.
func TestCcoreViewsShortParseHonoursCancellationAndBudget(t *testing.T) {
	defer ccoreCertifyAll()()
	lang := ccoreRouteLang(t, "json")
	for _, views := range []bool{false, true} {
		restore := gts.CcoreTestViewsOn(views)
		for _, c := range []struct {
			name string
			stop gts.ParseStopReason
		}{{"cancelled", gts.ParseStopCancelled}, {"budget", gts.ParseStopMemoryBudget}} {
			p := ccoreRouteParser(lang)
			if c.name == "cancelled" {
				flag := uint32(1)
				p.SetCancellationFlag(&flag)
			} else {
				p.SetMemoryBudgetBytes(1)
			}
			gts.CcoreTestReset()
			tree, _ := p.Parse([]byte("1"))
			decl, served := gts.CcoreTestCounters()
			if served != 1 || len(decl) != 0 || tree == nil || tree.ParseStopReason() != c.stop || !gts.CcoreTestFromCore(tree) {
				t.Errorf("views %t, %s: core served %d, declines %v, tree %v (want core-served %q)", views, c.name, served, decl, tree, c.stop)
			}
			if tree != nil {
				if root := tree.RootNode(); root == nil || !root.IsError() || !root.HasError() || root.EndByte() != 0 {
					t.Errorf("views %t, %s: want empty ERROR root", views, c.name)
				}
				tree.Release()
			}
		}
		restore()
	}
}

// TestCcoreViewsConcurrentFirstTouch: readers start together on a view tree that nobody has read,
// and make the same nodes by different routes (Child, NamedChild, field lookup, a position lookup
// then Parent, siblings, a cursor, Copy). Every path gives one pointer in all goroutines, with the
// right parent, and the values equal the eager conversion. Run it under the race detector.
func TestCcoreViewsConcurrentFirstTouch(t *testing.T) {
	defer ccoreCertifyAll()()
	samples := ccoreOracleSamples(t)
	for _, name := range []string{"json", "python"} {
		src := samples[name]
		entry := grammars.DetectLanguageByName(name)
		if src == nil || entry == nil || entry.Language() == nil {
			t.Fatalf("%s: no sample or grammar", name)
		}
		lang := entry.Language()
		restore := gts.CcoreTestViewsOn(true)
		tree, err := ccoreRouteParser(lang).Parse(src)
		restore()
		if err != nil || tree == nil {
			t.Fatal(err)
		}
		if made, ok := gts.CcoreTestViewHeaders(tree); !ok || made != 1 {
			t.Fatalf("%s: setup: %d headers, view tree %t; want an untouched view tree", name, made, ok)
		}
		eager := gts.CcoreTestEager(tree)
		const readers = 8
		seen := make([]map[string]*gts.Node, readers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for g := 0; g < readers; g++ {
			seen[g] = map[string]*gts.Node{}
			wg.Add(1)
			go func(g int) {
				defer wg.Done()
				<-start
				var visit func(n *gts.Node, path string, depth int)
				visit = func(n *gts.Node, path string, depth int) {
					seen[g][path] = n
					if depth >= 6 {
						return
					}
					count := n.ChildCount()
					idxs := make([]int, count)
					for i := range idxs {
						idxs[i] = i
					}
					switch g % 4 { // the first touch differs between goroutines
					case 1:
						for i, j := 0, len(idxs)-1; i < j; i, j = i+1, j-1 {
							idxs[i], idxs[j] = idxs[j], idxs[i]
						}
					case 2:
						for f := 1; f < len(lang.FieldNames); f++ {
							n.ChildByFieldName(lang.FieldNames[f], lang)
						}
						for j := 0; j <= n.NamedChildCount(); j++ {
							n.NamedChild(j)
						}
					case 3:
						for j := n.NamedChildCount(); j >= 0; j-- {
							n.NamedChild(j)
						}
					}
					for _, i := range idxs {
						if i >= 24 {
							continue
						}
						c := n.Child(i)
						if c == nil {
							continue
						}
						if g%2 == 0 {
							_ = c.NextSibling()
							_ = c.PrevSibling()
						}
						visit(c, fmt.Sprintf("%s/%d", path, i), depth+1)
					}
				}
				switch g {
				case 6: // a position lookup, then the parent chain
					for at := 0; at < len(src); at += max(1, len(src)/40) {
						for n := tree.RootNode().DescendantForByteRange(uint32(at), uint32(at+1)); n != nil; n = n.Parent() {
						}
					}
				case 7: // a copy has its own headers
					cp := tree.Copy()
					_ = cp.RootNode().SExpr(lang)
					cp.Release()
				}
				c := gts.NewTreeCursorFromTree(tree)
				if g%3 == 0 {
					for steps := 0; steps < 2000; steps++ {
						c.CurrentNode()
						if !c.GotoFirstChild() && !c.GotoNextSibling() {
							if !c.GotoParent() {
								break
							}
						}
					}
				}
				visit(tree.RootNode(), "", 0)
			}(g)
		}
		close(start)
		wg.Wait()
		// one pointer per path in every goroutine, the right parent, the values of the eager tree
		var check func(v, e *gts.Node, path string, depth int)
		check = func(v, e *gts.Node, path string, depth int) {
			for g := 0; g < readers; g++ {
				if got, ok := seen[g][path]; !ok || got != v {
					t.Fatalf("%s %q: goroutine %d missed the path or holds another pointer", name, path, g)
				}
			}
			if ccoreOracleTriple(v, lang) != ccoreOracleTriple(e, lang) {
				t.Fatalf("%s %q: view %s, eager %s", name, path, ccoreOracleTriple(v, lang), ccoreOracleTriple(e, lang))
			}
			if depth >= 6 {
				return
			}
			for i := 0; i < v.ChildCount() && i < 24; i++ {
				vc := v.Child(i)
				if vc == nil || vc.Parent() != v {
					t.Fatalf("%s %q: child %d has the wrong parent", name, path, i)
				}
				check(vc, e.Child(i), fmt.Sprintf("%s/%d", path, i), depth+1)
			}
		}
		check(tree.RootNode(), eager.RootNode(), "", 0)
		eager.Release()
		tree.Release()
	}
}

// Every conversion is counted where it happens, whoever asks for it: the call that
// the edit paths of tree.go make (materializeNodeViews) counts as reason "other".
func TestCcoreViewsConversionIsCountedWhoeverAsks(t *testing.T) {
	defer ccoreCertifyAll()()
	lang := ccoreRouteLang(t, "json")
	restore := gts.CcoreTestViewsOn(true)
	tree, err := ccoreRouteParser(lang).Parse(ccoreJSONSource(20))
	restore()
	if err != nil || tree == nil {
		t.Fatal(err)
	}
	defer tree.Release()
	_ = tree.RootNode().Child(0) // a view below the root
	_, _, before := gts.CcoreTestViewCounters()
	gts.CcoreTestMaterializeViaBacking(tree)
	_, _, after := gts.CcoreTestViewCounters()
	if after["other"] != before["other"]+1 {
		t.Fatalf("conversions by reason: before %v, after %v; want other +1", before, after)
	}
	if _, ok := gts.CcoreTestViewHeaders(tree); ok {
		t.Fatal("the tree is still backed by views after the conversion")
	}
	gts.CcoreTestMaterializeViaBacking(tree) // already converted: nothing more is counted
	if _, _, again := gts.CcoreTestViewCounters(); again["other"] != after["other"] {
		t.Fatalf("a second call counted a conversion: %v", again)
	}
}

// A root-only view edit uses the core and returns before the public edit walk.
// An eager tree is the control for the root's dirty flag.
func TestCcoreViewsRootEditWalksNothing(t *testing.T) {
	defer ccoreCertifyIncr()()
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(200)
	for _, views := range []bool{true, false} {
		restore := gts.CcoreTestViewsOn(views)
		tree, err := ccoreRouteParser(lang).Parse(src)
		restore()
		if err != nil || tree == nil || !gts.CcoreTestFromCore(tree) {
			t.Fatalf("views %t: parse: %v", views, err)
		}
		_, edit := ccoreInsert(src, 3, ' ')
		_, _, before := gts.CcoreTestViewCounters()
		tree.Edit(edit)
		_, _, after := gts.CcoreTestViewCounters()
		if views {
			if after["root_only_edits"] != before["root_only_edits"]+1 {
				t.Errorf("root-only edit was not taken: before %v after %v", before, after)
			}
			if made, ok := gts.CcoreTestViewHeaders(tree); !ok || made != 1 {
				t.Errorf("views on: %d headers after edit, view tree %t", made, ok)
			}
		} else if after["root_only_edits"] != before["root_only_edits"] {
			t.Errorf("eager control took the root-only view path")
		}
		if !tree.RootNode().HasChanges() {
			t.Errorf("views %t: root does not report the edit", views)
		}
		tree.Release()
	}
}

func TestCcoreViewsRefusedEditForcesFresh(t *testing.T) {
	defer ccoreCertifyIncr()()
	defer gts.CcoreTestViewsOn(true)()
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(200)
	p := ccoreRouteParser(lang)
	tree, err := p.Parse(src)
	if err != nil || tree == nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()
	if _, ok := gts.CcoreTestViewHeaders(tree); !ok {
		t.Fatal("parse did not return views")
	}
	pages := gts.CcoreTestEditBudget(tree, 1)
	gts.CcoreTestEditBudget(tree, int64(pages)+1)
	next, edit := ccoreInsert(src, 3, ' ')
	tree.Edit(edit)
	if _, _, broken := gts.CcoreTestLink(tree); !broken {
		t.Fatal("refused edit did not break the core link")
	}
	gts.CcoreTestReset()
	result, err := p.ParseIncremental(next, tree)
	if err != nil || result == nil {
		t.Fatalf("reparse: %v", err)
	}
	defer result.Release()
	fallback, incremental := gts.CcoreTestIncr()
	if incremental != 0 || fallback["edits_not_carried"] != 1 {
		t.Fatalf("incremental %d fallbacks %v", incremental, fallback)
	}
	fresh, err := ccoreRouteParser(lang).Parse(next)
	if err != nil || fresh == nil {
		t.Fatalf("fresh: %v", err)
	}
	defer fresh.Release()
	if result.RootNode().SExpr(lang) != fresh.RootNode().SExpr(lang) {
		t.Fatal("reparse differs from fresh")
	}
}

func TestCcoreViewsPublishedRuntime(t *testing.T) {
	defer ccoreCertifyAll()()
	defer gts.CcoreTestViewsOn(true)()
	lang := ccoreRouteLang(t, "json")
	tree, err := ccoreRouteParser(lang).Parse([]byte(`{"x":1}`))
	if err != nil || tree == nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()
	if n, ok := gts.CcoreTestViewHeaders(tree); !ok || n != 1 {
		t.Fatalf("view headers: %d, %v", n, ok)
	}
	rt := tree.ParseRuntime()
	if rt.NodesAllocated != 1 || rt.ArenaBytesAllocated <= 0 {
		t.Fatalf("publication runtime: nodes=%d arena=%d", rt.NodesAllocated, rt.ArenaBytesAllocated)
	}
}

type gradPanicScanner struct {
	inner gts.ExternalScanner
	calls *atomic.Int32
}

type gradPanicPayload struct{ inner any }

func (p *gradPanicPayload) SetCFaithful(on bool) {
	if mode, ok := p.inner.(scanmode.CFaithful); ok {
		mode.SetCFaithful(on)
	}
}

func (s gradPanicScanner) Create() any   { return &gradPanicPayload{inner: s.inner.Create()} }
func (s gradPanicScanner) Destroy(p any) { s.inner.Destroy(p.(*gradPanicPayload).inner) }
func (s gradPanicScanner) Serialize(p any, b []byte) int {
	return s.inner.Serialize(p.(*gradPanicPayload).inner, b)
}
func (s gradPanicScanner) Deserialize(p any, b []byte) {
	s.inner.Deserialize(p.(*gradPanicPayload).inner, b)
}
func (s gradPanicScanner) Scan(any, *gts.ExternalLexer, []bool) bool {
	s.calls.Add(1)
	panic("graduation gate: scanner failure")
}

func gradSafetySource(t *testing.T, name string, target int) []byte {
	t.Helper()
	var sample []byte
	for _, e := range gradManifest(t) {
		if e.Language == name && e.Role == "sample" && e.Path != "" {
			b, err := os.ReadFile("internal/benchfixtures/" + e.Path)
			if err != nil {
				t.Fatal(err)
			}
			sample = b
			break
		}
	}
	if sample == nil {
		sample = []byte(grammars.ParseSmokeSample(name))
	}
	var out []byte
	for len(out) < target {
		out = append(out, sample...)
		if len(out) == 0 {
			break
		}
		if out[len(out)-1] != '\n' {
			out = append(out, '\n')
		}
	}
	return out
}

type gradManifestEntry struct {
	Language, Role string
	Path           string
}

func gradManifest(t *testing.T) []gradManifestEntry {
	t.Helper()
	raw, err := os.ReadFile("internal/benchfixtures/real_corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Entries []struct {
			Language string `json:"language"`
			Role     string `json:"role"`
			Path     string `json:"committed_path"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	var out []gradManifestEntry
	for _, e := range m.Entries {
		out = append(out, gradManifestEntry{e.Language, e.Role, e.Path})
	}
	return out
}

func gradWSEdit(src []byte, at int) ([]byte, gts.InputEdit) {
	for at < len(src)-1 && src[at] != ' ' && src[at] != '\n' {
		at++
	}
	return ccoreInsert(src, at, ' ')
}

type gradSafetyEdit struct {
	kind     string
	at       int
	old, new byte
}

// gradSafetyEdits reads the C-prepared edits and checks their format and inputs.
func gradSafetyEdits(t *testing.T, small, source []byte) (gradSafetyEdit, string, []gradSafetyEdit, string) {
	t.Helper()
	path := os.Getenv("GRAD_EDITS_FILE")
	if path == "" {
		return gradSafetyEdit{}, "no C-prepared edits", nil, "no C-prepared edits"
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("item 8 edit file: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) < 3 || lines[0] != "v1" {
		t.Fatal("item 8 edit file: expected v1 header, small edit and store edits")
	}
	var smallEdit gradSafetyEdit
	var store []gradSafetyEdit
	smallReason, storeReason := "", ""
	current := append([]byte(nil), source...)
	for i, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) == 2 && ((i == 0 && fields[0] == "small-na") || (i == 1 && fields[0] == "store-na" && len(lines) == 3)) {
			if i == 0 {
				smallReason = fields[1]
			} else {
				storeReason = fields[1]
			}
			continue
		}
		if len(fields) != 4 || (i == 0 && fields[0] != "small" && fields[0] != "small-source") || (i > 0 && fields[0] != "same") {
			t.Fatalf("item 8 edit file line %d: invalid record %q", i+2, line)
		}
		at, e1 := strconv.Atoi(fields[1])
		old, e2 := strconv.ParseUint(fields[2], 10, 8)
		newByte, e3 := strconv.ParseUint(fields[3], 10, 8)
		if e1 != nil || e2 != nil || e3 != nil {
			t.Fatalf("item 8 edit file line %d: invalid number", i+2)
		}
		e := gradSafetyEdit{fields[0], at, byte(old), byte(newByte)}
		input := current
		if i == 0 && e.kind == "small" {
			input = small
		}
		if at < 0 || at >= len(input) || input[at] != e.old || (i == 0 && (e.old != '\n' || e.new != ' ')) || (i > 0 && e.old == e.new) {
			t.Fatalf("item 8 edit file line %d: edit does not match source", i+2)
		}
		if i == 0 {
			smallEdit = e
		} else {
			store = append(store, e)
			current[at] = e.new
		}
	}
	if storeReason == "" && len(store) != 300 {
		t.Fatalf("item 8 edit file: got %d store edits, want 300", len(store))
	}
	return smallEdit, smallReason, store, storeReason
}

func TestGraduationSafetyEditFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "edits")
	var b strings.Builder
	b.WriteString("v1\nsmall 1 10 32\n")
	for i := 0; i < 300; i++ {
		fmt.Fprintf(&b, "same 0 %d %d\n", '0'+i%10, '0'+(i+1)%10)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GRAD_EDITS_FILE", path)
	small, smallReason, store, storeReason := gradSafetyEdits(t, []byte("x\n"), []byte("0"))
	if small.at != 1 || smallReason != "" || len(store) != 300 || storeReason != "" {
		t.Fatalf("small=%+v smallReason=%q store=%d storeReason=%q", small, smallReason, len(store), storeReason)
	}
	prepared := strings.Replace(b.String(), "small 1 ", "small-source 1 ", 1)
	if err := os.WriteFile(path, []byte(prepared), 0600); err != nil {
		t.Fatal(err)
	}
	small, smallReason, store, storeReason = gradSafetyEdits(t, nil, []byte("0\n"))
	if small.kind != "small-source" || small.at != 1 || smallReason != "" || len(store) != 300 || storeReason != "" {
		t.Fatalf("small=%+v smallReason=%q store=%d storeReason=%q", small, smallReason, len(store), storeReason)
	}
	if err := os.WriteFile(path, []byte("v1\nsmall-na no-edit\nstore-na no-source\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, smallReason, store, storeReason = gradSafetyEdits(t, nil, nil)
	if smallReason != "no-edit" || storeReason != "no-source" || len(store) != 0 {
		t.Fatalf("small=%q store=%q edits=%d", smallReason, storeReason, len(store))
	}
}

func gradSafetyStatus(failed, na int) string {
	if failed > 0 {
		return "fail"
	}
	if na > 0 {
		return "na"
	}
	return "pass"
}

// gradSafetyNeedsScannerFallback reports whether scanner-panics should retry
// with testdata/graduation_scanner_inputs/<language>. It triggers whenever
// either route never reached the external scanner on the default sample
// (Racket misses on both; Doxygen misses in the present engine on its C++
// fixture; Move has no block comment in its default sample so the core parses
// it cleanly without scanning). Fallback only runs when a checked-in scanner
// fixture exists for the language, so a core bug on any other grammar still
// reports na.
func gradSafetyNeedsScannerFallback(routeCalls, presentCalls int32) bool {
	return routeCalls == 0 || presentCalls == 0
}

func TestGraduationSafetyNeedsScannerFallback(t *testing.T) {
	for _, tc := range []struct {
		name         string
		routeCalls   int32
		presentCalls int32
		want         bool
	}{
		{"neither path reached scanner", 0, 0, true},
		{"core reached scanner during recovery, present did not", 1, 0, true},
		{"present reached scanner, core did not", 0, 1, true},
		{"both paths reached scanner", 1, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := gradSafetyNeedsScannerFallback(tc.routeCalls, tc.presentCalls); got != tc.want {
				t.Fatalf("gradSafetyNeedsScannerFallback(%d, %d) = %v, want %v", tc.routeCalls, tc.presentCalls, got, tc.want)
			}
		})
	}
}

// gradSafetyStopOK reports whether a stop-control check in TestGraduationSafety
// passed. The core serves stops directly (served > 0, no declines) with the
// matching stop reason. Under memory-budget, a core that fits within the 1 MiB
// budget may finish cleanly ("accepted", core_served > 0, no declines) whether
// the present engine hit "memory_budget" or also accepted, provided a strict
// 1-byte budget still stops with ParseStopMemoryBudget on the core. The inverse
// (core hitting "memory_budget" while the present engine accepts) fails.
func gradSafetyStopOK(check, _ string, got, want string, served int64, decl map[string]int64, strictBudgetStopped bool) bool {
	if got == want && served > 0 && len(decl) == 0 {
		if check == "memory-budget" && got == string(gts.ParseStopAccepted) {
			return strictBudgetStopped
		}
		return true
	}
	return check == "memory-budget" &&
		got == string(gts.ParseStopAccepted) &&
		(want == string(gts.ParseStopMemoryBudget) || want == string(gts.ParseStopAccepted)) &&
		served > 0 &&
		len(decl) == 0 &&
		strictBudgetStopped
}

func TestGraduationSafetyStopOK(t *testing.T) {
	accepted := string(gts.ParseStopAccepted)
	memBudget := string(gts.ParseStopMemoryBudget)
	cancelled := string(gts.ParseStopCancelled)
	timeout := string(gts.ParseStopTimeout)
	for _, tc := range []struct {
		name                string
		check, declKey      string
		got, want           string
		served              int64
		decl                map[string]int64
		strictBudgetStopped bool
		wantOK              bool
	}{
		{
			name:    "memory-budget both hit budget on core",
			check:   "memory-budget",
			declKey: "stop_memory_budget",
			got:     memBudget,
			want:    memBudget,
			served:  1,
			decl:    map[string]int64{},
			wantOK:  true,
		},
		{
			name:    "memory-budget declined to legacy fails",
			check:   "memory-budget",
			declKey: "stop_memory_budget",
			got:     memBudget,
			want:    memBudget,
			served:  0,
			decl:    map[string]int64{"stop_memory_budget": 1},
			wantOK:  false,
		},
		{
			name:                "memory-budget core accepts where default hits budget",
			check:               "memory-budget",
			declKey:             "stop_memory_budget",
			got:                 accepted,
			want:                memBudget,
			served:              1,
			decl:                map[string]int64{},
			strictBudgetStopped: true,
			wantOK:              true,
		},
		{
			name:                "memory-budget both accept with strict budget proof passes",
			check:               "memory-budget",
			declKey:             "stop_memory_budget",
			got:                 accepted,
			want:                accepted,
			served:              1,
			decl:                map[string]int64{},
			strictBudgetStopped: true,
			wantOK:              true,
		},
		{
			name:                "memory-budget core accepts without strict budget proof fails",
			check:               "memory-budget",
			declKey:             "stop_memory_budget",
			got:                 accepted,
			want:                memBudget,
			served:              1,
			decl:                map[string]int64{},
			strictBudgetStopped: false,
			wantOK:              false,
		},
		{
			name:                "memory-budget core hits budget where default accepts fails",
			check:               "memory-budget",
			declKey:             "stop_memory_budget",
			got:                 memBudget,
			want:                accepted,
			served:              1,
			decl:                map[string]int64{},
			strictBudgetStopped: true,
			wantOK:              false,
		},
		{
			name:                "memory-budget accepted without core service fails",
			check:               "memory-budget",
			declKey:             "stop_memory_budget",
			got:                 accepted,
			want:                memBudget,
			served:              0,
			decl:                map[string]int64{},
			strictBudgetStopped: true,
			wantOK:              false,
		},
		{
			name:                "memory-budget accepted with unexpected decline fails",
			check:               "memory-budget",
			declKey:             "stop_memory_budget",
			got:                 accepted,
			want:                memBudget,
			served:              1,
			decl:                map[string]int64{"core_stop": 1},
			strictBudgetStopped: true,
			wantOK:              false,
		},
		{
			name:                "memory-budget negative check corrupted expectation fails",
			check:               "memory-budget",
			declKey:             "stop_memory_budget",
			got:                 accepted,
			want:                memBudget + "!",
			served:              1,
			decl:                map[string]int64{},
			strictBudgetStopped: true,
			wantOK:              false,
		},
		{
			name:                "cancel-before core accepts while default cancelled fails",
			check:               "cancel-before",
			declKey:             "stop_cancelled",
			got:                 accepted,
			want:                cancelled,
			served:              1,
			decl:                map[string]int64{},
			strictBudgetStopped: true,
			wantOK:              false,
		},
		{
			name:                "deadline-1us core accepts while default timed out fails",
			check:               "deadline-1us",
			declKey:             "stop_deadline",
			got:                 accepted,
			want:                timeout,
			served:              1,
			decl:                map[string]int64{},
			strictBudgetStopped: true,
			wantOK:              false,
		},
		{
			name:    "cancel-before matching stop on core passes",
			check:   "cancel-before",
			declKey: "stop_cancelled",
			got:     cancelled,
			want:    cancelled,
			served:  1,
			decl:    map[string]int64{},
			wantOK:  true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := gradSafetyStopOK(tc.check, tc.declKey, tc.got, tc.want, tc.served, tc.decl, tc.strictBudgetStopped); got != tc.wantOK {
				t.Fatalf("gradSafetyStopOK(%q, %q, got=%q, want=%q, served=%d, decl=%v, strict=%t) = %t, want %t",
					tc.check, tc.declKey, tc.got, tc.want, tc.served, tc.decl, tc.strictBudgetStopped, got, tc.wantOK)
			}
		})
	}
}

func TestGraduationSafetyStatus(t *testing.T) {
	fmt.Printf("GRADRUN test=%s census=%t views=%t\n", t.Name(), os.Getenv("GRAD_CENSUS") == "1", gts.CcoreTestViewsEnabled())
	for _, tc := range []struct {
		name       string
		failed, na int
		want       string
	}{
		{"all checks pass or do not apply", 0, 0, "pass"},
		{"an applicable check could not run", 0, 1, "na"},
		{"a check fails", 1, 0, "fail"},
		{"failure takes precedence", 1, 1, "fail"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := gradSafetyStatus(tc.failed, tc.na); got != tc.want {
				t.Fatalf("status = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGraduationSafety(t *testing.T) {
	name := os.Getenv("GRAD_LANG")
	if name == "" {
		t.Skip("set GRAD_LANG")
	}
	census := os.Getenv("GRAD_CENSUS") == "1"
	if census {
		switch v := os.Getenv("CCORE_VIEWS"); v {
		case "":
		case "0", "1":
			defer gts.CcoreTestViewsOn(v == "1")()
		default:
			t.Fatalf("invalid CCORE_VIEWS=%q: want 0 or 1", v)
		}
		defer ccoreCertifyIncr()()
	} else if _, set := os.LookupEnv("CCORE_VIEWS"); set {
		t.Fatal("CCORE_VIEWS is for --report --census; the gate measures the default views switch")
	}
	views := gts.CcoreTestViewsEnabled()
	fmt.Printf("GRADRUN test=%s census=%t views=%t\n", t.Name(), census, views)
	lang := ccoreRouteLang(t, name)
	route := func(l *gts.Language) *gts.Parser {
		if census {
			return ccoreRouteParser(l)
		}
		return gts.NewParser(l)
	}
	small := gradSafetySource(t, name, 1)
	big := gradSafetySource(t, name, 1<<20)
	var preparedSource []byte
	if path := os.Getenv("GRAD_SOURCE_FILE"); path != "" {
		var err error
		preparedSource, err = os.ReadFile(path)
		if err != nil {
			t.Fatalf("item 8 source file: %v", err)
		}
		if len(preparedSource) > 0 {
			big = big[:0]
			for len(big) < 1<<20 {
				big = append(big, preparedSource...)
				if big[len(big)-1] != '\n' {
					big = append(big, '\n')
				}
			}
		}
	}
	smallEdit, smallReason, storeEdits, storeReason := gradSafetyEdits(t, small, preparedSource)
	ownershipInput := small
	if smallEdit.kind == "small-source" {
		ownershipInput = preparedSource
	}
	failed, na, notApplicable, ran := 0, 0, 0, 0
	first := ""
	report := func(check, status, detail string) {
		fmt.Printf("GRADSAFE lang=%s check=%s status=%s %s\n", name, check, status, detail)
		switch status {
		case "ok":
			ran++
		case "na":
			na++
			if first == "" {
				first = check + ": " + detail
			}
		case "not-applicable":
			notApplicable++
		default:
			ran++
			failed++
			if first == "" {
				first = check + ": " + detail
			}
		}
	}
	if !census {
		gts.CcoreTestReset()
		probe, err := route(lang).Parse(small)
		_, served := gts.CcoreTestCounters()
		if probe != nil {
			probe.Release()
		}
		if err != nil || probe == nil || served == 0 {
			for _, check := range []string{"cancel-before", "deadline-1us", "memory-budget", "core-stop", "core-panic", "scanner-panics", "release-orders", "readers", "store-bound"} {
				report(check, "na", "default parser did not serve the sample through the core")
			}
			build := "plain"
			if raceEnabled {
				build = "race"
			}
			fmt.Printf("GRADRESULT item=8 status=na views=%t build=%s source=unavailable bytes=0 checks_run=%d checks_failed=%d checks_na=%d checks_not_applicable=%d first=%q\n", views, build, ran, failed, na, notApplicable, first)
			return
		}
	}
	stopOf := func(p *gts.Parser, src []byte) string {
		tr, err := p.Parse(src)
		if err != nil || tr == nil {
			return "err"
		}
		defer tr.Release()
		return string(tr.ParseRuntime().StopReason)
	}
	// present-path reference: nothing certified.
	presentStop := func(set func(*gts.Parser), src []byte) string {
		p := gts.NewParser(lang)
		p.SetAdmissionCandidateRoute(false)
		set(p)
		return stopOf(p, src)
	}

	var flag uint32 = 1
	for _, c := range []struct {
		name, decl string
		set        func(*gts.Parser)
		src        []byte
	}{
		{"cancel-before", "stop_cancelled", func(p *gts.Parser) { p.SetCancellationFlag(&flag) }, small},
		{"deadline-1us", "stop_deadline", func(p *gts.Parser) { p.SetTimeoutMicros(1) }, big},
		{"memory-budget", "stop_memory_budget", func(p *gts.Parser) { p.SetMemoryBudgetBytes(1 << 20) }, big},
	} {
		if c.name == "memory-budget" {
			// Warm the present engine's shared pools under the same budget so
			// one-time cold slab initialization does not trip memory_budget on
			// presentStop while the routed fallback reuses the warm pool.
			_ = presentStop(c.set, c.src)
		}
		want := presentStop(c.set, c.src)
		if os.Getenv("GRAD_NEGATIVE") == "8" {
			want += "!" // corrupted expectation
		}
		rp := route(lang)
		c.set(rp)
		gts.CcoreTestReset()
		got := stopOf(rp, c.src)
		decl, served := gts.CcoreTestCounters()
		strictBudgetStopped := false
		detail := fmt.Sprintf("route=%q default=%q core_served=%d declines=%v", got, want, served, decl)
		if c.name == "memory-budget" && got == string(gts.ParseStopAccepted) &&
			(want == string(gts.ParseStopMemoryBudget) || want == string(gts.ParseStopAccepted)) &&
			served > 0 && len(decl) == 0 {
			sp := route(lang)
			sp.SetMemoryBudgetBytes(1)
			gts.CcoreTestReset()
			sgot := stopOf(sp, c.src)
			sdecl, sserved := gts.CcoreTestCounters()
			strictBudgetStopped = sgot == string(gts.ParseStopMemoryBudget) && sserved > 0 && len(sdecl) == 0
			detail += fmt.Sprintf(" strict_1B_route=%q strict_served=%d strict_declines=%v", sgot, sserved, sdecl)
		}
		if gradSafetyStopOK(c.name, c.decl, got, want, served, decl, strictBudgetStopped) {
			report(c.name, "ok", detail)
		} else {
			report(c.name, "fail", detail)
		}
	}

	// A stopped or panicking core must fall back to the default tree.
	{
		p := gts.NewParser(lang)
		p.SetAdmissionCandidateRoute(false)
		want, err := p.Parse(small)
		if err != nil || want == nil {
			t.Fatalf("item 8 input=%s default parse error=%v", name, err)
		}
		wantDigest := ccoreWalkDigest(want, lang)
		want.Release()
		for _, tc := range []struct {
			name, decline string
			panic         bool
		}{{"core-stop", "core_stop", false}, {"core-panic", "panic", true}} {
			gts.CcoreTestReset()
			restore := gts.CcoreTestStopAfter(1, tc.panic)
			got, err := route(lang).Parse(small)
			restore()
			decl, served := gts.CcoreTestCounters()
			equal := got != nil && ccoreWalkDigest(got, lang) == wantDigest
			if got != nil {
				got.Release()
			}
			detail := fmt.Sprintf("input=%s equal=%t served=%d decline_%s=%d error=%v", name, equal, served, tc.decline, decl[tc.decline], err)
			if err == nil && equal && served == 0 && decl[tc.decline] > 0 {
				report(tc.name, "ok", detail)
			} else {
				report(tc.name, "fail", detail)
			}
		}
	}
	// A scanner that panics must be reached by the core before fallback.
	if lang.ExternalScanner == nil {
		report("scanner-panics", "not-applicable", "the grammar has no external scanner")
	} else {
		// The check wraps the scanner. That changes the language's configuration, so
		// the shipped certificate cannot cover the wrapped language. The check therefore
		// runs under the test certification in every kind of run and selects the route
		// on its parser: what it shows (the core reaches a scanner that panics, declines,
		// and the answer is the present engine's) does not depend on which certificate
		// switched the route on.
		restoreCertificate := func() {}
		if !census {
			restoreCertificate = ccoreCertifyIncr()
		}
		outcome := func(candidate bool, input []byte) (result string, calls int32, declines map[string]int64) {
			l := ccoreCopyLanguage(lang)
			var n atomic.Int32
			l.ExternalScanner = ccoreWrapped(lang, func(inner gts.ExternalScanner) gts.ExternalScanner {
				return gradPanicScanner{inner: inner, calls: &n}
			})
			p := gts.NewParser(l)
			p.SetAdmissionCandidateRoute(candidate)
			gts.CcoreTestReset()
			func() {
				defer func() {
					if recover() != nil {
						result = "panic"
					}
				}()
				tr, err := p.Parse(input)
				if err != nil {
					result = "error"
					return
				}
				if tr == nil {
					result = "nil"
					return
				}
				tr.Release()
				result = "tree"
			}()
			declines, _ = gts.CcoreTestCounters()
			return result, n.Load(), declines
		}
		inputName := name
		routed, routeCalls, declines := outcome(true, small)
		present, presentCalls, _ := outcome(false, small)
		// Some samples never reach the scanner on one or both routes (Racket's
		// has no here-string; Doxygen's r4 fixture is a C++ header where only
		// the core reaches it; Move's has no block comment so the core parses
		// it cleanly without scanning). An input under
		// testdata/graduation_scanner_inputs then gives the check a text that
		// exercises both paths.
		if gradSafetyNeedsScannerFallback(routeCalls, presentCalls) {
			scanPath := filepath.Join("testdata", "graduation_scanner_inputs", name)
			if extra, err := os.ReadFile(scanPath); err == nil {
				inputName = scanPath
				routed, routeCalls, declines = outcome(true, extra)
				present, presentCalls, _ = outcome(false, extra)
			} else if !os.IsNotExist(err) {
				t.Fatalf("scanner input %s: %v", scanPath, err)
			}
		}
		restoreCertificate()
		detail := fmt.Sprintf("input=%s route=%s default=%s route_scans=%d default_scans=%d declines=%v", inputName, routed, present, routeCalls, presentCalls, declines)
		switch {
		case routeCalls == 0 || presentCalls == 0 || declines["panic"] == 0:
			report("scanner-panics", "na", "scanner panic was not observed in both paths and as a core decline: "+detail)
		case routed == present:
			report("scanner-panics", "ok", detail)
		default:
			report("scanner-panics", "fail", detail)
		}
	}
	// Every order of copy, edit, reparse and release.
	var next []byte
	var edit gts.InputEdit
	if smallReason != "" {
		report("release-orders", "na", smallReason)
	} else {
		next, edit = ccoreInsert(ownershipInput, smallEdit.at, smallEdit.new)
		gts.CcoreTestReset()
		ft, _ := route(lang).Parse(next)
		wantNext := ccoreSExpr(ft, lang)
		ft.Release()
		n, reparses, copies, bad := 0, 0, 0, ""
		var rec func(a []string, k int)
		rec = func(a []string, k int) {
			if bad != "" {
				return
			}
			if k < len(a) {
				for i := k; i < len(a); i++ {
					a[k], a[i] = a[i], a[k]
					rec(a, k+1)
					a[k], a[i] = a[i], a[k]
				}
				return
			}
			n++
			p := route(lang)
			tree, err := p.Parse(ownershipInput)
			if err != nil {
				bad = err.Error()
				return
			}
			var cp, re *gts.Tree
			edited, released := false, false
			for _, s := range a {
				switch s {
				case "copy":
					if !released {
						cp = tree.Copy()
					}
				case "edit":
					if !released {
						tree.Edit(edit)
						edited = true
					}
				case "reparse":
					if edited && !released {
						if re, err = p.ParseIncremental(next, tree); err != nil {
							bad = err.Error()
							return
						}
					}
				case "release":
					tree.Release()
					released = true
				}
			}
			if re != nil {
				reparses++
				if ccoreSExpr(re, lang) != wantNext {
					bad = fmt.Sprintf("order %v: reparse differs from fresh", a)
				}
				re.Release()
			}
			if cp != nil {
				copies++
				if cp.RootNode() == nil {
					bad = fmt.Sprintf("order %v: the copy lost its tree", a)
				}
				cp.Release()
			}
			tree.Release()
		}
		rec([]string{"copy", "edit", "reparse", "release"}, 0)
		_, freshServed := gts.CcoreTestCounters()
		_, incrementalServed := gts.CcoreTestIncr()
		detail := fmt.Sprintf("orders=%d reparses=%d copies=%d fresh_served=%d incremental_served=%d %s", n, reparses, copies, freshServed, incrementalServed, bad)
		if bad == "" && n == 24 && reparses > 0 && copies > 0 && freshServed > 0 && incrementalServed > 0 {
			report("release-orders", "ok", detail)
		} else {
			report("release-orders", "fail", detail)
		}
	}

	// A reader walks a tree while two copies of it are edited and reparsed (meaningful under -race).
	{
		if smallReason != "" {
			report("readers", "na", smallReason)
		} else {
			gts.CcoreTestReset()
			p0 := route(lang)
			tree, err := p0.Parse(ownershipInput)
			if err != nil {
				report("readers", "fail", err.Error())
			} else {
				copies := []*gts.Tree{tree.Copy(), tree.Copy()}
				var wg sync.WaitGroup
				var bad, reads atomic.Int32
				stop := make(chan struct{})
				wg.Add(1)
				go func() {
					defer wg.Done()
					for {
						select {
						case <-stop:
							return
						default:
						}
						var walk func(n *gts.Node)
						walk = func(n *gts.Node) {
							_ = n.Type(lang)
							for i := 0; i < n.ChildCount(); i++ {
								walk(n.Child(i))
							}
						}
						walk(tree.RootNode())
						reads.Add(1)
					}
				}()
				var workers sync.WaitGroup
				for _, cp := range copies {
					workers.Add(1)
					go func(cp *gts.Tree) {
						defer workers.Done()
						p := route(lang)
						for i := 0; i < 30; i++ {
							cur, e := next, edit
							if i%2 == 1 {
								cur = small
								e = gts.InputEdit{StartByte: edit.StartByte, OldEndByte: edit.NewEndByte, NewEndByte: edit.OldEndByte, StartPoint: edit.StartPoint, OldEndPoint: edit.NewEndPoint, NewEndPoint: edit.OldEndPoint}
							}
							cp.Edit(e)
							nx, err := p.ParseIncremental(cur, cp)
							if err != nil || nx == nil {
								bad.Add(1)
								return
							}
							if nx != cp {
								cp.Release()
							}
							cp = nx
						}
						cp.Release()
					}(cp)
				}
				workers.Wait()
				close(stop)
				wg.Wait()
				tree.Release()
				_, freshServed := gts.CcoreTestCounters()
				_, incrementalServed := gts.CcoreTestIncr()
				if bad.Load() == 0 && reads.Load() > 0 && freshServed > 0 && incrementalServed > 0 {
					report("readers", "ok", fmt.Sprintf("reader_walks=%d fresh_served=%d incremental_served=%d", reads.Load(), freshServed, incrementalServed))
				} else {
					report("readers", "fail", fmt.Sprintf("failed reparses=%d reader_walks=%d", bad.Load(), reads.Load()))
				}
			}
		}
	}

	// Store bound after many edits: the store belongs to the incremental half of the route.
	storeSourceName, storeSourceBytes := "gradSafetySource", 0
	{
		source := gradSafetySource(t, name, 32<<10)
		switch name {
		case "json", "python", "c", "typescript":
			source = ccoreGateSource(name, 32<<10)
			storeSourceName = "ccoreGateSource"
		}
		if os.Getenv("GRAD_SOURCE_REQUIRED") == "1" {
			storeSourceName = os.Getenv("GRAD_SOURCE_NAME")
			var err error
			source, err = os.ReadFile(os.Getenv("GRAD_SOURCE_FILE"))
			if err != nil {
				source = nil
			}
		}
		storeSourceBytes = len(source)
		if storeReason != "" {
			report("store-bound", "na", storeReason)
		} else {
			p := route(lang)
			tree, err := p.Parse(source)
			if err != nil || tree == nil {
				report("store-bound", "fail", fmt.Sprintf("initial parse error=%v", err))
			} else if tree.RootNode() == nil || tree.RootNode().HasError() || tree.RootNode().EndByte() != uint32(len(source)) {
				tree.Release()
				report("store-bound", "fail", "initial parse is not clean and complete")
			} else {
				// While a reparse runs, the old tree and the new one both live in the store,
				// so the store can reach about twice the first tree when a reparse rebuilds
				// most of it (a grammar whose scanner state changes after an edit does).
				// That is a fixed cost. What must not happen is growth with the number of
				// edits. The check therefore has two parts: the live record slots after 100
				// edits are what the session settles at (later edits add at most 5 percent),
				// and they stay under 2.5 times the first tree's. It bounds live slots
				// (handed out and not free), not page bytes: a store takes record pages of
				// about 300 KiB, so one heavy edit late in a session adds a whole page that a
				// later edit reuses, and page bytes measure that rounding, not retention
				// (owner's decision, 21 Nov 2026). Page bytes are still reported.
				firstBytes, maxBytes := gts.CcoreTestStoreBytes(tree), 0
				maxBytes = firstBytes
				settledBytes := 0
				firstSlots := gts.CcoreTestStoreLiveSlots(tree)
				maxSlots, settledSlots := firstSlots, 0
				cur, edits, served, rejected, problem := source, 0, 0, 0, ""
				gts.CcoreTestReset()
				for edits < 300 {
					prepared := storeEdits[edits]
					var generator benchfixtures.CleanEditGenerator
					step, proposalErr := generator.Apply(cur, benchfixtures.CleanCandidate{Kind: "same", At: prepared.at})
					if proposalErr != nil || step.Source[prepared.at] != prepared.new {
						t.Fatalf("item 8 edit %d: invalid replacement", edits)
					}
					next, edit := step.Source, step.Edit
					tree.Edit(edit)
					_, before := gts.CcoreTestIncr()
					nt, err := p.ParseIncremental(next, tree)
					_, after := gts.CcoreTestIncr()
					if err != nil || nt == nil {
						problem = fmt.Sprintf("reparse error=%v", err)
						break
					}
					served += int(after - before)
					if tree != nt {
						tree.Release()
					}
					tree, cur = nt, next
					edits++
					if tree.RootNode() == nil || tree.RootNode().HasError() || tree.RootNode().EndByte() != uint32(len(cur)) {
						problem = "incremental parse is not clean and complete"
						break
					}
					if n := gts.CcoreTestStoreBytes(tree); n > maxBytes {
						maxBytes = n
					}
					if n := gts.CcoreTestStoreLiveSlots(tree); n > maxSlots {
						maxSlots = n
					}
					if edits == 100 {
						settledBytes, settledSlots = maxBytes, maxSlots
					}
				}
				lastBytes, lastSlots := gts.CcoreTestStoreBytes(tree), gts.CcoreTestStoreLiveSlots(tree)
				tree.Release()
				fallbacks, _ := gts.CcoreTestIncr()
				detail := fmt.Sprintf("source_bytes=%d edits=%d served=%d first_slots=%d after_100_edits_slots=%d max_slots=%d last_slots=%d first_bytes=%d after_100_edits=%d max_bytes=%d last_bytes=%d fallbacks=%v rejected=%d %s", len(source), edits, served, firstSlots, settledSlots, maxSlots, lastSlots, firstBytes, settledBytes, maxBytes, lastBytes, fallbacks, rejected, problem)
				settled := settledSlots > 0 && float64(maxSlots) <= 1.05*float64(settledSlots)
				if problem == "" && firstSlots > 0 && edits == 300 && served == 300 && len(fallbacks) == 0 && settled && float64(maxSlots) <= 2.5*float64(firstSlots) {
					report("store-bound", "ok", detail)
				} else {
					report("store-bound", "fail", detail)
				}
			}
		}
	}
	status := gradSafetyStatus(failed, na)
	race := "plain"
	if raceEnabled {
		race = "race"
	}
	fmt.Printf("GRADRESULT item=8 status=%s views=%t build=%s source=%q bytes=%d checks_run=%d checks_failed=%d checks_na=%d checks_not_applicable=%d first=%q\n", status, views, race, storeSourceName, storeSourceBytes, ran, failed, na, notApplicable, first)
	if failed > 0 {
		t.Fail()
	}
}

// scanProbe is a token source that has no tokens: its tree is never the
// language's own, so a tree that it did not produce shows that the core ran in
// its place. It counts how often the parser reads and closes it.
type scanProbe struct{ next, closed int }

func (s *scanProbe) Next() gts.Token { s.next++; return gts.Token{} }
func (s *scanProbe) Close()          { s.closed++ }

// embeddedTrusted embeds the trusted wrapper and overrides Next. It is not the
// wrapper's own type, so it must stay an ordinary stream.
type embeddedTrusted struct {
	gts.TokenSource
	probe *scanProbe
}

func (e *embeddedTrusted) Next() gts.Token { e.probe.next++; return gts.Token{} }

// scanRig builds the sources of one variant and keeps every probe it made.
type scanRig struct {
	lang, other *gts.Language
	variant     string
	probes      []*scanProbe
}

func (r *scanRig) source(src []byte) gts.TokenSource {
	p := &scanProbe{}
	r.probes = append(r.probes, p)
	switch r.variant {
	case "stream":
		return p
	case "embedded":
		return &embeddedTrusted{TokenSource: gts.NewCoreScanTokenSource(p, r.lang, src), probe: p}
	case "other_bytes":
		return gts.NewCoreScanTokenSource(p, r.lang, append([]byte(nil), src...))
	case "other_language":
		return gts.NewCoreScanTokenSource(p, r.other, src)
	default: // "trusted", "no_grant"
		return gts.NewCoreScanTokenSource(p, r.lang, src)
	}
}

func (r *scanRig) factory() gts.TokenSourceFactory {
	return func(b []byte) (gts.TokenSource, error) { return r.source(b), nil }
}

func (r *scanRig) nexts() (n int) {
	for _, p := range r.probes {
		n += p.next
	}
	return n
}

// scanCall is one entry point of the parser that takes a token source.
type scanCall struct {
	name string
	incr bool // an edited old tree is passed
	same bool // the old tree and the source are unchanged
	run  func(p *gts.Parser, r *scanRig, src []byte, old *gts.Tree) (*gts.Tree, error)
}

func scanCalls() []scanCall {
	return []scanCall{
		{name: "ParseWithTokenSource", run: func(p *gts.Parser, r *scanRig, src []byte, _ *gts.Tree) (*gts.Tree, error) {
			return p.ParseWithTokenSource(src, r.source(src))
		}},
		{name: "ParseWithTokenSourceStrict", run: func(p *gts.Parser, r *scanRig, src []byte, _ *gts.Tree) (*gts.Tree, error) {
			tree, err := p.ParseWithTokenSourceStrict(src, r.source(src))
			if tree != nil && err != nil && r.variant != "trusted" {
				err = nil // a stream with no tokens stops early; the tree is what is compared
			}
			return tree, err
		}},
		{name: "ParseWithTokenSourceFactory", run: func(p *gts.Parser, r *scanRig, src []byte, _ *gts.Tree) (*gts.Tree, error) {
			return p.ParseWithTokenSourceFactory(src, r.factory())
		}},
		{name: "ParseWith", run: func(p *gts.Parser, r *scanRig, src []byte, _ *gts.Tree) (*gts.Tree, error) {
			res, err := p.ParseWith(src, gts.WithTokenSource(r.source(src)))
			return res.Tree, err
		}},
		{name: "ParseUTF16WithTokenSourceFactory", run: func(p *gts.Parser, r *scanRig, src []byte, _ *gts.Tree) (*gts.Tree, error) {
			return p.ParseUTF16WithTokenSourceFactory(utf16.Encode([]rune(string(src))), r.factory())
		}},
		{name: "ParseIncrementalWithTokenSource", incr: true, run: func(p *gts.Parser, r *scanRig, src []byte, old *gts.Tree) (*gts.Tree, error) {
			return p.ParseIncrementalWithTokenSource(src, old, r.source(src))
		}},
		{name: "ParseIncrementalWithTokenSourceFactory", incr: true, run: func(p *gts.Parser, r *scanRig, src []byte, old *gts.Tree) (*gts.Tree, error) {
			return p.ParseIncrementalWithTokenSourceFactory(src, old, r.factory())
		}},
		{name: "ParseIncrementalWithTokenSourceProfiled", incr: true, run: func(p *gts.Parser, r *scanRig, src []byte, old *gts.Tree) (*gts.Tree, error) {
			tree, _, err := p.ParseIncrementalWithTokenSourceProfiled(src, old, r.source(src))
			return tree, err
		}},
		{name: "ParseWith_WithOldTree", incr: true, run: func(p *gts.Parser, r *scanRig, src []byte, old *gts.Tree) (*gts.Tree, error) {
			res, err := p.ParseWith(src, gts.WithOldTree(old), gts.WithTokenSource(r.source(src)))
			return res.Tree, err
		}},
		{name: "ParseIncrementalWithTokenSource_unchanged", incr: true, same: true, run: func(p *gts.Parser, r *scanRig, src []byte, old *gts.Tree) (*gts.Tree, error) {
			return p.ParseIncrementalWithTokenSource(src, old, r.source(src))
		}},
		{name: "ParseIncrementalWithTokenSourceProfiled_unchanged", incr: true, same: true, run: func(p *gts.Parser, r *scanRig, src []byte, old *gts.Tree) (*gts.Tree, error) {
			tree, _, err := p.ParseIncrementalWithTokenSourceProfiled(src, old, r.source(src))
			return tree, err
		}},
	}
}

type scanOutcome struct {
	digest         string
	nexts          int
	closedFirst    int
	served, scans  int64
	probes         int
	expectedDigest string
	declines       map[string]int64
}

func scanSource(t *testing.T, name string) []byte {
	t.Helper()
	if name == "json" {
		return ccoreJSONSource(3)
	}
	return ccoreGateSource(name, 800)
}

// scanRun runs one call for one variant and returns what happened. The old
// tree, when the call takes one, is the core's own tree of src, edited.
func scanRun(t *testing.T, langName string, call scanCall, variant string, grants []string) scanOutcome {
	t.Helper()
	defer gts.CcoreTestCertifyProviders(ccoreModesIncr, grants, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")()
	lang := ccoreRouteLang(t, langName)
	other := ccoreRouteLang(t, "python")
	if langName == "python" {
		other = ccoreRouteLang(t, "json")
	}
	src := scanSource(t, langName)
	p, fp := ccoreRouteParser(lang), ccoreRouteParser(lang)
	reqSrc, old := src, (*gts.Tree)(nil)
	if call.incr {
		var err error
		if old, err = p.Parse(src); err != nil || old == nil {
			t.Fatal(err)
		}
		defer old.Release()
		if !call.same {
			var e gts.InputEdit
			reqSrc, e = ccoreInsert(src, 20, ' ')
			old.Edit(e)
		}
	}
	// What the core gives for the bytes of the request, from a parser of its own.
	want, err := fp.Parse(reqSrc)
	if err != nil || want == nil {
		t.Fatal(err)
	}
	defer want.Release()
	rig := &scanRig{lang: lang, other: other, variant: variant}
	gts.CcoreTestReset()
	tree, err := call.run(p, rig, reqSrc, old)
	if tree == nil {
		t.Fatalf("%s/%s: no tree (error %v)", call.name, variant, err)
	}
	if err != nil && variant == "trusted" {
		t.Fatalf("%s/%s: %v", call.name, variant, err)
	}
	defer tree.Release() // an unchanged reparse returns the old tree with a handle of its own
	declines, fresh := gts.CcoreTestCounters()
	_, incr := gts.CcoreTestIncr()
	out := scanOutcome{
		digest: ccoreWalkDigest(tree, lang), expectedDigest: ccoreWalkDigest(want, lang),
		nexts: rig.nexts(), served: fresh + incr, scans: gts.CcoreTestProviderScans(), probes: len(rig.probes),
		declines: declines,
	}
	if len(rig.probes) > 0 {
		out.closedFirst = rig.probes[0].closed
	}
	return out
}

var scanLangs = []string{"json", "python"}

// A token source that the core cannot vouch for as table-v1 is never replaced
// by the grammar's own DFA: its tokens give its own tree, the core reads it
// through the TokenStream seam (nexts > 0, served == 1, provider scans == 0).
// This holds for a plain stream, for a type that embeds the trusted wrapper,
// for a wrapper made over other bytes or for another language, and for a
// wrapper over a blob whose certificate lists no provider. Only the last counts
// provider_not_granted once (declining table-v1 before falling through to the
// stream seam), and the others count no such decline.
func TestCoreScanTokenSourceNeverReplacesAStream(t *testing.T) {
	for _, langName := range scanLangs {
		for _, call := range scanCalls() {
			control := scanRun(t, langName, call, "stream", []string{"table-v1"})
			if control.nexts == 0 || control.served != 1 || control.scans != 0 {
				t.Fatalf("%s/%s control: nexts %d served %d scans %d", langName, call.name, control.nexts, control.served, control.scans)
			}
			if control.digest == control.expectedDigest {
				t.Fatalf("%s/%s: the probe gives the language's own tree; the test would show nothing", langName, call.name)
			}
			for _, variant := range []string{"embedded", "other_bytes", "other_language", "no_grant"} {
				grants := []string{"table-v1"}
				if variant == "no_grant" {
					grants = nil
				}
				got := scanRun(t, langName, call, variant, grants)
				if got.digest != control.digest {
					t.Errorf("%s/%s/%s: tree differs from the stream's own tree", langName, call.name, variant)
				}
				if got.nexts == 0 || got.served != 1 || got.scans != 0 {
					t.Errorf("%s/%s/%s: nexts %d served %d provider scans %d, want the source read on core stream seam without table-v1", langName, call.name, variant, got.nexts, got.served, got.scans)
				}
				if variant != "embedded" && got.closedFirst != 1 {
					t.Errorf("%s/%s/%s: the first source was closed %d times, want 1", langName, call.name, variant, got.closedFirst)
				}
				wantDeclines := int64(0)
				if variant == "no_grant" {
					wantDeclines = 1
				}
				if n := got.declines["provider_not_granted"]; n != wantDeclines {
					t.Errorf("%s/%s/%s: provider_not_granted counted %d times, want %d (declines %v)", langName, call.name, variant, n, wantDeclines, got.declines)
				}
			}
			if n := control.declines["provider_not_granted"]; n != 0 {
				t.Errorf("%s/%s control: provider_not_granted counted %d times, want 0", langName, call.name, n)
			}
		}
	}
}

// With the grant, the trusted wrapper over its own language and bytes is served
// by the core: the provider answers scans, the fallback is never read, it is
// closed once, and the tree is the one Parser.Parse gives for the same bytes.
func TestCoreScanTokenSourceIsServedByTheCore(t *testing.T) {
	for _, langName := range scanLangs {
		for _, call := range scanCalls() {
			got := scanRun(t, langName, call, "trusted", []string{"table-v1"})
			if got.digest != got.expectedDigest {
				t.Errorf("%s/%s: tree differs from Parser.Parse on the same bytes", langName, call.name)
			}
			if got.nexts != 0 {
				t.Errorf("%s/%s: the fallback was read %d times", langName, call.name, got.nexts)
			}
			if got.closedFirst != 1 {
				t.Errorf("%s/%s: the fallback was closed %d times, want 1", langName, call.name, got.closedFirst)
			}
			if call.same {
				// Nothing is parsed: the old tree comes back.
				if got.served != 0 || got.scans != 0 {
					t.Errorf("%s/%s: unchanged reparse served %d scans %d, want none", langName, call.name, got.served, got.scans)
				}
				continue
			}
			if got.served != 1 || got.scans == 0 {
				t.Errorf("%s/%s: core serves %d, provider scans %d, want 1 and more than 0", langName, call.name, got.served, got.scans)
			}
		}
	}
}

// The wrapper is for the request it was made for: the parser's own language and
// the same bytes. A request over equal but separate bytes is an ordinary stream.
func TestCoreScanTokenSourceBindingIsTheBuffer(t *testing.T) {
	defer gts.CcoreTestCertifyProviders(ccoreModesIncr, []string{"table-v1"}, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")()
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(2)
	probe := &scanProbe{}
	ts := gts.NewCoreScanTokenSource(probe, lang, src)
	gts.CcoreTestReset()
	tree, err := ccoreRouteParser(lang).ParseWithTokenSource(append([]byte(nil), src...), ts)
	if err != nil || tree == nil {
		t.Fatal(err)
	}
	tree.Release()
	if probe.next == 0 || gts.CcoreTestProviderScans() != 0 {
		t.Fatalf("equal bytes in another buffer: nexts %d scans %d", probe.next, gts.CcoreTestProviderScans())
	}
}

// The wrapper delegates to the fallback and never mints a second wrapper.
func TestCoreScanTokenSourceDelegates(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	if gts.NewCoreScanTokenSource(nil, lang, nil) != nil {
		t.Fatal("a nil fallback gave a source")
	}
	probe := &scanProbe{}
	ts := gts.NewCoreScanTokenSource(probe, lang, []byte("x"))
	ts.Next()
	ts.Next()
	if probe.next != 2 {
		t.Fatalf("Next reached the fallback %d times, want 2", probe.next)
	}
	ts.(interface{ Close() }).Close()
	if probe.closed != 1 {
		t.Fatalf("Close reached the fallback %d times, want 1", probe.closed)
	}
	if again := gts.NewCoreScanTokenSource(ts, lang, []byte("x")); again == ts {
		t.Fatal("a wrapper was reused as a wrapper of itself")
	}
}

// The registered entries pass the source they get to the parser as it is: an
// overridden factory on a LangEntry and on the highlighter. A plain stream is
// read; the trusted wrapper is served by the core.
func TestCoreScanTokenSourceThroughEntries(t *testing.T) {
	defer gts.CcoreTestCertifyProviders(ccoreModesIncr, []string{"table-v1"}, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")()
	base := grammars.DetectLanguageByName("json")
	if base == nil {
		t.Fatal("json is not registered")
	}
	lang := base.Language()
	src := ccoreJSONSource(3)
	want, err := gts.NewParser(lang).Parse(src)
	if err != nil || want == nil {
		t.Fatal(err)
	}
	defer want.Release()
	wantDigest := ccoreWalkDigest(want, lang)

	for _, variant := range []string{"stream", "trusted"} {
		t.Run(variant, func(t *testing.T) {
			rig := &scanRig{lang: lang, variant: variant}
			entry := *base
			entry.TokenSourceFactory = func(b []byte, l *gts.Language) gts.TokenSource { return rig.source(b) }
			served := func() int64 {
				_, f := gts.CcoreTestCounters()
				_, i := gts.CcoreTestIncr()
				return f + i
			}
			check := func(what string, tree *gts.Tree, wantServed int64, digest string) {
				t.Helper()
				if tree == nil {
					t.Fatalf("%s: no tree", what)
				}
				if variant == "trusted" {
					if rig.nexts() != 0 || served() != wantServed || gts.CcoreTestProviderScans() == 0 || ccoreWalkDigest(tree, lang) != digest {
						t.Errorf("%s: nexts %d served %d scans %d, want the core to serve %d", what, rig.nexts(), served(), gts.CcoreTestProviderScans(), wantServed)
					}
					return
				}
				if rig.nexts() == 0 || served() != wantServed || gts.CcoreTestProviderScans() != 0 || ccoreWalkDigest(tree, lang) == digest {
					t.Errorf("%s: nexts %d served %d scans %d, want the stream read on core stream seam without table-v1", what, rig.nexts(), served(), gts.CcoreTestProviderScans())
				}
			}

			gts.CcoreTestReset()
			tree, err := entry.Parse(src)
			if err != nil && variant == "trusted" {
				t.Fatal(err)
			}
			check("LangEntry.Parse", tree, 1, wantDigest)
			if tree != nil {
				tree.Release()
			}

			h, err := entry.NewHighlighter()
			if err != nil {
				t.Fatal(err)
			}
			gts.CcoreTestReset()
			rig.probes = nil
			_, first := h.HighlightIncremental(src, nil)
			check("Highlighter fresh", first, 1, wantDigest)
			if first == nil {
				return
			}
			defer first.Release()
			edited, e := ccoreInsert(src, 5, ' ')
			first.Edit(e)
			wantEdited, err := gts.NewParser(lang).Parse(edited)
			if err != nil || wantEdited == nil {
				t.Fatal(err)
			}
			defer wantEdited.Release()
			gts.CcoreTestReset()
			rig.probes = nil
			_, second := h.HighlightIncremental(edited, first)
			check("Highlighter incremental", second, 1, ccoreWalkDigest(wantEdited, lang))
			if second != nil && second != first {
				second.Release()
			}
		})
	}
}

const coreScanJavaSource = "class A {\n int x = 1;\n void f() { x++; }\n}\n"

func coreScanJavaCounts() (served, scans int64) {
	_, f := gts.CcoreTestCounters()
	_, i := gts.CcoreTestIncr()
	return f + i, gts.CcoreTestProviderScans()
}

// Java's registered factory, with a test grant for its blob: LangEntry.Parse and
// the incremental entry points are served by the core, the provider answers the
// scans, and the tree is the one Parser.Parse gives. The production certificate
// grants the same provider, and its tree equals the unwrapped Java source's.
func TestCoreScanJavaRegisteredFactory(t *testing.T) {
	entry := grammars.DetectLanguageByName("java")
	if entry == nil || entry.TokenSourceFactory == nil {
		t.Fatal("java has no registered token source factory")
	}
	lang := entry.Language()
	src := []byte(coreScanJavaSource)
	edited, edit := ccoreInsert(src, 10, ' ')
	checked := []string{"ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState"}

	// What the present engine gives for the real Java source, with no core involved.
	plain := gts.NewParser(lang)
	raw, err := plain.ParseWithTokenSource(src, mustJavaSource(t, src, lang))
	if err != nil || raw == nil {
		t.Fatal(err)
	}
	defer raw.Release()
	rawEdited, err := gts.NewParser(lang).ParseWithTokenSource(edited, mustJavaSource(t, edited, lang))
	if err != nil || rawEdited == nil {
		t.Fatal(err)
	}
	defer rawEdited.Release()

	t.Run("granted", func(t *testing.T) {
		// The test grant repeats the generated certificate's; the process default for the
		// candidate route keeps this subtest independent of that list.
		prev := gts.AdmissionCandidateRouteDefault()
		gts.SetAdmissionCandidateRouteDefault(true)
		defer gts.SetAdmissionCandidateRouteDefault(prev)
		defer gts.CcoreTestCertifyProviders(ccoreModesIncr, []string{"table-v1"}, checked...)()
		want, err := ccoreRouteParser(lang).Parse(src)
		if err != nil || want == nil {
			t.Fatal(err)
		}
		defer want.Release()
		gts.CcoreTestReset()
		tree, err := entry.Parse(src)
		if err != nil || tree == nil {
			t.Fatal(err)
		}
		defer tree.Release()
		served, scans := coreScanJavaCounts()
		if served != 1 || scans == 0 {
			decl, _ := gts.CcoreTestCounters()
			t.Fatalf("LangEntry.Parse: core serves %d, provider scans %d, want 1 and more than 0 (declines %v)", served, scans, decl)
		}
		if ccoreWalkDigest(tree, lang) != ccoreWalkDigest(want, lang) {
			t.Fatal("LangEntry.Parse differs from Parser.Parse on the same bytes")
		}

		// An edit through the token-source entry point.
		old, err := ccoreRouteParser(lang).Parse(src)
		if err != nil || old == nil {
			t.Fatal(err)
		}
		defer old.Release()
		old.Edit(edit)
		gts.CcoreTestReset()
		next, err := ccoreRouteParser(lang).ParseIncrementalWithTokenSource(edited, old, entry.TokenSourceFactory(edited, lang))
		if err != nil || next == nil {
			t.Fatal(err)
		}
		defer next.Release()
		if served, scans := coreScanJavaCounts(); served != 1 || scans == 0 {
			t.Fatalf("ParseIncrementalWithTokenSource: core serves %d, provider scans %d", served, scans)
		}
		wantEdited, _ := ccoreRouteParser(lang).Parse(edited)
		defer wantEdited.Release()
		if ccoreWalkDigest(next, lang) != ccoreWalkDigest(wantEdited, lang) {
			t.Fatal("incremental tree differs from Parser.Parse on the edited bytes")
		}

		// The same through the highlighter.
		h, err := entry.NewHighlighter()
		if err != nil {
			t.Fatal(err)
		}
		_, first := h.HighlightIncremental(src, nil)
		defer first.Release()
		first.Edit(edit)
		gts.CcoreTestReset()
		_, second := h.HighlightIncremental(edited, first)
		defer second.Release()
		if served, scans := coreScanJavaCounts(); served != 1 || scans == 0 {
			t.Fatalf("highlighter incremental: core serves %d, provider scans %d", served, scans)
		}
	})

	// The generated list grants table-v1 to Java's blob, so the registered factory is
	// served with no test certification. A record without the provider stays on the
	// present engine: TestCoreScanCAndCppWithoutAGrantAreUnchanged covers that rule.
	t.Run("production_certificate", func(t *testing.T) {
		gts.CcoreTestReset()
		tree, err := entry.Parse(src)
		if err != nil || tree == nil {
			t.Fatal(err)
		}
		defer tree.Release()
		if served, scans := coreScanJavaCounts(); served != 1 || scans == 0 {
			decl, _ := gts.CcoreTestCounters()
			t.Fatalf("production certificate: core serves %d, provider scans %d, want 1 and more than 0 (declines %v)", served, scans, decl)
		}
		if ccoreWalkDigest(tree, lang) != ccoreWalkDigest(raw, lang) {
			t.Fatal("the production route's tree differs from the unwrapped Java source's")
		}
	})
}

func mustJavaSource(t *testing.T, src []byte, lang *gts.Language) gts.TokenSource {
	t.Helper()
	ts, err := grammars.NewJavaTokenSource(src, lang)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

// The present engine sees the real Java source behind the wrapper: an
// end-of-file comment append is verified the same number of times, and gives the
// same tree, through the registered factory as through the unwrapped source.
func TestCoreScanJavaWrapperKeepsTheEOFExtraProof(t *testing.T) {
	lang := ccoreRouteLang(t, "java")
	source := []byte("class Main {\n int x = 2;\n}\n// ")
	edited := append(bytes.Clone(source), 'w')
	run := func(mk func([]byte) gts.TokenSource) (streams int, digest string) {
		factory := func(b []byte) (gts.TokenSource, error) { streams++; return mk(b), nil }
		p := gts.NewParser(lang)
		old, err := p.ParseWithTokenSourceFactory(source, factory)
		if err != nil || old == nil {
			t.Fatal(err)
		}
		defer old.Release()
		old.Edit(gts.InputEdit{StartByte: uint32(len(source)), OldEndByte: uint32(len(source)), NewEndByte: uint32(len(edited)),
			StartPoint: gts.Point{Row: 3, Column: 3}, OldEndPoint: gts.Point{Row: 3, Column: 3}, NewEndPoint: gts.Point{Row: 3, Column: 4}})
		streams = 0
		next, err := p.ParseIncrementalWithTokenSourceFactory(edited, old, factory)
		if err != nil || next == nil {
			t.Fatal(err)
		}
		defer next.Release()
		return streams, ccoreWalkDigest(next, lang)
	}
	wrapped, wd := run(func(b []byte) gts.TokenSource { return grammars.NewJavaTokenSourceOrEOF(b, lang) })
	rawStreams, rd := run(func(b []byte) gts.TokenSource { return mustJavaSource(t, b, lang) })
	if wrapped != rawStreams || wd != rd {
		t.Fatalf("wrapped: %d streams, raw: %d; trees equal %v", wrapped, rawStreams, wd == rd)
	}
}

// C and C++ mark their registered token source for the core scan provider, as
// Java does, and each follows its generated certificate. A record that lists the
// table-v1 provider has LangEntry.Parse served by the core, with the provider
// answering its scans and no decline. A record without it keeps LangEntry.Parse
// on the present engine and counts one provider_not_granted decline. A blob
// with no record keeps it on the present engine and counts nothing, as
// Parser.Parse counts nothing for such a blob. On this valid input the tree is
// the one the unwrapped source gives in every case.
func TestCoreScanCAndCppFollowTheirProviderGrants(t *testing.T) {
	for _, name := range []string{"c", "cpp"} {
		t.Run(name, func(t *testing.T) {
			entry := grammars.DetectLanguageByName(name)
			if entry == nil || entry.TokenSourceFactory == nil {
				t.Fatalf("%s has no registered token source factory", name)
			}
			lang := entry.Language()
			sha, _ := lang.GrammarBlobSHA256()
			cert, hasCert := certified.Blobs[sha]
			granted := hasCert && cert.HasProvider("table-v1")
			src := []byte("#include <stdio.h>\nint main(void) {\n  int x = 1;\n  return x + 2;\n}\n")
			raw, err := grammars.NewCTokenSource(src, lang)
			if err != nil {
				t.Fatal(err)
			}
			want, err := gts.NewParser(lang).ParseWithTokenSource(src, raw)
			if err != nil || want == nil {
				t.Fatal(err)
			}
			defer want.Release()
			gts.CcoreTestReset()
			got, err := entry.Parse(src)
			if err != nil || got == nil {
				t.Fatal(err)
			}
			defer got.Release()
			served, scans := coreScanJavaCounts()
			declines, _ := gts.CcoreTestCounters()
			switch {
			case granted:
				if served != 1 || scans == 0 || len(declines) != 0 {
					t.Fatalf("with the grant: core serves %d, provider scans %d, declines %v, want 1, some and none", served, scans, declines)
				}
			case hasCert:
				if served != 1 || scans != 0 || declines["provider_not_granted"] != 1 {
					t.Fatalf("without the grant: core serves %d, provider scans %d, declines %v, want 1 stream serve, 0 provider scans, and one provider_not_granted", served, scans, declines)
				}
			default:
				if served != 0 || scans != 0 || len(declines) != 0 {
					t.Fatalf("without a certificate: core serves %d, provider scans %d, declines %v, want none", served, scans, declines)
				}
			}
			if ccoreWalkDigest(got, lang) != ccoreWalkDigest(want, lang) {
				t.Fatal("LangEntry.Parse differs from the unwrapped source's tree")
			}
		})
	}
}

func TestCoreScanTokenSourceIncludedRanges(t *testing.T) {
	lang := ccoreRouteLang(t, "json")
	src := []byte("xx[1, 2, 3]yy")
	at := func(start, end uint32) gts.Range {
		return gts.Range{StartByte: start, EndByte: end,
			StartPoint: gts.Point{Column: start}, EndPoint: gts.Point{Column: end}}
	}
	before := []gts.Range{at(2, 11)}
	after := []gts.Range{at(2, 7), at(10, 11)}
	checked := []string{"ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState"}

	t.Run("granted", func(t *testing.T) {
		defer gts.CcoreTestCertifyProviders(ccoreModesIncr|certified.Ranges, []string{ccore.TableScanID}, checked...)()
		fp := ccoreRouteParser(lang)
		fp.SetIncludedRanges(after)
		want, err := fp.Parse(src)
		if err != nil || want == nil {
			t.Fatalf("built-in ranged parse: %v", err)
		}
		defer want.Release()
		for _, call := range scanCalls() {
			t.Run(call.name, func(t *testing.T) {
				p := ccoreRouteParser(lang)
				var old *gts.Tree
				if call.incr {
					initial := before
					if call.same {
						initial = after
					}
					p.SetIncludedRanges(initial)
					var err error
					old, err = p.Parse(src)
					if err != nil || old == nil {
						t.Fatalf("initial ranged parse: %v", err)
					}
					defer old.Release()
				}
				p.SetIncludedRanges(after)
				rig := &scanRig{lang: lang, variant: "trusted"}
				gts.CcoreTestReset()
				got, err := call.run(p, rig, src, old)
				if err != nil || got == nil {
					t.Fatalf("provider parse: %v", err)
				}
				defer got.Release()
				_, fresh := gts.CcoreTestCounters()
				_, incr := gts.CcoreTestIncr()
				scans := gts.CcoreTestProviderScans()
				if len(rig.probes) != 1 || rig.probes[0].closed != 1 || rig.nexts() != 0 {
					t.Fatalf("provider call used the fallback or failed to close it once: %+v", rig)
				}
				switch {
				case call.same && (fresh != 0 || incr != 0 || scans != 0),
					call.incr && !call.same && (fresh != 0 || incr != 1 || scans == 0),
					!call.incr && (fresh != 1 || incr != 0 || scans == 0):
					t.Fatalf("fresh=%d incremental=%d provider scans=%d", fresh, incr, scans)
				}
				if got.ParseRuntime().ExpectedEOFByte != 11 || ccoreWalkDigest(got, lang) != ccoreWalkDigest(want, lang) {
					t.Fatal("provider tree differs from the built-in ranged DFA")
				}
			})
		}
	})

	for _, control := range []struct {
		name       string
		variant    string
		modes      uint8
		grants     []string
		wantServed int64
	}{
		{"missing range grant", "trusted", ccoreModesIncr, []string{ccore.TableScanID}, 0},
		{"missing provider grant", "trusted", ccoreModesIncr | certified.Ranges, nil, 1},
		{"ordinary source", "stream", ccoreModesIncr | certified.Ranges, []string{ccore.TableScanID}, 1},
	} {
		t.Run(control.name, func(t *testing.T) {
			if control.modes&certified.Ranges == 0 {
				// The control needs a blob without the range grant. The shipped
				// certificate of JSON carries it, so clear the bit for this run.
				blob, _ := lang.GrammarBlobSHA256()
				previous, present := certified.Blobs[blob]
				cleared := previous
				cleared.Modes &^= certified.Ranges
				certified.Blobs[blob] = cleared
				defer func() {
					if present {
						certified.Blobs[blob] = previous
					} else {
						delete(certified.Blobs, blob)
					}
				}()
			}
			defer gts.CcoreTestCertifyProviders(control.modes, control.grants, checked...)()
			p := ccoreRouteParser(lang)
			p.SetIncludedRanges(after)
			rig := &scanRig{lang: lang, variant: control.variant}
			gts.CcoreTestReset()
			got, _ := p.ParseWithTokenSource(src, rig.source(src))
			if got != nil {
				defer got.Release()
			}
			if served, scans := coreScanJavaCounts(); rig.nexts() == 0 || served != control.wantServed || scans != 0 || rig.probes[0].closed != 1 {
				t.Fatalf("nexts=%d closed=%d served=%d (want %d) provider scans=%d", rig.nexts(), rig.probes[0].closed, served, control.wantServed, scans)
			}
		})
	}
}

func TestCcoreShortcutPolicyKeepsFirstForestEditNative(t *testing.T) {
	defer gts.CcoreTestViewsOn(true, false)()
	lang := grammars.DetectLanguageByName("nix").Language()
	blob, ok := lang.GrammarBlobSHA256()
	if !ok {
		t.Fatal("Nix has no embedded grammar identity")
	}
	config, err := bind.ConfigHash(lang)
	if err != nil {
		t.Fatal(err)
	}
	previous, present := certified.Blobs[blob]
	t.Cleanup(func() {
		if present {
			certified.Blobs[blob] = previous
		} else {
			delete(certified.Blobs, blob)
		}
	})
	base := certified.Cert{
		Modes:   certified.Fresh | certified.Recover | certified.Scan | certified.Incr | certified.Forest,
		Scanner: fmt.Sprintf("%T", lang.ExternalScanner),
		Config:  config,
		Checked: []string{"ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState"},
	}
	shortcutReparses := func() int64 {
		_, _, counters := gts.CcoreTestViewCounters()
		return counters["shortcut_reparses"]
	}
	src := []byte("{ a = 42; }")
	const at = 7
	edited, edit := ccoreReplace(src, at, '3')
	for _, test := range []struct {
		name      string
		policy    certified.ShortcutPolicy
		shortcuts int64
	}{
		{"historical forest policy", certified.ShortcutDefault, 0},
		{"explicit ordinary policy", certified.ShortcutOrdinary, 0},
		{"explicit token-stable policy", certified.ShortcutTokenStable, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			cert := base
			cert.Shortcut = test.policy
			certified.Blobs[blob] = cert
			// Other tests may have cached the miss before this temporary certificate.
			parser := ccoreRouteParser(lang)
			old, ok := parser.ParseForestExperimental(src)
			if old != nil {
				defer old.Release()
			}
			if !ok || old == nil || !old.UsedForestFastPath() || !gts.CcoreTestFromCore(old) {
				t.Fatal("fresh input did not produce a native forest tree")
			}
			old.Edit(edit)
			_, _, previousIncremental := bind.RouteCounters()
			previousShortcuts := shortcutReparses()
			updated, err := parser.ParseIncremental(edited, old)
			if updated != nil && updated != old {
				defer updated.Release()
			}
			_, _, incremental := bind.RouteCounters()
			if err != nil || updated == nil || !gts.CcoreTestFromCore(updated) || incremental-previousIncremental != 1 {
				t.Fatalf("first edit did not reuse native forest backing: %v", err)
			}
			if got := shortcutReparses() - previousShortcuts; got != test.shortcuts {
				t.Fatalf("first edit used %d shortcuts, want %d", got, test.shortcuts)
			}
			fresh, err := parser.ParseStrict(edited)
			if err != nil || fresh == nil {
				t.Fatalf("fresh edit control: %v", err)
			}
			defer fresh.Release()
			hash, count := bind.CompactRecords(updated, nil)
			freshHash, freshCount := bind.CompactRecords(fresh, nil)
			if count == 0 || count != freshCount || hash != freshHash {
				t.Fatalf("first edit raw records: got %x/%d, want %x/%d", hash, count, freshHash, freshCount)
			}
		})
	}
}

// Under the test's own certificate the core route keeps the whole
// `if consteval` input, as pinned C does (issue #1633).
// cgo_harness/ccore_cpp_consteval_c_test.go checks the same inputs against C.
func TestCcoreCppConstevalKeepsLaterDefinitions(t *testing.T) {
	defer ccoreCertifyAll()()
	lang := ccoreRouteLang(t, "cpp")
	const ce = "constexpr int ce(int x) {\n    if consteval {\n        return 1;\n    } else {\n        return x;\n    }\n}\n"
	for _, c := range []struct {
		name, src, want string
	}{
		{"if_consteval", "void f() { if consteval { } }",
			"(translation_unit (function_definition (primitive_type) (function_declarator (identifier) (parameter_list)) (compound_statement (ERROR) (consteval_block_declaration (compound_statement)))))"},
		{"if_not_consteval", "void f() { if !consteval { } }",
			"(translation_unit (function_definition (primitive_type) (function_declarator (identifier) (parameter_list)) (compound_statement (ERROR) (consteval_block_declaration (compound_statement)))))"},
		{"bracket_then_bar", "[c]|",
			"(translation_unit (ERROR (structured_binding_declarator (identifier))))"},
		{"definitions_after_consteval", "void before() {}\n" + ce + "void after1() { f(); }\nvoid after2() {}\n",
			"(translation_unit (function_definition (primitive_type) (function_declarator (identifier) (parameter_list)) (compound_statement)) (function_definition (type_qualifier) (primitive_type) (function_declarator (identifier) (parameter_list (parameter_declaration (primitive_type) (identifier)))) (compound_statement (ERROR (consteval_block_declaration (compound_statement (return_statement (number_literal)))) (compound_literal_expression (type_identifier) (initializer_list (identifier) (ERROR (identifier))))))) (function_definition (primitive_type) (function_declarator (identifier) (parameter_list)) (compound_statement (expression_statement (call_expression (identifier) (argument_list))))) (function_definition (primitive_type) (function_declarator (identifier) (parameter_list)) (compound_statement)))"},
	} {
		t.Run(c.name, func(t *testing.T) {
			gts.CcoreTestReset()
			p := ccoreRouteParser(lang)
			tree, err := p.Parse([]byte(c.src))
			if err != nil || tree == nil {
				t.Fatalf("Parse: %v", err)
			}
			defer tree.Release()
			if !gts.CcoreTestFromCore(tree) {
				decl, _ := gts.CcoreTestCounters()
				t.Fatalf("the core did not serve the parse; declines %v", decl)
			}
			if got := tree.ParseStopReason(); got != gts.ParseStopAccepted {
				t.Fatalf("stop reason %v, want accepted", got)
			}
			if end := tree.RootNode().EndByte(); int(end) != len(c.src) {
				t.Fatalf("root ends at %d of %d", end, len(c.src))
			}
			if !tree.RootNode().HasError() {
				t.Fatal("HasError is false; the grammar has no rule for this input and C reports an error")
			}
			if got := ccoreSExpr(tree, lang); got != c.want {
				t.Fatalf("tree\n got %s\nwant %s", got, c.want)
			}
		})
	}
}

// A parser whose only observer is the logger is served by the core, which feeds the
// logger with its copy of C's log lines (C ts_parser_set_logger). The tree equals
// the tree of a parser without a logger, and a later request of the same pooled
// core parser sends nothing to the old logger.
func TestCcoreServesLoggerObserver(t *testing.T) {
	defer gts.CcoreTestCertify(ccoreModesIncr, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")()
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(20)
	plain, err := ccoreRouteParser(lang).Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Release()

	var lines []string
	var lexLines int
	p := ccoreRouteParser(lang)
	p.SetLogger(func(kind gts.ParserLogType, msg string) {
		lines = append(lines, msg)
		if kind == gts.ParserLogLex {
			lexLines++
		}
	})
	gts.CcoreTestReset()
	tree, err := p.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	decl, fresh := gts.CcoreTestCounters()
	if fresh != 1 || len(decl) != 0 {
		t.Fatalf("core served %d fresh parses, declines %v; want one served and no decline", fresh, decl)
	}
	if len(lines) == 0 || lexLines == 0 || lexLines == len(lines) {
		t.Fatalf("logger got %d lines, %d of them lex lines; want both kinds", len(lines), lexLines)
	}
	if ccoreWalkDigest(tree, lang) != ccoreWalkDigest(plain, lang) {
		t.Fatal("the logged parse differs from the parse without a logger")
	}

	// The logger is removed from the pooled core parser when the request ends.
	n := len(lines)
	p.SetLogger(nil)
	other, err := p.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	other.Release()
	if len(lines) != n {
		t.Fatalf("a later parse without a logger sent %d more lines", len(lines)-n)
	}

	// GLR trace (deprecated no-op on core), ambiguity profile (read-only hook),
	// and GOT_PARSE_PROGRESS=1 are all served by the core without falling back.
	for name, set := range map[string]func(*gts.Parser){
		"glr trace":         func(p *gts.Parser) { p.SetGLRTrace(true) },
		"ambiguity profile": func(p *gts.Parser) { p.SetAmbiguityProfile(gts.NewAmbiguityProfile()) },
	} {
		q := ccoreRouteParser(lang)
		set(q)
		gts.CcoreTestReset()
		t2, err := q.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		decl2, fresh2 := gts.CcoreTestCounters()
		if fresh2 != 1 || len(decl2) != 0 || !gts.CcoreTestFromCore(t2) {
			t2.Release()
			t.Fatalf("%s: core served %d declines %v fromCore %t; want core served", name, fresh2, decl2, gts.CcoreTestFromCore(t2))
		}
		if ccoreWalkDigest(t2, lang) != ccoreWalkDigest(plain, lang) {
			t2.Release()
			t.Fatalf("%s: observed parse differs from plain parse", name)
		}
		t2.Release()
	}

	// Verify GOT_PARSE_PROGRESS=1 also stays on the core.
	t.Run("GOT_PARSE_PROGRESS stays on core", func(t *testing.T) {
		t.Setenv("GOT_PARSE_PROGRESS", "1")
		gts.ResetParseEnvConfigCacheForTests()
		defer gts.ResetParseEnvConfigCacheForTests()
		q := ccoreRouteParser(lang)
		gts.CcoreTestReset()
		t2, err := q.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		defer t2.Release()
		if decl2, fresh2 := gts.CcoreTestCounters(); fresh2 != 1 || len(decl2) != 0 || !gts.CcoreTestFromCore(t2) {
			t.Fatalf("GOT_PARSE_PROGRESS=1: served=%d declines=%v fromCore=%t; want core served", fresh2, decl2, gts.CcoreTestFromCore(t2))
		}
	})

	// Verify SetAmbiguityProfile receives real core fork/merge counts on an
	// ambiguous certified grammar, and that a pooled core parser drops the
	// observer once the request ends.
	cLang := ccoreRouteLang(t, "c")
	cSrc := []byte("int f(void) { T *x; return (a)(b); }\n")
	prof := gts.NewAmbiguityProfile()
	cp := ccoreRouteParser(cLang)
	cp.SetAmbiguityProfile(prof)
	gts.CcoreTestReset()
	cTree, err := cp.Parse(cSrc)
	if err != nil {
		t.Fatal(err)
	}
	cTree.Release()
	if declC, freshC := gts.CcoreTestCounters(); freshC != 1 || len(declC) != 0 {
		t.Fatalf("c ambiguity profile: served=%d declines=%v; want core served", freshC, declC)
	}
	top := prof.SnapshotTop(10)
	var forks uint64
	for _, row := range top {
		forks += row.Forks
	}
	if len(top) == 0 || forks == 0 {
		t.Fatalf("c ambiguity profile recorded %d buckets / %d forks; want > 0", len(top), forks)
	}
	beforeHits := top[0].Hits
	cp.SetAmbiguityProfile(nil)
	cTree2, err := cp.Parse(cSrc)
	if err != nil {
		t.Fatal(err)
	}
	cTree2.Release()
	if afterTop := prof.SnapshotTop(10); len(afterTop) != len(top) || afterTop[0].Hits != beforeHits {
		t.Fatalf("pooled core parser leaked ambiguity observer: hits %d -> %d", beforeHits, afterTop[0].Hits)
	}
}

// A step with a field waits for a later sibling only if C's cursor says one can fill the
// same field (can_have_later_siblings_with_this_field, C/tree_cursor.c:506-621, used at
// C/query.c:4296-4300). In Scala's `import a.b.c` the path identifiers sit in hidden
// wrapper nodes that each name the field once, so pinned C matches the first identifier of
// an import and no other. The route matched every identifier.
func TestCcoreQueryFieldStepWaitsOnlyWhereCursorAllows(t *testing.T) {
	defer gts.CcoreTestCertify(ccoreModesIncr, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")()
	lang := ccoreRouteLang(t, "scala")
	src := []byte("package p\n\nimport scala.annotation.nowarn\nimport scala.collection.convert.JavaConverters\n")
	gts.CcoreTestReset()
	tree, err := ccoreRouteParser(lang).Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	if decl, fresh := gts.CcoreTestCounters(); fresh != 1 || len(decl) != 0 {
		t.Fatalf("the core did not serve the parse: served %d, declines %v", fresh, decl)
	}
	q, err := gts.NewQuery("(import_declaration path: (identifier) @namespace)", lang)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	cursor := q.Exec(tree.RootNode(), lang, src)
	for {
		m, ok := cursor.NextMatch()
		if !ok {
			break
		}
		for _, c := range m.Captures {
			got = append(got, fmt.Sprintf("%s:%d-%d", c.Node.Text(src), c.Node.StartByte(), c.Node.EndByte()))
		}
	}
	// Pinned C 0.27.1 gives the first identifier of each import, nothing else.
	want := []string{"scala:18-23", "scala:49-54"}
	if !slices.Equal(got, want) {
		t.Fatalf("streaming cursor: captures %v, want %v", got, want)
	}
	// The non-streaming matcher (the one the highlighter runs) follows the same rule.
	var all []string
	for _, m := range q.Execute(tree) {
		for _, c := range m.Captures {
			all = append(all, fmt.Sprintf("%s:%d-%d", c.Node.Text(src), c.Node.StartByte(), c.Node.EndByte()))
		}
	}
	if !slices.Equal(all, want) {
		t.Fatalf("Execute: captures %v, want %v", all, want)
	}
}

// The progress callback is C's (TSParseOptions.progress_callback): the core calls it about
// every 100 operations with the byte offset and the error flag, and a true answer stops
// the parse as a raised cancellation flag does, with the callback not called again.
func TestCcoreProgressCallback(t *testing.T) {
	defer gts.CcoreTestCertify(ccoreModesIncr, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")()
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(400)

	t.Run("served by the core, never stops", func(t *testing.T) {
		var calls int
		var maxOff uint32
		p := ccoreRouteParser(lang)
		p.SetProgressCallback(func(s gts.ParseState) bool {
			calls++
			if s.CurrentByteOffset > maxOff {
				maxOff = s.CurrentByteOffset
			}
			if s.HasError {
				t.Error("clean source reported HasError")
			}
			return false
		})
		gts.CcoreTestReset()
		tree, err := p.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		defer tree.Release()
		decl, fresh := gts.CcoreTestCounters()
		if fresh != 1 || len(decl) != 0 {
			t.Fatalf("core served %d, declines %v; want one served", fresh, decl)
		}
		if calls < 5 || maxOff == 0 || int(maxOff) > len(src) {
			t.Fatalf("callback calls=%d max offset=%d of %d bytes", calls, maxOff, len(src))
		}
		if tree.ParseStopReason() != gts.ParseStopAccepted {
			t.Fatalf("stop reason %q", tree.ParseStopReason())
		}
	})

	t.Run("a true answer stops the parse", func(t *testing.T) {
		var calls int
		p := ccoreRouteParser(lang)
		p.SetProgressCallback(func(gts.ParseState) bool { calls++; return calls == 2 })
		gts.CcoreTestReset()
		tree, err := p.Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		defer tree.Release()
		if calls != 2 {
			t.Fatalf("callback called %d times; want exactly 2 (no call after the true answer, none on the rerun)", calls)
		}
		if tree.ParseStopReason() != gts.ParseStopCancelled || !tree.ParseStoppedEarly() {
			t.Fatalf("stop reason %q early=%t; want cancelled", tree.ParseStopReason(), tree.ParseStoppedEarly())
		}
		decl, served := gts.CcoreTestCounters()
		if served != 1 || len(decl) != 0 || !gts.CcoreTestFromCore(tree) {
			t.Fatalf("served=%d declines=%v fromCore=%t; want core-served stop with no declines", served, decl, gts.CcoreTestFromCore(tree))
		}
		if root := tree.RootNode(); root == nil || !root.IsError() || !root.HasError() || root.EndByte() != 0 {
			t.Fatalf("stopped tree root = %v; want empty ERROR root", root)
		}
		strict, serr := ccoreRouteParserWithProgress(lang, func(gts.ParseState) bool { return true }).ParseStrict(src)
		if strict != nil {
			defer strict.Release()
		}
		if serr == nil {
			t.Fatal("ParseStrict did not report the stop")
		}
	})

	t.Run("HasError follows C", func(t *testing.T) {
		// A stray closer before the long array forces recovery early enough
		// for later progress callbacks to report the error.
		bad := append([]byte("}\n"), src...)
		seen := false
		p := ccoreRouteParser(lang)
		p.SetProgressCallback(func(s gts.ParseState) bool { seen = seen || s.HasError; return false })
		tree, err := p.Parse(bad)
		if err != nil {
			t.Fatal(err)
		}
		defer tree.Release()
		if !gts.CcoreTestFromCore(tree) {
			t.Fatal("the Go core did not serve the error-tree witness")
		}
		if !tree.RootNode().HasError() {
			t.Fatal("the damaged source parsed clean")
		}
		if !seen {
			t.Fatal("no callback reported HasError for a source with errors")
		}
	})
}

func TestCcoreServesParseStopsDirectly(t *testing.T) {
	defer gts.CcoreTestCertify(ccoreModesIncr, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")()
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(400)

	cases := []struct {
		name  string
		setup func(*gts.Parser)
		want  gts.ParseStopReason
	}{
		{
			name: "cancelled before start",
			setup: func(p *gts.Parser) {
				flag := uint32(1)
				p.SetCancellationFlag(&flag)
			},
			want: gts.ParseStopCancelled,
		},
		{
			name: "memory budget 1B",
			setup: func(p *gts.Parser) {
				p.SetMemoryBudgetBytes(1)
			},
			want: gts.ParseStopMemoryBudget,
		},
		{
			name: "timeout 1us",
			setup: func(p *gts.Parser) {
				p.SetTimeoutMicros(1)
			},
			want: gts.ParseStopTimeout,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := src
			if tc.want == gts.ParseStopTimeout {
				in = ccoreJSONSource(5000)
			}
			p := ccoreRouteParser(lang)
			tc.setup(p)
			gts.CcoreTestReset()
			tree, err := p.Parse(in)
			if err != nil || tree == nil {
				t.Fatalf("Parse: tree=%v err=%v", tree, err)
			}
			defer tree.Release()
			decl, served := gts.CcoreTestCounters()
			if served != 1 || len(decl) != 0 || !gts.CcoreTestFromCore(tree) {
				t.Fatalf("served=%d declines=%v fromCore=%t; want core-served stop", served, decl, gts.CcoreTestFromCore(tree))
			}
			if tree.ParseStopReason() != tc.want || !tree.ParseStoppedEarly() {
				t.Fatalf("stop=%q early=%t, want %q", tree.ParseStopReason(), tree.ParseStoppedEarly(), tc.want)
			}
			root := tree.RootNode()
			if root == nil || !root.IsError() || !root.HasError() || root.StartByte() != 0 || root.EndByte() != 0 || root.ChildCount() != 0 {
				t.Fatalf("root=%v, want empty childless ERROR root", root)
			}
			if _, rows := bind.CompactRecords(tree, io.Discard); rows != 1 {
				t.Fatalf("CompactRecords rows = %d, want 1", rows)
			}
			// Copy and Edit stay safe on the stopped tree.
			cp := tree.Copy()
			if cp == nil || cp.ParseStopReason() != tc.want || !gts.CcoreTestFromCore(cp) {
				t.Fatalf("Copy() lost stopped core state: %v", cp)
			}
			cp.Edit(gts.InputEdit{StartByte: 0, OldEndByte: 0, NewEndByte: 1})
			cp.Release()

			// ParseStrict wraps the core-served stop in ParseStoppedEarlyError.
			sp := ccoreRouteParser(lang)
			tc.setup(sp)
			strictTree, serr := sp.ParseStrict(in)
			if strictTree == nil {
				t.Fatal("ParseStrict returned nil tree")
			}
			defer strictTree.Release()
			var stoppedErr *gts.ParseStoppedEarlyError
			if !errors.As(serr, &stoppedErr) || stoppedErr.Reason != tc.want {
				t.Fatalf("ParseStrict err = %v, want %q", serr, tc.want)
			}
		})
	}

	// Clearing cancellation and reparsing unchanged source must not return the
	// prior stopped tree: it parses fresh on the core and accepts.
	flag := uint32(1)
	p := ccoreRouteParser(lang)
	p.SetCancellationFlag(&flag)
	stoppedTree, err := p.Parse(src)
	if err != nil || stoppedTree == nil || stoppedTree.ParseStopReason() != gts.ParseStopCancelled {
		t.Fatalf("initial cancelled parse: tree=%v err=%v", stoppedTree, err)
	}
	defer stoppedTree.Release()
	flag = 0
	gts.CcoreTestReset()
	recovered, err := p.ParseIncremental(src, stoppedTree)
	if err != nil || recovered == nil {
		t.Fatalf("ParseIncremental after clearing cancel: tree=%v err=%v", recovered, err)
	}
	defer recovered.Release()
	if recovered == stoppedTree || recovered.ParseStopReason() != gts.ParseStopAccepted || recovered.RootNode().HasError() {
		t.Fatalf("ParseIncremental after clearing cancel returned stop=%q hasError=%t", recovered.ParseStopReason(), recovered.RootNode().HasError())
	}
	if decl, served := gts.CcoreTestCounters(); served != 1 || len(decl) != 0 {
		t.Fatalf("recovery reparse: served=%d declines=%v; want core fresh parse", served, decl)
	}
}

func TestCcoreServesParseWorkLimits(t *testing.T) {
	defer gts.CcoreTestCertify(ccoreModesIncr, "ImmediateTokens", "ZeroWidthTokens", "LayoutFallbackLexState", "AfterWhitespaceLexState")()
	lang := ccoreRouteLang(t, "json")
	src := ccoreJSONSource(100)

	plain, err := ccoreRouteParser(lang).Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Release()

	// Generous limits accept cleanly on the core and echo the configured caps.
	high := gts.ParseWorkLimits{IterationLimit: 1 << 20, StackDepthLimit: 1 << 20, NodeLimit: 1 << 20}
	p := ccoreRouteParser(lang)
	p.SetParseWorkLimits(high)
	gts.CcoreTestReset()
	tr, err := p.Parse(src)
	if err != nil || tr == nil {
		t.Fatalf("high limits Parse: tree=%v err=%v", tr, err)
	}
	defer tr.Release()
	if decl, served := gts.CcoreTestCounters(); served != 1 || len(decl) != 0 || !gts.CcoreTestFromCore(tr) {
		t.Fatalf("high limits: served=%d declines=%v fromCore=%t", served, decl, gts.CcoreTestFromCore(tr))
	}
	if rt := tr.ParseRuntime(); rt.StopReason != gts.ParseStopAccepted || rt.IterationLimit != high.IterationLimit || rt.StackDepthLimit != high.StackDepthLimit || rt.NodeLimit != high.NodeLimit {
		t.Fatalf("high limits runtime: %+v", rt)
	}
	if ccoreWalkDigest(tr, lang) != ccoreWalkDigest(plain, lang) {
		t.Fatal("high limits tree differs from plain parse")
	}

	// IterationLimit and NodeLimit trip deterministically on the core.
	for _, tc := range []struct {
		name   string
		limits gts.ParseWorkLimits
		want   gts.ParseStopReason
	}{
		{"iteration limit", gts.ParseWorkLimits{IterationLimit: 5}, gts.ParseStopIterationLimit},
		{"node limit", gts.ParseWorkLimits{NodeLimit: 5}, gts.ParseStopNodeLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := ccoreRouteParser(lang)
			q.SetParseWorkLimits(tc.limits)
			gts.CcoreTestReset()
			stopped, err := q.Parse(src)
			if err != nil || stopped == nil {
				t.Fatalf("Parse: tree=%v err=%v", stopped, err)
			}
			defer stopped.Release()
			if decl, served := gts.CcoreTestCounters(); served != 1 || len(decl) != 0 || !gts.CcoreTestFromCore(stopped) {
				t.Fatalf("served=%d declines=%v fromCore=%t", served, decl, gts.CcoreTestFromCore(stopped))
			}
			if stopped.ParseStopReason() != tc.want || !stopped.ParseStoppedEarly() {
				t.Fatalf("stop=%q early=%t, want %q", stopped.ParseStopReason(), stopped.ParseStoppedEarly(), tc.want)
			}
			if root := stopped.RootNode(); root == nil || !root.IsError() || !root.HasError() || root.EndByte() != 0 {
				t.Fatalf("stopped root = %v, want empty ERROR root", root)
			}
			if _, rows := bind.CompactRecords(stopped, io.Discard); rows != 1 {
				t.Fatalf("CompactRecords rows = %d, want 1", rows)
			}
			strictTree, serr := q.ParseStrict(src)
			if strictTree != nil {
				defer strictTree.Release()
			}
			var se *gts.ParseStoppedEarlyError
			if !errors.As(serr, &se) || se.Reason != tc.want {
				t.Fatalf("ParseStrict err = %v, want %q", serr, tc.want)
			}
		})
	}

	// StackDepthLimit is a deprecated no-op on certified grammars served by the core.
	dp := ccoreRouteParser(lang)
	dp.SetParseWorkLimits(gts.ParseWorkLimits{StackDepthLimit: 1})
	gts.CcoreTestReset()
	depthTree, err := dp.Parse(src)
	if err != nil || depthTree == nil {
		t.Fatalf("depth limit Parse: %v", err)
	}
	defer depthTree.Release()
	if decl, served := gts.CcoreTestCounters(); served != 1 || len(decl) != 0 || depthTree.ParseStopReason() != gts.ParseStopAccepted {
		t.Fatalf("depth limit on core: served=%d declines=%v stop=%q; want core accepted", served, decl, depthTree.ParseStopReason())
	}

	// Clearing work limits restores normal parsing and pooled core parsers keep no prior caps.
	p.SetParseWorkLimits(gts.ParseWorkLimits{})
	clean, err := p.Parse(src)
	if err != nil || clean == nil || clean.ParseStopReason() != gts.ParseStopAccepted {
		t.Fatalf("after clearing limits: tree=%v err=%v", clean, err)
	}
	clean.Release()
}

func ccoreRouteParserWithProgress(lang *gts.Language, cb func(gts.ParseState) bool) *gts.Parser {
	p := ccoreRouteParser(lang)
	p.SetProgressCallback(cb)
	return p
}

// On a grammar the core does not serve, the callback is polled by the present engine.
func TestProgressCallbackPresentEngine(t *testing.T) {
	lang := ccoreRouteLang(t, "lua")
	src := []byte(strings.Repeat("local x = 1\n", 600))
	var calls int
	p := gts.NewParser(lang)
	p.SetProgressCallback(func(gts.ParseState) bool { calls++; return calls == 2 })
	tree, err := p.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	if calls != 2 || tree.ParseStopReason() != gts.ParseStopCancelled {
		t.Fatalf("calls=%d stop=%q; want 2 calls and a cancelled parse", calls, tree.ParseStopReason())
	}
}

func TestProgressCallbackLegacyForest(t *testing.T) {
	lang := ccoreRouteLang(t, "go")
	src := []byte("package p\n" + strings.Repeat("var x = 1\n", 550))
	for _, tc := range []struct {
		name string
		stop bool
	}{{name: "complete"}, {name: "cancel", stop: true}} {
		t.Run(tc.name, func(t *testing.T) {
			p := gts.NewParser(lang)
			p.SetAdmissionCandidateRoute(false)
			var calls int
			var maxOffset uint32
			p.SetProgressCallback(func(state gts.ParseState) bool {
				calls++
				maxOffset = max(maxOffset, state.CurrentByteOffset)
				return tc.stop
			})
			tree, ok := p.ParseForestExperimental(src)
			if tree != nil {
				defer tree.Release()
			}
			if tc.stop {
				if calls != 1 || ok || tree != nil {
					t.Fatalf("calls=%d accepted=%t tree=%t, want one call and a cancelled attempt", calls, ok, tree != nil)
				}
				return
			}
			if !ok || tree == nil || gts.CcoreTestFromCore(tree) {
				t.Fatal("the legacy forest did not serve the witness")
			}
			if calls < 2 || maxOffset == 0 || maxOffset > uint32(len(src)) {
				t.Fatalf("calls=%d max offset=%d of %d bytes", calls, maxOffset, len(src))
			}
		})
	}
}

type streamSliceSource struct {
	tokens     []gts.Token
	eof        gts.Token
	idx        int
	nexts      int
	closes     int
	statesSeen []gts.StateID
	glrSeen    int
	repeatLast bool // misbehaving stream: keep returning tokens[len-1] forever
}

func (s *streamSliceSource) Next() gts.Token {
	s.nexts++
	if s.idx < len(s.tokens) {
		tok := s.tokens[s.idx]
		if !(s.repeatLast && s.idx == len(s.tokens)-1) {
			s.idx++
		}
		return tok
	}
	return s.eof
}

func (s *streamSliceSource) Close() { s.closes++ }

func (s *streamSliceSource) SetParserState(st gts.StateID) {
	s.statesSeen = append(s.statesSeen, st)
}

func (s *streamSliceSource) SetGLRStates(_ []gts.StateID) {
	s.glrSeen++
}

func runStreamWithTimeout(t *testing.T, timeout time.Duration, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatalf("stream TokenSource parse timed out after %v", timeout)
	}
}

// TestCcoreStreamTokenSourceEdgeCases covers PR-RC-3 ordinary caller
// TokenSource routing on internal/ccore with strict timeouts: empty input,
// no final newline, GLR ambiguity via GoTokenSource, invalid lookahead / error
// recovery, misbehaving zero-width/backwards/reversed/out-of-bounds streams,
// Missing and NoLookahead tokens, incremental edit (core:fresh + 0-alloc
// unchanged fast path), Close-once across all entry points, SetParserState,
// and included ranges.
func TestCcoreStreamTokenSourceEdgeCases(t *testing.T) {
	jsonLang := ccoreRouteLang(t, "json")
	sym := func(lang *gts.Language, name string) gts.Symbol {
		t.Helper()
		s, ok := lang.SymbolByName(name)
		if !ok {
			t.Fatalf("symbol %q not found in %s", name, lang.Name)
		}
		return s
	}

	t.Run("empty_input_and_empty_stream", func(t *testing.T) {
		runStreamWithTimeout(t, 2*time.Second, func() {
			for _, langName := range []string{"json", "python", "go"} {
				lang := ccoreRouteLang(t, langName)
				ts := &streamSliceSource{}
				gts.CcoreTestReset()
				tree, err := gts.NewParser(lang).ParseWithTokenSourceStrict([]byte(""), ts)
				if err != nil || tree == nil {
					t.Fatalf("%s empty input: tree=%v err=%v", langName, tree, err)
				}
				defer tree.Release()
				served, scans := coreScanJavaCounts()
				if served != 1 || scans != 0 || ts.nexts == 0 || ts.closes != 1 {
					t.Fatalf("%s empty: served=%d scans=%d nexts=%d closes=%d", langName, served, scans, ts.nexts, ts.closes)
				}
				if !gts.CcoreTestFromCore(tree) {
					t.Fatalf("%s empty: tree not backed by core", langName)
				}
				if tree.ParseStopReason() != gts.ParseStopAccepted {
					t.Fatalf("%s empty: stop=%q, want accepted", langName, tree.ParseStopReason())
				}
			}
		})
	})

	t.Run("no_final_newline_and_state_callbacks", func(t *testing.T) {
		runStreamWithTimeout(t, 2*time.Second, func() {
			src := []byte("[1,2]")
			ts := &streamSliceSource{
				tokens: []gts.Token{
					{Symbol: sym(jsonLang, "["), StartByte: 0, EndByte: 1},
					{Symbol: sym(jsonLang, "number"), StartByte: 1, EndByte: 2},
					{Symbol: sym(jsonLang, ","), StartByte: 2, EndByte: 3},
					{Symbol: sym(jsonLang, "number"), StartByte: 3, EndByte: 4},
					{Symbol: sym(jsonLang, "]"), StartByte: 4, EndByte: 5},
				},
				eof: gts.Token{Symbol: 0, StartByte: 5, EndByte: 5},
			}
			gts.CcoreTestReset()
			tree, err := gts.NewParser(jsonLang).ParseWithTokenSourceStrict(src, ts)
			if err != nil || tree == nil {
				t.Fatalf("ParseWithTokenSourceStrict: %v", err)
			}
			defer tree.Release()
			served, scans := coreScanJavaCounts()
			if served != 1 || scans != 0 || ts.nexts == 0 || ts.closes != 1 || len(ts.statesSeen) == 0 {
				t.Fatalf("served=%d scans=%d nexts=%d closes=%d states=%d", served, scans, ts.nexts, ts.closes, len(ts.statesSeen))
			}
			want, err := gts.NewParser(jsonLang).ParseStrict(src)
			if err != nil || want == nil {
				t.Fatal(err)
			}
			defer want.Release()
			if ccoreWalkDigest(tree, jsonLang) != ccoreWalkDigest(want, jsonLang) {
				t.Fatalf("tree differs from DFA: got %s, want %s", tree.RootNode().SExpr(jsonLang), want.RootNode().SExpr(jsonLang))
			}
		})
	})

	t.Run("glr_ambiguity_go_token_source_and_no_final_newline", func(t *testing.T) {
		runStreamWithTimeout(t, 2*time.Second, func() {
			goLang := ccoreRouteLang(t, "go")
			src := []byte("package p\nfunc f() { _ = Foo[int](Foo[int](a)) }") // no final newline, GLR generic call
			ts, err := grammars.NewGoTokenSource(src, goLang)
			if err != nil {
				t.Fatal(err)
			}
			gts.CcoreTestReset()
			tree, err := gts.NewParser(goLang).ParseWithTokenSourceStrict(src, ts)
			if err != nil || tree == nil {
				t.Fatalf("GoTokenSource parse: %v", err)
			}
			defer tree.Release()
			served, scans := coreScanJavaCounts()
			if served != 1 || scans != 0 || !gts.CcoreTestFromCore(tree) {
				t.Fatalf("GoTokenSource: served=%d scans=%d core=%v", served, scans, gts.CcoreTestFromCore(tree))
			}
			if tree.RootNode().HasError() || tree.RootNode().EndByte() != uint32(len(src)) {
				t.Fatalf("GoTokenSource: hasError=%v end=%d/%d sexpr=%s", tree.RootNode().HasError(), tree.RootNode().EndByte(), len(src), tree.RootNode().SExpr(goLang))
			}
		})
	})

	t.Run("invalid_lookahead_and_recovery_never_uses_dfa", func(t *testing.T) {
		runStreamWithTimeout(t, 2*time.Second, func() {
			// Valid JSON bytes, invalid stream tokens -> must produce error tree via core stream.
			src := []byte("[1,2]")
			ts := &streamSliceSource{
				tokens: []gts.Token{
					{Symbol: sym(jsonLang, "{"), StartByte: 0, EndByte: 1},
					{Symbol: sym(jsonLang, ","), StartByte: 1, EndByte: 2},
					{Symbol: sym(jsonLang, ","), StartByte: 2, EndByte: 3},
					{Symbol: sym(jsonLang, "}"), StartByte: 3, EndByte: 5},
				},
				eof: gts.Token{Symbol: 0, StartByte: 5, EndByte: 5},
			}
			gts.CcoreTestReset()
			tree, err := gts.NewParser(jsonLang).ParseWithTokenSource(src, ts)
			if err != nil || tree == nil {
				t.Fatalf("invalid lookahead: %v", err)
			}
			defer tree.Release()
			served, scans := coreScanJavaCounts()
			if served != 1 || scans != 0 || ts.nexts == 0 || ts.closes != 1 {
				t.Fatalf("served=%d scans=%d nexts=%d closes=%d", served, scans, ts.nexts, ts.closes)
			}
			if !tree.RootNode().HasError() || tree.RootNode().EndByte() != uint32(len(src)) {
				t.Fatalf("expected error tree covering %d bytes, got hasError=%v end=%d", len(src), tree.RootNode().HasError(), tree.RootNode().EndByte())
			}
		})
	})

	t.Run("misbehaving_streams_terminate_cleanly", func(t *testing.T) {
		numSym := sym(jsonLang, "number")
		commaSym := sym(jsonLang, ",")
		cases := []struct {
			name string
			src  []byte
			ts   func() *streamSliceSource
		}{
			{
				name: "infinite_zero_width",
				src:  []byte("123"),
				ts: func() *streamSliceSource {
					return &streamSliceSource{
						tokens:     []gts.Token{{Symbol: numSym, StartByte: 0, EndByte: 0}},
						repeatLast: true,
					}
				},
			},
			{
				name: "infinite_backwards",
				src:  []byte("123"),
				ts: func() *streamSliceSource {
					return &streamSliceSource{
						tokens:     []gts.Token{{Symbol: numSym, StartByte: 0, EndByte: 1}},
						repeatLast: true,
					}
				},
			},
			{
				name: "reversed_and_oob_and_bad_symbol",
				src:  []byte("123"),
				ts: func() *streamSliceSource {
					return &streamSliceSource{
						tokens: []gts.Token{
							{Symbol: numSym, StartByte: 2, EndByte: 1},           // reversed
							{Symbol: gts.Symbol(9999), StartByte: 2, EndByte: 3}, // invalid symbol
							{Symbol: commaSym, StartByte: 50, EndByte: 60},       // out of bounds
						},
					}
				},
			},
			{
				name: "missing_and_nolookahead",
				src:  []byte("123"),
				ts: func() *streamSliceSource {
					return &streamSliceSource{
						tokens: []gts.Token{
							{Symbol: numSym, StartByte: 0, EndByte: 1},
							{Symbol: commaSym, StartByte: 1, EndByte: 1, Missing: true},
							{Symbol: 0, StartByte: 1, EndByte: 1, NoLookahead: true},
							{Symbol: numSym, StartByte: 1, EndByte: 3},
						},
						eof: gts.Token{Symbol: 0, StartByte: 3, EndByte: 3},
					}
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				runStreamWithTimeout(t, 2*time.Second, func() {
					ts := tc.ts()
					gts.CcoreTestReset()
					tree, err := gts.NewParser(jsonLang).ParseWithTokenSource(tc.src, ts)
					if err != nil || tree == nil || tree.RootNode() == nil {
						t.Fatalf("%s: tree=%v err=%v", tc.name, tree, err)
					}
					defer tree.Release()
					served, scans := coreScanJavaCounts()
					if served != 1 || scans != 0 || ts.closes != 1 || !gts.CcoreTestFromCore(tree) {
						t.Fatalf("%s: served=%d scans=%d closes=%d core=%v", tc.name, served, scans, ts.closes, gts.CcoreTestFromCore(tree))
					}
					if tree.RootNode().IsError() && !tree.RootNode().HasError() {
						t.Fatalf("%s: ERROR root has HasError()==false", tc.name)
					}
					if tree.RootNode().EndByte() > uint32(len(tc.src)) {
						t.Fatalf("%s: RootEndByte %d > len(src) %d", tc.name, tree.RootNode().EndByte(), len(tc.src))
					}
				})
			})
		}
	})

	t.Run("early_eof_strict_fails_closed", func(t *testing.T) {
		runStreamWithTimeout(t, 2*time.Second, func() {
			src := []byte("[1,2]")
			ts := &streamSliceSource{} // EOF at byte 0
			gts.CcoreTestReset()
			tree, err := gts.NewParser(jsonLang).ParseWithTokenSourceStrict(src, ts)
			if tree == nil {
				t.Fatal("expected partial tree")
			}
			defer tree.Release()
			if !errors.Is(err, gts.ErrParseStoppedEarly) {
				t.Fatalf("err = %v, want ErrParseStoppedEarly", err)
			}
			rt := tree.ParseRuntime()
			if rt.StopReason != gts.ParseStopTokenSourceEOF || !rt.TokenSourceEOFEarly {
				t.Fatalf("StopReason=%q TokenSourceEOFEarly=%v", rt.StopReason, rt.TokenSourceEOFEarly)
			}
			served, scans := coreScanJavaCounts()
			if served != 1 || scans != 0 || ts.closes != 1 {
				t.Fatalf("served=%d scans=%d closes=%d", served, scans, ts.closes)
			}
		})
	})

	t.Run("incremental_edit_and_zero_alloc_unchanged_and_close_once", func(t *testing.T) {
		runStreamWithTimeout(t, 5*time.Second, func() {
			goLang := ccoreRouteLang(t, "go")
			src1 := []byte("package p\nvar x = 1\n")
			src2 := []byte("package p\nvar x = 2\n")
			p := gts.NewParser(goLang)

			makeGoStream := func(b []byte) *streamSliceSource {
				raw, err := grammars.NewGoTokenSource(b, goLang)
				if err != nil {
					t.Fatal(err)
				}
				var toks []gts.Token
				for {
					tok := raw.Next()
					if tok.Symbol == 0 {
						return &streamSliceSource{tokens: toks, eof: tok}
					}
					toks = append(toks, tok)
				}
			}

			// Fresh parse on stream.
			ts1 := makeGoStream(src1)
			gts.CcoreTestReset()
			old, err := p.ParseWithTokenSourceStrict(src1, ts1)
			if err != nil || old == nil {
				t.Fatalf("fresh: %v", err)
			}
			defer old.Release()
			if served, scans := coreScanJavaCounts(); served != 1 || scans != 0 || ts1.closes != 1 {
				t.Fatalf("fresh: served=%d scans=%d closes=%d", served, scans, ts1.closes)
			}

			// Unchanged incremental reparse on stream-built tree: 0 allocations, 0 Next calls, Close once.
			var unchangedTS streamSliceSource
			allocs := testing.AllocsPerRun(20, func() {
				unchangedTS.nexts = 0
				unchangedTS.closes = 0
				same, err := p.ParseIncrementalWithTokenSource(src1, old, &unchangedTS)
				if err != nil || same == nil {
					t.Fatalf("unchanged: %v", err)
				}
				same.Release()
			})
			if allocs != 0 {
				t.Fatalf("unchanged stream reparse allocated %v allocs/op, want 0", allocs)
			}
			if unchangedTS.nexts != 0 || unchangedTS.closes != 1 {
				t.Fatalf("unchanged: nexts=%d closes=%d, want 0 and 1", unchangedTS.nexts, unchangedTS.closes)
			}

			// Edited incremental reparse: core:fresh on stream, matches fresh parse.
			old.Edit(gts.InputEdit{
				StartByte: 18, OldEndByte: 19, NewEndByte: 19,
				StartPoint: gts.Point{Row: 1, Column: 8}, OldEndPoint: gts.Point{Row: 1, Column: 9}, NewEndPoint: gts.Point{Row: 1, Column: 9},
			})
			ts2 := makeGoStream(src2)
			gts.CcoreTestReset()
			updated, profile, err := p.ParseIncrementalWithTokenSourceProfiled(src2, old, ts2)
			if err != nil || updated == nil {
				t.Fatalf("incremental profiled: %v", err)
			}
			defer updated.Release()
			_, fresh := gts.CcoreTestCounters()
			_, incr := gts.CcoreTestIncr()
			if fresh != 1 || incr != 0 || ts2.nexts == 0 || ts2.closes != 1 || !gts.CcoreTestFromCore(updated) {
				t.Fatalf("edited stream: fresh=%d incr=%d nexts=%d closes=%d core=%v profile=%+v", fresh, incr, ts2.nexts, ts2.closes, gts.CcoreTestFromCore(updated), profile)
			}
			want, err := p.ParseWithTokenSourceStrict(src2, makeGoStream(src2))
			if err != nil {
				t.Fatal(err)
			}
			defer want.Release()
			if ccoreWalkDigest(updated, goLang) != ccoreWalkDigest(want, goLang) {
				t.Fatalf("edited stream tree differs from fresh stream parse")
			}

			// Verify Close-once and core routing across every remaining strict/factory/option entry point.
			type entryCase struct {
				name string
				run  func(ts *streamSliceSource) (*gts.Tree, error)
			}
			entries := []entryCase{
				{"ParseWithTokenSource", func(ts *streamSliceSource) (*gts.Tree, error) { return p.ParseWithTokenSource(src2, ts) }},
				{"ParseWithTokenSourceStrict", func(ts *streamSliceSource) (*gts.Tree, error) { return p.ParseWithTokenSourceStrict(src2, ts) }},
				{"ParseWithTokenSourceFactory", func(ts *streamSliceSource) (*gts.Tree, error) {
					return p.ParseWithTokenSourceFactory(src2, func([]byte) (gts.TokenSource, error) { return ts, nil })
				}},
				{"ParseWithTokenSourceFactoryStrict", func(ts *streamSliceSource) (*gts.Tree, error) {
					return p.ParseWithTokenSourceFactoryStrict(src2, func([]byte) (gts.TokenSource, error) { return ts, nil })
				}},
				{"ParseIncrementalWithTokenSource", func(ts *streamSliceSource) (*gts.Tree, error) {
					return p.ParseIncrementalWithTokenSource(src2, old, ts)
				}},
				{"ParseIncrementalWithTokenSourceStrict", func(ts *streamSliceSource) (*gts.Tree, error) {
					return p.ParseIncrementalWithTokenSourceStrict(src2, old, ts)
				}},
				{"ParseIncrementalWithTokenSourceFactory", func(ts *streamSliceSource) (*gts.Tree, error) {
					return p.ParseIncrementalWithTokenSourceFactory(src2, old, func([]byte) (gts.TokenSource, error) { return ts, nil })
				}},
				{"ParseIncrementalWithTokenSourceFactoryStrict", func(ts *streamSliceSource) (*gts.Tree, error) {
					return p.ParseIncrementalWithTokenSourceFactoryStrict(src2, old, func([]byte) (gts.TokenSource, error) { return ts, nil })
				}},
				{"ParseWith_WithTokenSource", func(ts *streamSliceSource) (*gts.Tree, error) {
					res, err := p.ParseWith(src2, gts.WithTokenSource(ts))
					return res.Tree, err
				}},
			}
			for _, ec := range entries {
				ts := makeGoStream(src2)
				gts.CcoreTestReset()
				tr, err := ec.run(ts)
				if err != nil || tr == nil {
					t.Fatalf("%s: err=%v tree=%v", ec.name, err, tr)
				}
				tr.Release()
				served, scans := coreScanJavaCounts()
				if served != 1 || scans != 0 || ts.nexts == 0 || ts.closes != 1 {
					t.Fatalf("%s: served=%d scans=%d nexts=%d closes=%d", ec.name, served, scans, ts.nexts, ts.closes)
				}
			}
		})
	})

	t.Run("included_ranges_with_ordinary_stream", func(t *testing.T) {
		runStreamWithTimeout(t, 2*time.Second, func() {
			src := []byte("xx[1, 2]yy")
			ranges := []gts.Range{{StartByte: 2, EndByte: 8, StartPoint: gts.Point{Column: 2}, EndPoint: gts.Point{Column: 8}}}
			p := gts.NewParser(jsonLang)
			p.SetIncludedRanges(ranges)
			ts := &streamSliceSource{
				tokens: []gts.Token{
					{Symbol: sym(jsonLang, "number"), StartByte: 0, EndByte: 2}, // outside range -> filtered
					{Symbol: sym(jsonLang, "["), StartByte: 2, EndByte: 3},
					{Symbol: sym(jsonLang, "number"), StartByte: 3, EndByte: 4},
					{Symbol: sym(jsonLang, ","), StartByte: 4, EndByte: 5},
					{Symbol: sym(jsonLang, "number"), StartByte: 6, EndByte: 7},
					{Symbol: sym(jsonLang, "]"), StartByte: 7, EndByte: 8},
					{Symbol: sym(jsonLang, "number"), StartByte: 8, EndByte: 10}, // outside range -> EOF
				},
				eof: gts.Token{Symbol: 0, StartByte: 10, EndByte: 10},
			}
			gts.CcoreTestReset()
			tree, err := p.ParseWithTokenSourceStrict(src, ts)
			if err != nil || tree == nil {
				t.Fatalf("included ranges stream: %v", err)
			}
			defer tree.Release()
			served, scans := coreScanJavaCounts()
			if served != 1 || scans != 0 || ts.nexts == 0 || ts.closes != 1 {
				t.Fatalf("served=%d scans=%d nexts=%d closes=%d", served, scans, ts.nexts, ts.closes)
			}
			want, err := p.ParseStrict(src)
			if err != nil {
				t.Fatal(err)
			}
			defer want.Release()
			if ccoreWalkDigest(tree, jsonLang) != ccoreWalkDigest(want, jsonLang) {
				t.Fatalf("included ranges stream differs from DFA: got %s, want %s", tree.RootNode().SExpr(jsonLang), want.RootNode().SExpr(jsonLang))
			}
		})
	})
}

type handBuiltOrderScanner struct {
	tokSym gts.Symbol
	scans  *int
}

type handBuiltSliceScanner struct {
	handBuiltOrderScanner
	tags []string
}

type handBuiltEmbeddedIfaceScanner struct {
	gts.ExternalScanner
}

func (handBuiltOrderScanner) Create() any               { return nil }
func (handBuiltOrderScanner) Destroy(any)               {}
func (handBuiltOrderScanner) Serialize(any, []byte) int { return 0 }
func (handBuiltOrderScanner) Deserialize(any, []byte)   {}
func (s handBuiltOrderScanner) Scan(_ any, l *gts.ExternalLexer, valid []bool) bool {
	if s.scans != nil {
		*s.scans++
	}
	for l.Lookahead() == ' ' {
		l.Advance(true)
	}
	if len(valid) > 0 && valid[0] && l.Lookahead() == 'x' {
		l.Advance(false)
		l.MarkEnd()
		l.SetResultSymbol(s.tokSym)
		return true
	}
	return false
}

// TestCcoreServesHandBuiltLanguages proves minimal hand-built *Language structs
// (no blob identity) run on internal/ccore cleanly for both DFA and
// TokenSource-only grammars (even with LexStates == nil and LexModes == nil),
// that InitialState == 0 legacy test grammars decline cleanly without panicking,
// and that custom scanners wrapped in AdaptExternalScannerByExternalOrder bind
// and run on ccore.
func TestCcoreServesHandBuiltLanguages(t *testing.T) {
	// Grammar: root -> x | root x
	// Symbols: 0=end, 1=x, 2=root
	// States (InitialState=1, state 0=error):
	//   State 1: x -> shift 2, root -> goto 3
	//   State 2: EOF/x -> reduce root -> x (1 child)
	//   State 3: EOF -> accept, x -> shift 4
	//   State 4: EOF/x -> reduce root -> root x (2 children)
	makeHandBuilt := func(withLex bool) *gts.Language {
		lang := &gts.Language{
			Name:           "hand_built_x",
			SymbolCount:    3,
			TokenCount:     2,
			StateCount:     5,
			InitialState:   1,
			SymbolNames:    []string{"end", "x", "root"},
			SymbolMetadata: []gts.SymbolMetadata{{Name: "end"}, {Name: "x", Visible: true, Named: true}, {Name: "root", Visible: true, Named: true}},
			ParseActions: []gts.ParseActionEntry{
				{},
				{Actions: []gts.ParseAction{{Type: gts.ParseActionShift, State: 2}}},
				{Actions: []gts.ParseAction{{Type: gts.ParseActionReduce, Symbol: 2, ChildCount: 1}}},
				{Actions: []gts.ParseAction{{Type: gts.ParseActionAccept}}},
				{Actions: []gts.ParseAction{{Type: gts.ParseActionShift, State: 4}}},
				{Actions: []gts.ParseAction{{Type: gts.ParseActionReduce, Symbol: 2, ChildCount: 2}}},
			},
			ParseTable: [][]uint16{
				{0, 0, 0},
				{0, 1, 3},
				{2, 2, 0},
				{3, 4, 0},
				{5, 5, 0},
			},
		}
		if withLex {
			lang.LexModes = make([]gts.LexMode, 5)
			lang.LexStates = []gts.LexState{
				{
					Default: -1,
					EOF:     -1,
					Transitions: []gts.LexTransition{
						{Lo: 'x', Hi: 'x', NextState: 1},
						{Lo: ' ', Hi: ' ', NextState: 2, Skip: true},
					},
				},
				{AcceptToken: 1, Default: -1, EOF: -1},
				{Skip: true, Default: -1, EOF: -1, Transitions: []gts.LexTransition{{Lo: ' ', Hi: ' ', NextState: 2, Skip: true}}},
			}
		}
		return lang
	}

	t.Run("dfa_hand_built", func(t *testing.T) {
		runStreamWithTimeout(t, 5*time.Second, func() {
			lang := makeHandBuilt(true)
			if _, ok := lang.GrammarBlobSHA256(); ok {
				t.Fatal("hand-built language unexpectedly has a blob SHA")
			}
			p := gts.NewParser(lang)
			for _, src := range [][]byte{[]byte(""), []byte("x"), []byte("x x x")} {
				gts.CcoreTestReset()
				tree, err := p.Parse(src)
				if err != nil || tree == nil {
					t.Fatalf("Parse(%q): tree=%v err=%v", src, tree, err)
				}
				_, fresh := gts.CcoreTestCounters()
				_, rows := bind.CompactRecords(tree, io.Discard)
				if fresh != 1 || rows == 0 || !gts.CcoreTestFromCore(tree) {
					t.Fatalf("Parse(%q): fresh=%d rows=%d core=%v", src, fresh, rows, gts.CcoreTestFromCore(tree))
				}
				if len(src) > 0 && (tree.RootNode().HasError() || tree.RootNode().EndByte() != uint32(len(src))) {
					t.Fatalf("Parse(%q): hasError=%v end=%d sexpr=%s", src, tree.RootNode().HasError(), tree.RootNode().EndByte(), tree.RootNode().SExpr(lang))
				}
				tree.Release()
			}

			// Incremental edit + 0-alloc unchanged reparse.
			src := []byte("x x x")
			old, err := p.Parse(src)
			if err != nil {
				t.Fatal(err)
			}
			defer old.Release()
			allocs := testing.AllocsPerRun(20, func() {
				same, err := p.ParseIncremental(src, old)
				if err != nil || same != old {
					t.Fatalf("unchanged: tree=%v err=%v", same, err)
				}
				same.Release()
			})
			if allocs != 0 {
				t.Fatalf("unchanged reparse allocated %v allocs/op, want 0", allocs)
			}
			edited := []byte("x x x x")
			old.Edit(gts.InputEdit{
				StartByte: 5, OldEndByte: 5, NewEndByte: 7,
				StartPoint: gts.Point{Column: 5}, OldEndPoint: gts.Point{Column: 5}, NewEndPoint: gts.Point{Column: 7},
			})
			gts.CcoreTestReset()
			next, err := p.ParseIncremental(edited, old)
			if err != nil {
				t.Fatal(err)
			}
			defer next.Release()
			_, incr := gts.CcoreTestIncr()
			_, rows := bind.CompactRecords(next, io.Discard)
			if incr != 1 || rows == 0 || !gts.CcoreTestFromCore(next) {
				t.Fatalf("incremental: incr=%d rows=%d core=%v", incr, rows, gts.CcoreTestFromCore(next))
			}

			// Included ranges.
			rsrc := []byte("  x x  ")
			rp := gts.NewParser(lang)
			rp.SetIncludedRanges([]gts.Range{{StartByte: 2, EndByte: 5, StartPoint: gts.Point{Column: 2}, EndPoint: gts.Point{Column: 5}}})
			gts.CcoreTestReset()
			rtree, err := rp.Parse(rsrc)
			if err != nil {
				t.Fatal(err)
			}
			defer rtree.Release()
			if _, fresh := gts.CcoreTestCounters(); fresh != 1 || !gts.CcoreTestFromCore(rtree) || rtree.RootNode().HasError() {
				t.Fatalf("included ranges: core=%v hasError=%v sexpr=%s", gts.CcoreTestFromCore(rtree), rtree.RootNode().HasError(), rtree.RootNode().SExpr(lang))
			}
		})
	})

	t.Run("token_source_only_without_lex_tables", func(t *testing.T) {
		runStreamWithTimeout(t, 5*time.Second, func() {
			lang := makeHandBuilt(false) // LexStates == nil, LexModes == nil
			p := gts.NewParser(lang)
			src := []byte("x x")
			ts := &streamSliceSource{
				tokens: []gts.Token{
					{Symbol: 1, StartByte: 0, EndByte: 1, StartPoint: gts.Point{Column: 0}, EndPoint: gts.Point{Column: 1}},
					{Symbol: 1, StartByte: 2, EndByte: 3, StartPoint: gts.Point{Column: 2}, EndPoint: gts.Point{Column: 3}},
				},
				eof: gts.Token{Symbol: 0, StartByte: 3, EndByte: 3, StartPoint: gts.Point{Column: 3}, EndPoint: gts.Point{Column: 3}},
			}
			gts.CcoreTestReset()
			tree, err := p.ParseWithTokenSourceStrict(src, ts)
			if err != nil || tree == nil {
				t.Fatalf("ParseWithTokenSourceStrict: tree=%v err=%v", tree, err)
			}
			defer tree.Release()
			_, fresh := gts.CcoreTestCounters()
			_, rows := bind.CompactRecords(tree, io.Discard)
			if fresh != 1 || rows == 0 || !gts.CcoreTestFromCore(tree) || ts.closes != 1 {
				t.Fatalf("stream-only hand-built: fresh=%d rows=%d core=%v closes=%d", fresh, rows, gts.CcoreTestFromCore(tree), ts.closes)
			}
			if tree.RootNode().HasError() || tree.RootNode().Type(lang) != "root" {
				t.Fatalf("unexpected tree: hasError=%v sexpr=%s", tree.RootNode().HasError(), tree.RootNode().SExpr(lang))
			}

			// 0-alloc unchanged stream reparse on LexStates==nil language.
			var unchanged streamSliceSource
			allocs := testing.AllocsPerRun(20, func() {
				unchanged.nexts = 0
				unchanged.closes = 0
				same, err := p.ParseIncrementalWithTokenSource(src, tree, &unchanged)
				if err != nil || same != tree {
					t.Fatalf("unchanged stream: tree=%v err=%v", same, err)
				}
				same.Release()
			})
			if allocs != 0 {
				t.Fatalf("unchanged stream reparse allocated %v allocs/op, want 0", allocs)
			}
		})
	})

	t.Run("initial_state_zero_declines_cleanly", func(t *testing.T) {
		runStreamWithTimeout(t, 5*time.Second, func() {
			lang := &gts.Language{
				Name:           "legacy_zero_state",
				SymbolCount:    3,
				TokenCount:     2,
				StateCount:     4,
				InitialState:   0,
				SymbolNames:    []string{"EOF", "x", "root"},
				SymbolMetadata: []gts.SymbolMetadata{{Name: "EOF"}, {Name: "x", Visible: true, Named: true}, {Name: "root", Visible: true, Named: true}},
				ParseActions: []gts.ParseActionEntry{
					{},
					{Actions: []gts.ParseAction{{Type: gts.ParseActionShift, State: 1}}},
					{Actions: []gts.ParseAction{{Type: gts.ParseActionReduce, Symbol: 2, ChildCount: 1}}},
					{Actions: []gts.ParseAction{{Type: gts.ParseActionShift, State: 2}}},
					{Actions: []gts.ParseAction{{Type: gts.ParseActionAccept}}},
				},
				ParseTable: [][]uint16{
					{0, 1, 3},
					{2, 2, 0},
					{4, 0, 0},
					{0, 0, 0},
				},
				LexModes: make([]gts.LexMode, 4),
				LexStates: []gts.LexState{
					{Default: -1, EOF: -1, Transitions: []gts.LexTransition{{Lo: 'x', Hi: 'x', NextState: 1}}},
					{AcceptToken: 1, Default: -1, EOF: -1},
				},
			}
			p := gts.NewParser(lang)
			src := []byte("x")
			gts.CcoreTestReset()
			tree, err := p.Parse(src)
			if err != nil || tree == nil {
				t.Fatalf("InitialState=0 parse: tree=%v err=%v", tree, err)
			}
			defer tree.Release()
			decl, fresh := gts.CcoreTestCounters()
			if fresh != 0 || decl["no_binding"] == 0 || gts.CcoreTestFromCore(tree) {
				t.Fatalf("InitialState=0 should decline cleanly with no_binding: fresh=%d decl=%v core=%v", fresh, decl, gts.CcoreTestFromCore(tree))
			}
			allocs := testing.AllocsPerRun(20, func() {
				same, err := p.ParseIncremental(src, tree)
				if err != nil || same != tree {
					t.Fatalf("unchanged InitialState=0: tree=%v err=%v", same, err)
				}
				same.Release()
			})
			if allocs != 0 {
				t.Fatalf("InitialState=0 unchanged reparse allocated %v allocs/op, want 0", allocs)
			}
		})
	})

	t.Run("custom_scanner_under_order_adapter", func(t *testing.T) {
		runStreamWithTimeout(t, 5*time.Second, func() {
			var scans int
			sourceLang := &gts.Language{
				SymbolNames:     []string{"end", "ext_x"},
				ExternalSymbols: []gts.Symbol{1},
				ExternalScanner: handBuiltOrderScanner{tokSym: 1, scans: &scans},
			}
			targetLang := makeHandBuilt(true)
			targetLang.SymbolNames[1] = "ext_x"
			targetLang.ExternalTokenCount = 1
			targetLang.ExternalSymbols = []gts.Symbol{1}
			targetLang.ExternalLexStates = [][]bool{{false}, {true}}
			for i := range targetLang.LexModes {
				targetLang.LexModes[i].ExternalLexState = 1
			}
			// Disable DFA recognition of 'x' so only the adapted custom external scanner matches it.
			targetLang.LexStates[0].Transitions = []gts.LexTransition{{Lo: ' ', Hi: ' ', NextState: 2, Skip: true}}
			adapted, ok := gts.AdaptExternalScannerByExternalOrder(sourceLang, targetLang)
			if !ok || adapted == nil {
				t.Fatal("AdaptExternalScannerByExternalOrder failed")
			}
			targetLang.ExternalScanner = adapted

			p := gts.NewParser(targetLang)
			gts.CcoreTestReset()
			tree, err := p.Parse([]byte("x x"))
			if err != nil || tree == nil {
				t.Fatalf("Parse with order-adapted custom scanner: tree=%v err=%v", tree, err)
			}
			defer tree.Release()
			_, fresh := gts.CcoreTestCounters()
			_, rows := bind.CompactRecords(tree, io.Discard)
			if fresh != 1 || rows == 0 || !gts.CcoreTestFromCore(tree) || scans == 0 {
				t.Fatalf("adapted custom scanner: fresh=%d rows=%d core=%v scans=%d", fresh, rows, gts.CcoreTestFromCore(tree), scans)
			}
			if tree.RootNode().HasError() || tree.RootNode().EndByte() != 3 {
				t.Fatalf("unexpected tree: hasError=%v end=%d sexpr=%s", tree.RootNode().HasError(), tree.RootNode().EndByte(), tree.RootNode().SExpr(targetLang))
			}
		})
	})

	t.Run("embedded_noncomparable_scanner_parses_and_reparses", func(t *testing.T) {
		runStreamWithTimeout(t, 5*time.Second, func() {
			var scans int
			lang := makeHandBuilt(true)
			lang.SymbolNames[1] = "ext_x"
			lang.ExternalTokenCount = 1
			lang.ExternalSymbols = []gts.Symbol{1}
			lang.ExternalLexStates = [][]bool{{false}, {true}}
			for i := range lang.LexModes {
				lang.LexModes[i].ExternalLexState = 1
			}
			lang.LexStates[0].Transitions = []gts.LexTransition{{Lo: ' ', Hi: ' ', NextState: 2, Skip: true}}
			lang.ExternalScanner = handBuiltEmbeddedIfaceScanner{
				ExternalScanner: handBuiltSliceScanner{
					handBuiltOrderScanner: handBuiltOrderScanner{tokSym: 1, scans: &scans},
					tags:                  []string{"noncomparable"},
				},
			}

			p := gts.NewParser(lang)
			gts.CcoreTestReset()
			first, err := p.Parse([]byte("x x"))
			if err != nil || first == nil || first.RootNode().HasError() || !gts.CcoreTestFromCore(first) {
				t.Fatalf("first parse: tree=%v err=%v core=%v", first, err, first != nil && gts.CcoreTestFromCore(first))
			}
			defer first.Release()

			// Second parse hits cached lang.ccoreTables -> ccoreScannerMatches.
			gts.CcoreTestReset()
			second, err := p.Parse([]byte("x x x"))
			if err != nil || second == nil || second.RootNode().HasError() || !gts.CcoreTestFromCore(second) {
				t.Fatalf("second parse: tree=%v err=%v core=%v", second, err, second != nil && gts.CcoreTestFromCore(second))
			}
			defer second.Release()

			// Incremental edit + reparse must not panic or deadlock.
			first.Edit(gts.InputEdit{
				StartByte: 3, OldEndByte: 3, NewEndByte: 5,
				StartPoint: gts.Point{Column: 3}, OldEndPoint: gts.Point{Column: 3}, NewEndPoint: gts.Point{Column: 5},
			})
			gts.CcoreTestReset()
			incrTree, err := p.ParseIncremental([]byte("x x x"), first)
			if err != nil || incrTree == nil || incrTree.RootNode().HasError() || !gts.CcoreTestFromCore(incrTree) {
				t.Fatalf("incremental parse: tree=%v err=%v core=%v", incrTree, err, incrTree != nil && gts.CcoreTestFromCore(incrTree))
			}
			defer incrTree.Release()
			if scans == 0 {
				t.Fatal("expected embedded custom scanner Scan to run")
			}
		})
	})
}
