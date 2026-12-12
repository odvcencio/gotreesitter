//go:build cgo && treesitter_c_parity

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/cgo_harness/internal/editsession"
	"github.com/odvcencio/gotreesitter/internal/grammarreceipt"
)

func TestIsUnavailableCorpusSample(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "tmux"), 0o755); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "no matching files", err: errors.New("no corpus files selected for tmux"), want: true},
		{name: "missing selected subdir", err: &os.PathError{Op: "lstat", Path: filepath.Join(root, "tmux", ".gts-extracted"), Err: os.ErrNotExist}, want: true},
		{name: "missing grammar checkout", err: &os.PathError{Op: "lstat", Path: filepath.Join(root, "missing"), Err: os.ErrNotExist}, want: false},
		{name: "other failure", err: errors.New("corpus lock mismatch"), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isUnavailableCorpusSample(tt.err, root, "tmux"); got != tt.want {
				t.Fatalf("isUnavailableCorpusSample() = %v, want %v", got, tt.want)
			}
		})
	}
}

func d8Verdict(errReuse, oldError bool, goInc, goFresh, cInc, cFresh string, cIncAvailable bool) editsession.D8Verdict {
	return editsession.DecideD8(editsession.D8Input{
		ErrReuse:               errReuse,
		OldTreeHasError:        oldError,
		GoFreshHasError:        oldError && goFresh == "B",
		CFreshHasError:         oldError && cFresh == "B",
		GoIncrementalHasError:  oldError && goInc == "B",
		CIncrementalHasError:   oldError && cInc == "B" && cIncAvailable,
		GoIncrementalDigest:    goInc,
		GoFreshDigest:          goFresh,
		CIncrementalDigest:     cInc,
		CFreshDigest:           cFresh,
		GoIncrementalAvailable: true,
		GoFreshAvailable:       true,
		CIncrementalAvailable:  cIncAvailable,
		CFreshAvailable:        true,
	})
}

func TestIncrementalReceiptAppliesD8(t *testing.T) {
	for _, tc := range []struct {
		name      string
		verdict   editsession.D8Verdict
		invariant bool
		wantPass  bool
		wantD8    string
	}{
		{name: "clean all match", verdict: d8Verdict(false, false, "A", "A", "A", "A", true), invariant: true, wantPass: true, wantD8: "clean"},
		{name: "clean C split is diagnostic", verdict: d8Verdict(false, false, "A", "A", "B", "A", true), invariant: true, wantPass: true, wantD8: "clean"},
		{name: "ErrReuse C A/B Go A/B passes", verdict: d8Verdict(true, true, "A", "B", "A", "B", true), invariant: true, wantPass: true, wantD8: "err_reuse"},
		{name: "ErrReuse C A/B Go B/B fails", verdict: d8Verdict(true, true, "B", "B", "A", "B", true), invariant: true, wantD8: "err_reuse"},
		{name: "ErrReuse missing incremental C fails", verdict: d8Verdict(true, true, "A", "B", "A", "B", false), invariant: true, wantD8: "err_reuse"},
		{name: "clean Go incremental diverges", verdict: d8Verdict(false, false, "B", "A", "A", "A", true), invariant: true, wantD8: "clean"},
		{name: "invariant fails", verdict: d8Verdict(false, false, "A", "A", "A", "A", true), wantD8: "clean"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step := grammarreceipt.StepResult{InvariantPass: tc.invariant}
			finishIncrementalStep(&step, tc.verdict)
			if step.Pass != tc.wantPass {
				t.Fatalf("Pass = %v, want %v: %+v", step.Pass, tc.wantPass, step)
			}
			if step.D8Comparison != tc.wantD8 || step.D8Pass != tc.verdict.Pass {
				t.Fatalf("D8 recorded = %q/%v, want %q/%v", step.D8Comparison, step.D8Pass, tc.wantD8, tc.verdict.Pass)
			}
		})
	}
}

func TestIncrementalReceiptUsesCanonicalFreshC(t *testing.T) {
	// On a clean step, fresh C is canonical: a C incremental split is
	// diagnostic, but Go incremental must equal Go fresh (= fresh C).
	verdict := d8Verdict(false, false, "A", "A", "B", "A", true)
	step := grammarreceipt.StepResult{InvariantPass: true}
	finishIncrementalStep(&step, verdict)
	if !step.Pass || step.CIncrementalFailure == nil {
		t.Fatalf("clean C split must pass with diagnostic evidence: %+v", step)
	}
	// A canonical C digest failure is a step failure, not diagnostic.
	verdict = d8Verdict(false, false, "A", "A", "A", "A", true)
	step = grammarreceipt.StepResult{InvariantPass: true, Failure: &grammarreceipt.Failure{Category: "locked-c-digest-error"}}
	finishIncrementalStep(&step, verdict)
	if step.Pass {
		t.Fatalf("canonical failure must fail the step: %+v", step)
	}
}

func TestIncrementalReceiptPreservesCIncrementalError(t *testing.T) {
	diagnostic := &grammarreceipt.Failure{Category: "locked-c-incremental-error", Error: "no tree"}
	// Clean step: incremental C is not required, so its failure stays
	// diagnostic evidence and the step can pass.
	step := grammarreceipt.StepResult{InvariantPass: true, CIncrementalFailure: diagnostic}
	finishIncrementalStep(&step, d8Verdict(false, false, "A", "A", "", "A", false))
	if !step.Pass || step.CIncrementalFailure != diagnostic || step.Failure != nil {
		t.Fatalf("C incremental failure must remain separate on a clean step: %+v", step)
	}
	// ErrReuse error step: incremental C is required, so the same missing
	// incremental C fails the step while the diagnostic is preserved. A
	// fresh clone used to continue cannot retroactively satisfy it.
	step = grammarreceipt.StepResult{InvariantPass: true, CIncrementalFailure: diagnostic}
	finishIncrementalStep(&step, d8Verdict(true, true, "A", "B", "", "B", false))
	if step.Pass || step.CIncrementalFailure != diagnostic {
		t.Fatalf("missing required incremental C must fail an ErrReuse step: %+v", step)
	}
}

// TestD8InvariantTerm pins the D8 term of the invariant gate: on an
// ErrReuse error step Go incremental need not equal Go fresh, but the
// verdict (Go incremental = C incremental and Go fresh = C fresh) must
// pass; on a clean step Go incremental must equal Go fresh.
func TestD8InvariantTerm(t *testing.T) {
	for _, tc := range []struct {
		name             string
		verdict          editsession.D8Verdict
		goIncEqualsFresh bool
		wantVerdictPass  bool
		want             bool
	}{
		{name: "err_reuse Go incremental differs from C incremental", verdict: d8Verdict(true, true, "X", "B", "B", "B", true), wantVerdictPass: false, want: false},
		{name: "err_reuse permitted split passes", verdict: d8Verdict(true, true, "A", "B", "A", "B", true), goIncEqualsFresh: false, wantVerdictPass: true, want: true},
		{name: "clean all match passes", verdict: d8Verdict(false, false, "A", "A", "A", "A", true), goIncEqualsFresh: true, wantVerdictPass: true, want: true},
		{name: "clean Go incremental diverges fails", verdict: d8Verdict(false, false, "B", "A", "A", "A", true), goIncEqualsFresh: false, wantVerdictPass: false, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.verdict.Pass != tc.wantVerdictPass {
				t.Fatalf("verdict.Pass = %v, want %v: %+v", tc.verdict.Pass, tc.wantVerdictPass, tc.verdict)
			}
			step := grammarreceipt.StepResult{GoIncrementalEqualsFresh: tc.goIncEqualsFresh}
			if got := d8InvariantTerm(&step, tc.verdict); got != tc.want {
				t.Fatalf("d8InvariantTerm = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestGraduationTop50MatchesDesign(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	ranks, err := loadTop50Ranks(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(ranks) != 50 {
		t.Fatalf("len(ranks) = %d, want 50", len(ranks))
	}
	for _, name := range []string{"dockerfile", "proto", "groovy", "vue", "solidity", "matlab"} {
		if _, ok := ranks[name]; !ok {
			t.Fatalf("design replacement %q missing from top 50", name)
		}
	}
	for _, name := range []string{"json5", "gomod", "ini", "d", "awk", "elm"} {
		if _, ok := ranks[name]; ok {
			t.Fatalf("replaced grammar %q still in top 50", name)
		}
	}
	// Replacements keep the updater positions of the names they replace;
	// the top 20 is unchanged.
	wantRanks := map[string]int{
		"typescript": 0, "dart": 19, "lua": 20,
		"proto": 41, "dockerfile": 42, "groovy": 43, "vue": 47, "solidity": 48, "matlab": 49,
	}
	for name, want := range wantRanks {
		if got := ranks[name]; got != want {
			t.Fatalf("ranks[%q] = %d, want %d", name, got, want)
		}
	}
	stub := &gotreesitter.Language{}
	if got := graduationCohort("typescript", nil, grammarreceipt.RouteAccepted, ranks); got != "2" {
		t.Fatalf("typescript cohort = %q, want 2", got)
	}
	if got := graduationCohort("dockerfile", nil, grammarreceipt.RouteAccepted, ranks); got != "3" {
		t.Fatalf("dockerfile cohort = %q, want 3", got)
	}
	if got := graduationCohort("go", nil, grammarreceipt.RouteAccepted, ranks); got != "1a" {
		t.Fatalf("go cohort = %q, want 1a", got)
	}
	if got := graduationCohort("lean", nil, grammarreceipt.RouteAccepted, ranks); got != "Lean 4" {
		t.Fatalf("lean cohort = %q, want Lean 4", got)
	}
	if got := graduationCohort("python", nil, grammarreceipt.RouteAccepted, ranks); got != "1b" {
		t.Fatalf("python cohort = %q, want 1b", got)
	}
	if got := graduationCohort("ada", stub, grammarreceipt.RouteDeclined, ranks); got != "4-E" {
		t.Fatalf("ada cohort = %q, want 4-E", got)
	}
	if got := graduationCohort("json5", stub, grammarreceipt.RouteAccepted, ranks); got != "4-A" {
		t.Fatalf("json5 cohort = %q, want 4-A", got)
	}
	if got := graduationCohort("json5", stub, grammarreceipt.RouteDeclined, ranks); got != "4-D" {
		t.Fatalf("json5 declined cohort = %q, want 4-D", got)
	}

	// A partially migrated updater list is rejected, not silently ranked.
	ordered := make([]string, len(ranks))
	for name, rank := range ranks {
		ordered[rank] = name
	}
	for i, name := range ordered {
		if name == "dockerfile" {
			ordered[i] = "json5"
		}
	}
	tmp := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmp, "grammars"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "grammars", "update_tier1_top50.txt"), []byte(strings.Join(ordered, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadTop50Ranks(tmp); err == nil {
		t.Fatal("partially migrated top-50 roster accepted")
	}
}

func TestObservedRouteRequiresService(t *testing.T) {
	probe := grammarreceipt.CompactRoute{Probe: "probe", ProbeSHA256: strings.Repeat("5", 64)}
	tests := []struct {
		name      string
		probe     grammarreceipt.CompactRoute
		completed bool
		evidence  routeEvidence
		want      grammarreceipt.RouteStatus
		wantText  string
	}{
		{name: "empty decline search without service is unavailable", probe: probe, completed: true, want: grammarreceipt.RouteUnavailable, wantText: "without route service evidence"},
		{name: "successful parse with service", probe: probe, completed: true, evidence: routeEvidence{servedFresh: 1}, want: grammarreceipt.RouteAccepted},
		{name: "partial result is not accepted", probe: probe, completed: false, evidence: routeEvidence{servedFresh: 1}, want: grammarreceipt.RouteUnavailable, wantText: "accepted stop"},
		{name: "explicit decline", probe: probe, completed: true, evidence: routeEvidence{declines: map[string]int64{"not_certified": 1}}, want: grammarreceipt.RouteDeclined, wantText: "not_certified"},
		{name: "forest preserved", probe: grammarreceipt.CompactRoute{Status: grammarreceipt.RouteForest}, completed: true, want: grammarreceipt.RouteForest},
		{name: "probe decline preserved", probe: grammarreceipt.CompactRoute{Status: grammarreceipt.RouteDeclined, DeclineReason: "backend unsupported"}, completed: false, want: grammarreceipt.RouteDeclined, wantText: "backend unsupported"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, reason := observedRoute(tc.probe, tc.completed, tc.evidence)
			if got != tc.want {
				t.Fatalf("observedRoute = %q (%q), want %q", got, reason, tc.want)
			}
			if tc.wantText != "" && !strings.Contains(reason, tc.wantText) {
				t.Fatalf("reason = %q, want containing %q", reason, tc.wantText)
			}
		})
	}
}

func TestEmptyCorpusManifestPinsLockWithoutFiles(t *testing.T) {
	lock := filepath.Join(t.TempDir(), "corpus_sources.lock")
	if err := os.WriteFile(lock, []byte("tmux https://example.com/tmux 0123456789012345678901234567890123456789 . .conf\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	want, err := hashFile(lock)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := emptyCorpusManifest("0123456789012345678901234567890123456789", lock)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Files == nil || len(manifest.Files) != 0 {
		t.Fatalf("Files = %#v, want a non-nil empty slice", manifest.Files)
	}
	if manifest.CorpusLock.SHA256 != want || manifest.CorpusLock.Path != "corpus_sources.lock" {
		t.Fatalf("CorpusLock = %+v, want sha256 %s", manifest.CorpusLock, want)
	}
	if manifest.Selection.MaxFiles != maxCorpusFiles || manifest.Selection.MaxFileBytes != maxCorpusFileSize {
		t.Fatalf("Selection = %+v", manifest.Selection)
	}
	if _, err := emptyCorpusManifest("0123456789012345678901234567890123456789", filepath.Join(t.TempDir(), "missing.lock")); err == nil {
		t.Fatal("missing lock returned no error")
	}
}
