package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateBudgetAcceptsCurrentFile(t *testing.T) {
	b, err := loadBudget(filepath.Join("..", "..", "perf_scan", "perf_ratio_budgets.json"))
	if err != nil {
		t.Fatalf("load budget: %v", err)
	}
	if findings := validateBudget(b); len(findings) != 0 {
		t.Fatalf("budget findings: %#v", findings)
	}
}

func TestCompareScoreboardPassesWithinBudget(t *testing.T) {
	b := testBudget()
	s := testScoreboard(2.5, 0, 0)

	findings := compareScoreboard(b, s, compareOptions{
		RequireAllBudgetLangs: true,
		StrictConfig:          true,
	})
	if len(findings) != 0 {
		t.Fatalf("findings: %#v", findings)
	}
}

func TestCompareScoreboardReportsRegressions(t *testing.T) {
	b := testBudget()
	s := testScoreboard(4.1, 2, 2)

	findings := compareScoreboard(b, s, compareOptions{
		RequireAllBudgetLangs: true,
		StrictConfig:          true,
	})
	got := renderFindingKeys(findings)
	for _, want := range []string{
		"go:full:go_timeouts",
		"go:full:go_errors",
		"go:full:ratio_by_total",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("findings %q missing %q (%#v)", got, want, findings)
		}
	}
}

func TestCompareScoreboardReportsMedianRatioRegression(t *testing.T) {
	b := testBudget()
	lang := b.Languages["go"]
	lang.FullAxis.MaxRatioMedianOfFiles = 2
	b.Languages["go"] = lang
	s := testScoreboard(1.5, 0, 0)
	s.Languages[0].Axes[axisFull] = scoreboardAxis{
		FilesOK:            1,
		RatioByTotal:       1.5,
		RatioMedianOfFiles: 2.5,
	}

	findings := compareScoreboard(b, s, compareOptions{StrictConfig: true})
	got := renderFindingKeys(findings)
	if !strings.Contains(got, "go:full:ratio_median_of_files") {
		t.Fatalf("findings %q missing median ratio failure (%#v)", got, findings)
	}
}

func TestCompareScoreboardEnforcesExactPerFileFullRatio(t *testing.T) {
	b := testBudget()
	s := testScoreboard(1.5, 0, 0)
	full := s.Languages[0].Files[0].Axes[axisFull]
	full.GoMedianNs = 10_001
	full.CMedianNs = 1_000
	full.Ratio = 10.001
	s.Languages[0].Files[0].Axes[axisFull] = full

	findings := compareScoreboard(b, s, compareOptions{StrictConfig: true})
	got := renderFindingKeys(findings)
	if !strings.Contains(got, "go:full:hard_full_ratio") {
		t.Fatalf("findings %q missing per-file >10x failure (%#v)", got, findings)
	}

	full.GoMedianNs = 10_000
	full.Ratio = 10
	s.Languages[0].Files[0].Axes[axisFull] = full
	findings = compareScoreboard(b, s, compareOptions{StrictConfig: true})
	if got := renderFindingKeys(findings); strings.Contains(got, "hard_full_ratio") {
		t.Fatalf("exactly 10x must pass the hard ratio boundary: %q (%#v)", got, findings)
	}
}

func TestCompareScoreboardRejectsStructuredParserBudgetStop(t *testing.T) {
	b := testBudget()
	s := testScoreboard(1.5, 0, 0)
	full := s.Languages[0].Files[0].Axes[axisFull]
	full.Status = "go_budget_stop"
	full.Stop = &scoreboardStop{Class: "parser_budget", Reason: "memory_budget", Implementation: "go"}
	s.Languages[0].Files[0].Axes[axisFull] = full

	findings := compareScoreboard(b, s, compareOptions{StrictConfig: true})
	got := renderFindingKeys(findings)
	if !strings.Contains(got, "go:full:hard_go_stop") {
		t.Fatalf("findings %q missing structured parser-budget failure (%#v)", got, findings)
	}
}

func TestCompareScoreboardReportsStrictConfigMismatch(t *testing.T) {
	b := testBudget()
	s := testScoreboard(2.5, 0, 0)
	s.Config.Reps = 7

	findings := compareScoreboard(b, s, compareOptions{StrictConfig: true})
	got := renderFindingKeys(findings)
	if !strings.Contains(got, "::config.reps") {
		t.Fatalf("findings %q missing config reps failure (%#v)", got, findings)
	}
}

func TestCompareScoreboardKeepsLegacyRatchetComparisonWithoutHardGate(t *testing.T) {
	b := testBudget()
	s := testScoreboard(2.5, 0, 0)
	s.Config.HardGate = false
	s.Gate = nil
	// Legacy v1 rows did not need the exact per-file timing fields now used by
	// the hard gate. Aggregate ratchets must remain comparable when strict
	// config is explicitly disabled for historical analysis.
	s.Languages[0].Files[0].Axes[axisFull] = scoreboardFileAxis{Status: statusOK}
	s.Languages[0].Files[0].Axes[axisNoEdit] = scoreboardFileAxis{Status: statusOK}

	findings := compareScoreboard(b, s, compareOptions{StrictConfig: false})
	if len(findings) != 0 {
		t.Fatalf("legacy ratchet comparison unexpectedly applied hard semantics: %#v", findings)
	}
}

func TestCompareScoreboardHardGateOnlyUsesUniversalUnexcludedBasis(t *testing.T) {
	b := testBudget()
	b.MeasurementBasis.ExcludePaths = []string{"groovy/heldout.groovy"}
	lang := b.Languages["go"]
	lang.FullAxis.MaxRatioByTotal = 1
	b.Languages["go"] = lang
	s := testScoreboard(2.5, 0, 0)
	makeV2FullBoard(s)

	findings := compareScoreboard(b, s, compareOptions{StrictConfig: true, HardGateOnly: true})
	if len(findings) != 0 {
		t.Fatalf("hard-gate-only comparison applied historical basis or ratchet: %#v", findings)
	}

	s.Config.ExcludePaths = []string{"groovy/heldout.groovy"}
	findings = compareScoreboard(b, s, compareOptions{StrictConfig: true, HardGateOnly: true})
	if got := renderFindingKeys(findings); !strings.Contains(got, "::config.exclude_paths") {
		t.Fatalf("hard-gate-only comparison accepted an exclusion: %q (%#v)", got, findings)
	}
}

func TestCompareScoreboardKeepsV1HistoricalAndV2HardGateModesSeparate(t *testing.T) {
	b := testBudget()

	legacy := testScoreboard(1.5, 0, 0)
	findings := compareScoreboard(b, legacy, compareOptions{StrictConfig: true, HardGateOnly: true})
	if got := renderFindingKeys(findings); !strings.Contains(got, "::scoreboard.schema_mode") {
		t.Fatalf("v1 scoreboard established a current hard-gate verdict: %q (%#v)", got, findings)
	}

	current := testScoreboard(1.5, 0, 0)
	makeV2FullBoard(current)
	findings = compareScoreboard(b, current, compareOptions{StrictConfig: true})
	if got := renderFindingKeys(findings); !strings.Contains(got, "::scoreboard.schema_mode") {
		t.Fatalf("v2 scoreboard entered historical aggregate comparison: %q (%#v)", got, findings)
	}

	current.Schema = "gts-perf-scan/v99"
	findings = compareScoreboard(b, current, compareOptions{StrictConfig: true, HardGateOnly: true})
	if got := renderFindingKeys(findings); !strings.Contains(got, "::scoreboard.schema") {
		t.Fatalf("unknown scoreboard schema was accepted: %q (%#v)", got, findings)
	}
}

func TestCompareScoreboardV2HardGateRequiresFullOnlyAxis(t *testing.T) {
	b := testBudget()
	s := testScoreboard(1.5, 0, 0)
	makeV2FullBoard(s)
	s.Config.Axes = []string{axisFull, axisNoEdit}

	findings := compareScoreboard(b, s, compareOptions{StrictConfig: true, HardGateOnly: true})
	if got := renderFindingKeys(findings); !strings.Contains(got, ":full:config.axes") {
		t.Fatalf("v2 publication admitted a legacy axis: %q (%#v)", got, findings)
	}
}

func TestCompareScoreboardReportsExcludePathConfigMismatch(t *testing.T) {
	b := testBudget()
	b.MeasurementBasis.ExcludePaths = []string{"d/compiler/src/dmd/expressionsem.d"}
	s := testScoreboard(2.5, 0, 0)

	findings := compareScoreboard(b, s, compareOptions{StrictConfig: true})
	got := renderFindingKeys(findings)
	if !strings.Contains(got, "::config.exclude_paths") {
		t.Fatalf("findings %q missing config exclude_paths failure (%#v)", got, findings)
	}

	s.Config.ExcludePaths = []string{"d/compiler/src/dmd/expressionsem.d"}
	findings = compareScoreboard(b, s, compareOptions{StrictConfig: true})
	if len(findings) != 0 {
		t.Fatalf("matching exclude_paths should pass: %#v", findings)
	}

	b.MeasurementBasis.ExcludePaths = []string{"groovy/subprojects/"}
	s.Config.ExcludePaths = []string{"groovy/subprojects"}
	findings = compareScoreboard(b, s, compareOptions{StrictConfig: true})
	got = renderFindingKeys(findings)
	if !strings.Contains(got, "::config.exclude_paths") {
		t.Fatalf("trailing slash should remain semantically distinct, findings %q (%#v)", got, findings)
	}
}

func TestValidateBudgetReportsMalformedExcludePathGlob(t *testing.T) {
	b := testBudget()
	b.MeasurementBasis.ExcludePaths = []string{"bad/[glob"}

	findings := validateBudget(b)
	got := renderFindingKeys(findings)
	if !strings.Contains(got, "::measurement_basis.exclude_paths") {
		t.Fatalf("findings %q missing malformed exclude path glob (%#v)", got, findings)
	}
}

func TestCompareScoreboardReportsCReferenceFailure(t *testing.T) {
	b := testBudget()
	s := testScoreboard(2.5, 0, 0)
	s.Languages[0].Files[0].Axes[axisFull] = scoreboardFileAxis{Status: "c_timeout"}

	findings := compareScoreboard(b, s, compareOptions{StrictConfig: true})
	got := renderFindingKeys(findings)
	if !strings.Contains(got, "go:full:c_reference_failures") {
		t.Fatalf("findings %q missing C reference failure (%#v)", got, findings)
	}
}

func TestCompareScoreboardRejectsMissingFullRatioDespiteHistoricalCFailureBudget(t *testing.T) {
	b := testBudget()
	lang := b.Languages["go"]
	lang.FullAxis.MaxCReferenceFailures = intPtr(1)
	b.Languages["go"] = lang

	s := testScoreboard(2.5, 0, 0)
	s.Languages[0].Files[0].Axes[axisFull] = scoreboardFileAxis{Status: "c_timeout"}

	findings := compareScoreboard(b, s, compareOptions{StrictConfig: true})
	got := renderFindingKeys(findings)
	if !strings.Contains(got, "go:full:hard_full_measurement") {
		t.Fatalf("hard gate must reject a missing full ratio despite the historical allowance: %q (%#v)", got, findings)
	}
	if strings.Contains(got, "go:full:c_reference_failures") {
		t.Fatalf("historical C-reference allowance should still suppress the ratchet finding: %q (%#v)", got, findings)
	}
}

func TestCompareScoreboardKeepsCorrectnessFailureSeparateFromRatioGate(t *testing.T) {
	b := testBudget()
	s := testScoreboard(2.5, 0, 0)
	s.Languages[0].Files[0].Axes[axisFull] = scoreboardFileAxis{Status: "go_truncated"}

	findings := compareScoreboard(b, s, compareOptions{StrictConfig: true})
	got := renderFindingKeys(findings)
	if !strings.Contains(got, "go:full:hard_full_measurement") {
		t.Fatalf("findings %q missing fail-closed full measurement (%#v)", got, findings)
	}

	lang := b.Languages["go"]
	lang.FullAxis.MaxErrors = intPtr(0)
	b.Languages["go"] = lang
	findings = compareScoreboard(b, s, compareOptions{StrictConfig: true})
	got = renderFindingKeys(findings)
	if !strings.Contains(got, "go:full:go_errors") {
		t.Fatalf("findings %q missing go_truncated error accounting (%#v)", got, findings)
	}
}

func TestCompareScoreboardRejectsTimeoutsDespiteHistoricalBudget(t *testing.T) {
	b := testBudget()
	lang := b.Languages["go"]
	lang.FullAxis.MaxTimeouts = 2
	lang.NoEditAxis.MaxTimeouts = 2
	b.Languages["go"] = lang

	s := testScoreboard(0, 2, 0)
	s.Languages[0].Axes[axisFull] = scoreboardAxis{GoTimeouts: 2}
	s.Languages[0].Axes[axisNoEdit] = scoreboardAxis{GoTimeouts: 2}
	s.Languages[0].Files = []scoreboardFileRow{
		{Path: "timeout-a.go", Axes: map[string]scoreboardFileAxis{
			axisFull:   {Status: "go_timeout"},
			axisNoEdit: {Status: "go_timeout"},
		}},
		{Path: "timeout-b.go", Axes: map[string]scoreboardFileAxis{
			axisFull:   {Status: "go_timeout"},
			axisNoEdit: {Status: "go_timeout"},
		}},
	}

	findings := compareScoreboard(b, s, compareOptions{StrictConfig: true})
	got := renderFindingKeys(findings)
	if !strings.Contains(got, "go:full:hard_go_stop") || !strings.Contains(got, "go:noedit:hard_go_stop") {
		t.Fatalf("hard gate must reject timeout allowances, got %q (%#v)", got, findings)
	}
}

func TestCompareScoreboardRequiresConfiguredLanguage(t *testing.T) {
	b := testBudget()
	s := testScoreboard(2.5, 0, 0)
	s.Languages = nil

	findings := compareScoreboard(b, s, compareOptions{
		Languages:             []string{"go"},
		RequireAllBudgetLangs: false,
		StrictConfig:          true,
	})
	got := renderFindingKeys(findings)
	if !strings.Contains(got, "go::scoreboard") {
		t.Fatalf("findings %q missing missing-language failure", got)
	}
}

func TestCompareScoreboardReportsUnknownBudgetLanguage(t *testing.T) {
	b := testBudget()
	s := testScoreboard(2.5, 0, 0)
	s.Languages = append(s.Languages, scoreboardLang{
		Language:      "unknown",
		Status:        statusOK,
		FilesSelected: 1,
		FilesMeasured: 1,
		Axes: map[string]scoreboardAxis{
			axisFull:   {FilesOK: 1, RatioByTotal: 1},
			axisNoEdit: {FilesOK: 1, RatioByTotal: 1},
		},
		Files: []scoreboardFileRow{{Path: "x", Axes: map[string]scoreboardFileAxis{
			axisFull:   {Status: statusOK},
			axisNoEdit: {Status: statusOK},
		}}},
	})

	findings := compareScoreboard(b, s, compareOptions{StrictConfig: true})
	got := renderFindingKeys(findings)
	if !strings.Contains(got, "unknown::budget") {
		t.Fatalf("findings %q missing unknown budget language failure (%#v)", got, findings)
	}
}

func TestCompareScoreboardAllowsUnbudgetedLanguageInAuthenticatedFleetGate(t *testing.T) {
	b := testBudget()
	s := testScoreboard(2.5, 0, 0)
	s.Config.RequireFleet = true
	s.Corpus = scoreboardCorpus{
		LockSHA256:        strings.Repeat("a", 64),
		LockLanguages:     2,
		SelectedLanguages: 2,
	}
	s.Languages = append(s.Languages, scoreboardLang{
		Language:      "unbudgeted",
		Status:        statusOK,
		FilesSelected: 1,
		FilesMeasured: 1,
		Axes: map[string]scoreboardAxis{
			axisFull:   {FilesOK: 1, RatioByTotal: 1},
			axisNoEdit: {FilesOK: 1, RatioByTotal: 0.1},
		},
		Files: []scoreboardFileRow{{Path: "x", Axes: map[string]scoreboardFileAxis{
			axisFull:   {Status: statusOK, GoMedianNs: 1000, CMedianNs: 1000, Ratio: 1},
			axisNoEdit: {Status: statusOK, GoMedianNs: 100, CMedianNs: 1000, Ratio: 0.1},
		}}},
	})
	s.Gate.FilesExpected = 2
	s.Gate.FilesMeasured = 2
	s.Gate.FullFilesEvaluated = 2

	findings := compareScoreboard(b, s, compareOptions{RequireAllBudgetLangs: true, StrictConfig: true})
	if got := renderFindingKeys(findings); strings.Contains(got, "unbudgeted::budget") {
		t.Fatalf("authenticated fleet hard gate must admit languages without historical ratchets: %q (%#v)", got, findings)
	}
}

func TestCompareScoreboardRejectsIncompleteFleetCoverage(t *testing.T) {
	b := testBudget()
	s := testScoreboard(2.5, 0, 0)
	s.Config.RequireFleet = true
	s.Corpus = scoreboardCorpus{LockLanguages: 2, SelectedLanguages: 1}

	findings := compareScoreboard(b, s, compareOptions{StrictConfig: true})
	if got := renderFindingKeys(findings); !strings.Contains(got, "::hard_fleet_coverage") {
		t.Fatalf("findings %q missing fail-closed fleet coverage failure (%#v)", got, findings)
	}
}

func TestMainWritesMarkdownSummary(t *testing.T) {
	dir := t.TempDir()
	budgetPath := filepath.Join(dir, "budget.json")
	scoreboardPath := filepath.Join(dir, "scoreboard.json")
	outPath := filepath.Join(dir, "summary.md")

	writeFile(t, budgetPath, `{
  "schema": "gts-perf-ratio-budgets/v1",
  "measurement_basis": {"reps": 5, "warmup": 1, "file_budget_ms": 10000, "max_files": 8, "order": "largest", "axes": ["full", "noedit"], "hard_max_full_parse_ratio": 10, "fast_full_parse_ratio": 0.1, "corpus_lock_sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
  "languages": {
    "go": {
      "status": "green",
      "full_axis": {"max_timeouts": 0, "max_errors": 0, "max_ratio_by_total": 3},
      "noedit_axis": {"max_timeouts": 0, "max_errors": 0, "max_ratio_by_total": 1}
    }
  }
}`)
	writeFile(t, scoreboardPath, `{
	  "schema": "gts-perf-scan/v1",
  "config": {"reps": 5, "warmup": 1, "file_budget_ms": 10000, "max_files": 8, "order": "largest", "axes": ["full", "noedit"], "hard_gate": true, "corpus_lock_sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
  "corpus_coverage": {"lock_sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "lock_languages": 1, "selected_languages": 1},
  "hard_gate": {"status": "pass", "max_full_parse_ratio": 10, "fast_full_parse_ratio": 0.1, "files_expected": 1, "files_measured": 1, "full_files_evaluated": 1},
  "languages": [{
    "language": "go",
    "status": "ok",
    "files_selected": 1,
    "files_measured": 1,
    "axes": {
      "full": {"files_ok": 1, "ratio_by_total": 1.5, "ratio_median_of_files": 1.5, "go_timeouts": 0},
      "noedit": {"files_ok": 1, "ratio_by_total": 0.1, "ratio_median_of_files": 0.1, "go_timeouts": 0}
    },
    "files": [{"path": "x.go", "axes": {"full": {"status": "ok", "go_median_ns": 1500, "c_median_ns": 1000, "ratio": 1.5}, "noedit": {"status": "ok", "go_median_ns": 100, "c_median_ns": 1000, "ratio": 0.1}}}]
  }]
}`)

	b, err := loadBudget(budgetPath)
	if err != nil {
		t.Fatalf("load budget: %v", err)
	}
	s, err := loadScoreboard(scoreboardPath)
	if err != nil {
		t.Fatalf("load scoreboard: %v", err)
	}
	summary := renderSummary(b, scoreboardPath, compareScoreboard(b, s, compareOptions{
		RequireAllBudgetLangs: true,
		StrictConfig:          true,
	}))
	if err := os.WriteFile(outPath, []byte(summary), 0o644); err != nil {
		t.Fatalf("write summary: %v", err)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read summary: %v", err)
	}
	if !strings.Contains(string(data), "outcome: `PASS`") {
		t.Fatalf("summary = %s", data)
	}
}

func testBudget() *budgetFile {
	return &budgetFile{
		Schema: budgetSchema,
		MeasurementBasis: budgetMeasurementBasis{
			Reps:                  5,
			Warmup:                1,
			FileBudgetMS:          10000,
			MaxFiles:              8,
			Order:                 "largest",
			Axes:                  []string{axisFull, axisNoEdit},
			HardMaxFullParseRatio: hardMaxFullParseRatio,
			FastFullParseRatio:    fastFullParseRatio,
			CorpusLockSHA256:      strings.Repeat("a", 64),
		},
		Languages: map[string]budgetLang{
			"go": {
				Status: "green",
				FullAxis: budgetAxis{
					MaxTimeouts:     1,
					MaxErrors:       intPtr(1),
					MaxRatioByTotal: 3,
				},
				NoEditAxis: budgetAxis{
					MaxTimeouts:     1,
					MaxRatioByTotal: 1,
				},
			},
		},
	}
}

func testScoreboard(fullRatio float64, timeouts, errors int) *scoreboardFile {
	files := []scoreboardFileRow{
		{Path: "ok.go", Axes: map[string]scoreboardFileAxis{
			axisFull:   {Status: statusOK, GoMedianNs: int64(fullRatio * 1000), CMedianNs: 1000, Ratio: fullRatio},
			axisNoEdit: {Status: statusOK, GoMedianNs: 100, CMedianNs: 1000, Ratio: 0.1},
		}},
	}
	for i := 0; i < timeouts; i++ {
		files = append(files, scoreboardFileRow{Path: "timeout.go", Axes: map[string]scoreboardFileAxis{
			axisFull:   {Status: "go_timeout"},
			axisNoEdit: {Status: "go_timeout"},
		}})
	}
	for i := 0; i < errors; i++ {
		files = append(files, scoreboardFileRow{Path: "truncated.go", Axes: map[string]scoreboardFileAxis{
			axisFull:   {Status: "go_error"},
			axisNoEdit: {Status: statusOK},
		}})
	}
	return &scoreboardFile{
		Schema: scoreboardSchemaV1,
		Config: scoreboardConfig{
			Reps:             5,
			Warmup:           1,
			FileBudgetMS:     10000,
			MaxFiles:         8,
			Order:            "largest",
			Axes:             []string{axisFull, axisNoEdit},
			HardGate:         true,
			CorpusLockSHA256: strings.Repeat("a", 64),
		},
		Corpus: scoreboardCorpus{
			LockSHA256:        strings.Repeat("a", 64),
			LockLanguages:     1,
			SelectedLanguages: 1,
		},
		Languages: []scoreboardLang{{
			Language:      "go",
			Status:        statusOK,
			FilesSelected: len(files),
			FilesMeasured: len(files),
			Axes: map[string]scoreboardAxis{
				axisFull: {
					FilesOK:            1,
					RatioByTotal:       fullRatio,
					RatioMedianOfFiles: fullRatio,
					GoTimeouts:         timeouts,
				},
				axisNoEdit: {
					FilesOK:            1,
					RatioByTotal:       0.1,
					RatioMedianOfFiles: 0.1,
					GoTimeouts:         timeouts,
				},
			},
			Files: files,
		}},
		Gate: &scoreboardGate{
			Status:             "pass",
			MaxFullParseRatio:  hardMaxFullParseRatio,
			FastFullParseRatio: fastFullParseRatio,
			FilesExpected:      len(files),
			FilesMeasured:      len(files),
			FullFilesEvaluated: len(files),
		},
	}
}

func makeV2FullBoard(s *scoreboardFile) {
	s.Schema = scoreboardSchemaV2
	s.Config.Axes = []string{axisFull}
	for i := range s.Languages {
		delete(s.Languages[i].Axes, axisNoEdit)
		for j := range s.Languages[i].Files {
			delete(s.Languages[i].Files[j].Axes, axisNoEdit)
		}
	}
}

func renderFindingKeys(findings []evalFinding) string {
	var parts []string
	for _, f := range findings {
		parts = append(parts, f.Language+":"+f.Axis+":"+f.Metric)
	}
	return strings.Join(parts, "\n")
}

func writeFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func intPtr(n int) *int {
	return &n
}

func TestCompareScoreboardRejectsDuplicateLanguageRow(t *testing.T) {
	b := testBudget()
	s := testScoreboard(2.5, 0, 0)
	if len(s.Languages) == 0 {
		t.Fatal("test scoreboard has no languages")
	}
	s.Languages = append(s.Languages, s.Languages[0])

	findings := compareScoreboard(b, s, compareOptions{StrictConfig: true})
	got := renderFindingKeys(findings)
	want := s.Languages[0].Language + "::scoreboard.duplicate_language"
	if !strings.Contains(got, want) {
		t.Fatalf("findings %q missing %q", got, want)
	}
}

func TestHardGateRequiresRequestedEvidence(t *testing.T) {
	hardOpts := func(langs []string) compareOptions {
		return compareOptions{Languages: langs, StrictConfig: true, HardGateOnly: true}
	}
	mustFail := func(t *testing.T, findings []evalFinding, want string) {
		t.Helper()
		if len(findings) == 0 {
			t.Fatalf("expected findings containing %q, got none", want)
		}
		if want != "" && !strings.Contains(renderFindingKeys(findings), want) {
			t.Fatalf("findings %q missing %q (%#v)", renderFindingKeys(findings), want, findings)
		}
	}
	validGoBoard := func() (*budgetFile, *scoreboardFile) {
		b := testBudget()
		s := testScoreboard(1.5, 0, 0)
		makeV2FullBoard(s)
		return b, s
	}

	t.Run("absent requested python on go board", func(t *testing.T) {
		b, s := validGoBoard()
		findings := compareScoreboard(b, s, hardOpts([]string{"python"}))
		mustFail(t, findings, "python::scoreboard")
	})

	t.Run("go plus missing python", func(t *testing.T) {
		b, s := validGoBoard()
		findings := compareScoreboard(b, s, hardOpts([]string{"go", "python"}))
		mustFail(t, findings, "python::scoreboard")
	})

	t.Run("require all budget langs", func(t *testing.T) {
		b, s := validGoBoard()
		b.Languages["python"] = b.Languages["go"]
		opts := hardOpts(nil)
		opts.RequireAllBudgetLangs = true
		findings := compareScoreboard(b, s, opts)
		mustFail(t, findings, "python::scoreboard")
	})

	t.Run("empty rows", func(t *testing.T) {
		b, s := validGoBoard()
		s.Languages = nil
		findings := compareScoreboard(b, s, hardOpts([]string{"go"}))
		mustFail(t, findings, "go::scoreboard")
	})

	t.Run("empty rows without filter", func(t *testing.T) {
		b, s := validGoBoard()
		s.Languages = nil
		findings := compareScoreboard(b, s, hardOpts(nil))
		mustFail(t, findings, ":full:hard_gate.full_files_evaluated")
	})

	t.Run("zero files", func(t *testing.T) {
		b, s := validGoBoard()
		s.Languages[0].FilesSelected = 0
		s.Languages[0].FilesMeasured = 0
		s.Languages[0].Files = nil
		s.Gate.FilesExpected = 0
		s.Gate.FilesMeasured = 0
		s.Gate.FullFilesEvaluated = 0
		findings := compareScoreboard(b, s, hardOpts([]string{"go"}))
		mustFail(t, findings, "go::hard_coverage")
	})

	t.Run("duplicates", func(t *testing.T) {
		b, s := validGoBoard()
		s.Languages = append(s.Languages, s.Languages[0])
		findings := compareScoreboard(b, s, hardOpts([]string{"go"}))
		mustFail(t, findings, "go::scoreboard.duplicate_language")
	})

	t.Run("inconsistent totals", func(t *testing.T) {
		b, s := validGoBoard()
		s.Gate.FilesExpected = 99
		findings := compareScoreboard(b, s, hardOpts([]string{"go"}))
		mustFail(t, findings, ":full:hard_gate.files_expected")
	})

	t.Run("inconsistent measured and evaluated totals", func(t *testing.T) {
		b, s := validGoBoard()
		s.Gate.FilesMeasured = 99
		s.Gate.FullFilesEvaluated = 99
		findings := compareScoreboard(b, s, hardOpts([]string{"go"}))
		mustFail(t, findings, ":full:hard_gate.files_measured")
		mustFail(t, findings, ":full:hard_gate.full_files_evaluated")
	})

	t.Run("hidden failing evidence in gate report", func(t *testing.T) {
		b, s := validGoBoard()
		s.Gate.Failures = []scoreboardGateFinding{{
			Kind:     "ratio",
			Language: "go",
			Path:     "ok.go",
			Axis:     axisFull,
			Status:   statusOK,
			Detail:   "full-parse Go/C ratio 20.0000x exceeds 10.0x",
		}}
		findings := compareScoreboard(b, s, hardOpts([]string{"go"}))
		mustFail(t, findings, "::hard_gate_report")
	})

	t.Run("hidden failing evidence outside requested scope", func(t *testing.T) {
		b, s := validGoBoard()
		s.Languages = append(s.Languages, scoreboardLang{
			Language:      "python",
			Status:        statusOK,
			FilesSelected: 1,
			FilesMeasured: 1,
			Files: []scoreboardFileRow{{Path: "slow.py", Axes: map[string]scoreboardFileAxis{
				axisFull: {Status: statusOK, GoMedianNs: 20_000, CMedianNs: 1_000, Ratio: 20},
			}}},
		})
		s.Gate.FilesExpected = 2
		s.Gate.FilesMeasured = 2
		s.Gate.FullFilesEvaluated = 2
		findings := compareScoreboard(b, s, hardOpts([]string{"go"}))
		mustFail(t, findings, "python:full:hard_full_ratio")
	})

	t.Run("complete valid go board", func(t *testing.T) {
		b, s := validGoBoard()
		findings := compareScoreboard(b, s, hardOpts([]string{"go"}))
		if len(findings) != 0 {
			t.Fatalf("valid go board findings: %#v", findings)
		}
	})

	t.Run("exactly 10x passes", func(t *testing.T) {
		b, s := validGoBoard()
		full := s.Languages[0].Files[0].Axes[axisFull]
		full.GoMedianNs = 10_000
		full.CMedianNs = 1_000
		full.Ratio = 10
		s.Languages[0].Files[0].Axes[axisFull] = full
		findings := compareScoreboard(b, s, hardOpts([]string{"go"}))
		if len(findings) != 0 {
			t.Fatalf("exactly 10x findings: %#v", findings)
		}
	})
}

func TestHardGateRequiresScoreboard(t *testing.T) {
	cases := []struct {
		name         string
		path         string
		hardGateOnly bool
		requireAll   bool
		wantNonEmpty bool
		wantSubstr   string
	}{
		{name: "hard only without path", path: "", hardGateOnly: true, wantNonEmpty: true, wantSubstr: "-hard-gate-only requires -scoreboard"},
		{name: "hard only whitespace path", path: "  \t ", hardGateOnly: true, wantNonEmpty: true, wantSubstr: "-hard-gate-only requires -scoreboard"},
		{name: "require all without path", path: "", requireAll: true, wantNonEmpty: true, wantSubstr: "-require-all-budget-langs requires -scoreboard"},
		{name: "ordinary budget validation", path: "", wantNonEmpty: false},
		{name: "hard only with path", path: "scoreboard.json", hardGateOnly: true, wantNonEmpty: false},
	}
	for _, tc := range cases {
		got := missingScoreboardFlagError(tc.path, tc.hardGateOnly, tc.requireAll)
		if tc.wantNonEmpty && got == "" {
			t.Errorf("%s: expected missing scoreboard error", tc.name)
		}
		if !tc.wantNonEmpty && got != "" {
			t.Errorf("%s: unexpected missing scoreboard error %q", tc.name, got)
		}
		if tc.wantSubstr != "" && !strings.Contains(got, tc.wantSubstr) {
			t.Errorf("%s: error %q missing %q", tc.name, got, tc.wantSubstr)
		}
	}

	// Hard-only with a complete v2 scoreboard path is allowed by flag
	// validation and passes the hard-gate comparison.
	{
		b := testBudget()
		s := testScoreboard(1.5, 0, 0)
		makeV2FullBoard(s)
		if msg := missingScoreboardFlagError("scoreboard.json", true, false); msg != "" {
			t.Fatalf("hard-only with complete v2 scoreboard path: unexpected error %q", msg)
		}
		if findings := compareScoreboard(b, s, compareOptions{StrictConfig: true, HardGateOnly: true}); len(findings) != 0 {
			t.Fatalf("hard-only with complete v2 scoreboard: findings %#v", findings)
		}
	}

	for _, tc := range []struct{ name, mode, want string }{
		{name: "subprocess hard only without path", mode: "hard-only-without-scoreboard", want: "-hard-gate-only requires -scoreboard"},
		{name: "subprocess hard only whitespace path", mode: "hard-only-whitespace-scoreboard", want: "-hard-gate-only requires -scoreboard"},
	} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestHardGateRequiresScoreboardHelper$", "-test.count=1", "-test.v")
		cmd.Env = append(os.Environ(), "GTS_PERF_SCAN_BUDGET_HELPER="+tc.mode)
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Errorf("%s: expected nonzero exit, output:\n%s", tc.name, out)
		}
		if !strings.Contains(string(out), tc.want) {
			t.Errorf("%s: output %q missing %q", tc.name, out, tc.want)
		}
		if strings.Contains(string(out), "outcome: `PASS`") {
			t.Errorf("%s: output contains passing verdict:\n%s", tc.name, out)
		}
	}
}

func TestHardGateRequiresScoreboardHelper(t *testing.T) {
	// Exercise the real main() wiring, not just requireScoreboardPath:
	// deleting the requireScoreboardPath call in main must make the
	// subprocess print a PASS verdict and exit 0, failing the parent.
	mode := os.Getenv("GTS_PERF_SCAN_BUDGET_HELPER")
	switch mode {
	case "":
		t.Skip("helper only runs as a subprocess")
	case "hard-only-without-scoreboard", "hard-only-whitespace-scoreboard":
	default:
		t.Fatalf("unknown helper mode %q", mode)
	}
	budgetPath := filepath.Join("..", "..", "perf_scan", "perf_ratio_budgets.json")
	os.Args = []string{os.Args[0], "-budget", budgetPath, "-hard-gate-only"}
	if mode == "hard-only-whitespace-scoreboard" {
		os.Args = append(os.Args, "-scoreboard", "  \t ")
	}
	main()
}

func TestHardGateRequireAllWithLanguageFilter(t *testing.T) {
	t.Run("require all still applies with langs filter", func(t *testing.T) {
		b := testBudget()
		b.Languages["python"] = b.Languages["go"]
		s := testScoreboard(1.5, 0, 0)
		makeV2FullBoard(s)
		findings := compareScoreboard(b, s, compareOptions{
			Languages:             []string{"go"},
			RequireAllBudgetLangs: true,
			StrictConfig:          true,
			HardGateOnly:          true,
		})
		if got := renderFindingKeys(findings); !strings.Contains(got, "python::scoreboard") {
			t.Fatalf("findings %q missing missing-python failure (%#v)", got, findings)
		}
	})

	t.Run("require all passes when every budgeted language present", func(t *testing.T) {
		b := testBudget()
		b.Languages["python"] = b.Languages["go"]
		s := testScoreboard(1.5, 0, 0)
		makeV2FullBoard(s)
		s.Languages = append(s.Languages, scoreboardLang{
			Language:      "python",
			Status:        statusOK,
			FilesSelected: 1,
			FilesMeasured: 1,
			Files: []scoreboardFileRow{{Path: "x.py", Axes: map[string]scoreboardFileAxis{
				axisFull: {Status: statusOK, GoMedianNs: 1000, CMedianNs: 1000, Ratio: 1},
			}}},
		})
		s.Gate.FilesExpected = 2
		s.Gate.FilesMeasured = 2
		s.Gate.FullFilesEvaluated = 2
		findings := compareScoreboard(b, s, compareOptions{
			Languages:             []string{"go"},
			RequireAllBudgetLangs: true,
			StrictConfig:          true,
			HardGateOnly:          true,
		})
		if len(findings) != 0 {
			t.Fatalf("complete board must pass, findings: %#v", findings)
		}
	})
}

func TestHardGateDuplicateUnrequestedRowsCannotSatisfyFleetCoverage(t *testing.T) {
	validRow := func(lang, path string) scoreboardLang {
		return scoreboardLang{
			Language:      lang,
			Status:        statusOK,
			FilesSelected: 1,
			FilesMeasured: 1,
			Files: []scoreboardFileRow{{Path: path, Axes: map[string]scoreboardFileAxis{
				axisFull: {Status: statusOK, GoMedianNs: 1000, CMedianNs: 1000, Ratio: 1},
			}}},
		}
	}
	fleetBoard := func(rows []scoreboardLang) *scoreboardFile {
		s := testScoreboard(1.5, 0, 0)
		makeV2FullBoard(s)
		s.Config.RequireFleet = true
		s.Corpus.LockLanguages = 3
		s.Corpus.SelectedLanguages = 3
		s.Languages = append([]scoreboardLang{s.Languages[0]}, rows...)
		s.Gate.FilesExpected = len(s.Languages)
		s.Gate.FilesMeasured = len(s.Languages)
		s.Gate.FullFilesEvaluated = len(s.Languages)
		return s
	}
	opts := compareOptions{Languages: []string{"go"}, StrictConfig: true, HardGateOnly: true}

	t.Run("duplicate unrequested rows fail", func(t *testing.T) {
		python := validRow("python", "x.py")
		s := fleetBoard([]scoreboardLang{python, python})
		findings := compareScoreboard(testBudget(), s, opts)
		if got := renderFindingKeys(findings); !strings.Contains(got, "python::scoreboard.duplicate_language") {
			t.Fatalf("findings %q missing duplicate-python failure (%#v)", got, findings)
		}
	})

	t.Run("distinct fleet rows pass", func(t *testing.T) {
		s := fleetBoard([]scoreboardLang{validRow("python", "x.py"), validRow("rust", "x.rs")})
		findings := compareScoreboard(testBudget(), s, opts)
		if len(findings) != 0 {
			t.Fatalf("distinct fleet board must pass, findings: %#v", findings)
		}
	})

	t.Run("unnamed row cannot satisfy fleet coverage", func(t *testing.T) {
		for _, lang := range []string{"", "  "} {
			s := fleetBoard([]scoreboardLang{validRow("python", "x.py"), validRow(lang, "x.rs")})
			findings := compareScoreboard(testBudget(), s, opts)
			if got := renderFindingKeys(findings); !strings.Contains(got, "::scoreboard.language") {
				t.Fatalf("language %q: findings %q missing unnamed-row failure (%#v)", lang, got, findings)
			}
		}
	})
}

// FU-062: the non-hard require-all path must still flag a budgeted
// language omitted from a filtered comparison.
func TestNonHardRequireAllBudgetLangsWithFilter(t *testing.T) {
	b := testBudget()
	b.Languages["python"] = b.Languages["go"]
	s := testScoreboard(2.5, 0, 0)
	findings := compareScoreboard(b, s, compareOptions{
		Languages:             []string{"go"},
		RequireAllBudgetLangs: true,
		StrictConfig:          true,
	})
	if got := renderFindingKeys(findings); !strings.Contains(got, "python::scoreboard") {
		t.Fatalf("findings %q missing missing-python failure (%#v)", got, findings)
	}
}

// FU-063: a -langs filter naming a language that is neither budgeted
// nor on the board must not compare nothing and still pass.
func TestNonHardFilterUnbudgetedMissingLanguage(t *testing.T) {
	b := testBudget()
	s := testScoreboard(2.5, 0, 0)
	findings := compareScoreboard(b, s, compareOptions{
		Languages:    []string{"pyhton"},
		StrictConfig: true,
	})
	got := renderFindingKeys(findings)
	if !strings.Contains(got, "pyhton::scoreboard") {
		t.Fatalf("findings %q missing missing-pyhton failure (%#v)", got, findings)
	}
	if !strings.Contains(got, "::compared_languages") {
		t.Fatalf("findings %q missing compared-languages failure (%#v)", got, findings)
	}
}
