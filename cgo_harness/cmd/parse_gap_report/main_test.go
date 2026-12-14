//go:build cgo && treesitter_c_parity

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

func TestFormatHighlightCaptureMismatchIncludesCountsAndFirstCaptures(t *testing.T) {
	onlyGo := []highlightCapture{
		{Name: "keyword", StartByte: 10, EndByte: 15},
		{Name: "type", StartByte: 20, EndByte: 24},
	}
	onlyC := []highlightCapture{
		{Name: "function", StartByte: 30, EndByte: 38},
	}

	got := formatHighlightCaptureMismatch(onlyGo, onlyC)
	want := "capture mismatch go_only=2 c_only=1 first_go_only=@keyword[10:15] first_c_only=@function[30:38]"
	if got != want {
		t.Fatalf("mismatch detail = %q, want %q", got, want)
	}
}

func TestDiffHighlightCaptures(t *testing.T) {
	goCaps := []highlightCapture{
		{Name: "keyword", StartByte: 0, EndByte: 5},
		{Name: "type", StartByte: 6, EndByte: 9},
	}
	cCaps := []highlightCapture{
		{Name: "keyword", StartByte: 0, EndByte: 5},
		{Name: "function", StartByte: 6, EndByte: 9},
	}

	onlyGo, onlyC := diffHighlightCaptures(goCaps, cCaps)
	if len(onlyGo) != 1 || onlyGo[0] != goCaps[1] {
		t.Fatalf("onlyGo = %#v, want %#v", onlyGo, []highlightCapture{goCaps[1]})
	}
	if len(onlyC) != 1 || onlyC[0] != cCaps[1] {
		t.Fatalf("onlyC = %#v, want %#v", onlyC, []highlightCapture{cCaps[1]})
	}
}

func TestCollectSamplesUsesRequestedLanguageOrder(t *testing.T) {
	root := t.TempDir()
	rubyPath := filepath.Join(root, "a.rb")
	tsPath := filepath.Join(root, "a.ts")
	if err := os.WriteFile(rubyPath, []byte("puts 'x'\n"), 0o644); err != nil {
		t.Fatalf("write ruby sample: %v", err)
	}
	if err := os.WriteFile(tsPath, []byte("const x = 1;\n"), 0o644); err != nil {
		t.Fatalf("write typescript sample: %v", err)
	}

	manifest := corpusManifest{Sets: []corpusSetSpec{
		{Name: "ruby", Language: "ruby", Files: []string{rubyPath}},
		{Name: "typescript", Language: "typescript", Files: []string{tsPath}},
	}}
	selected := map[string]struct{}{"ruby": {}, "typescript": {}}

	samples, err := collectSamples(root, manifest, selected, []string{"typescript", "ruby"})
	if err != nil {
		t.Fatalf("collectSamples: %v", err)
	}
	if len(samples) != 2 {
		t.Fatalf("samples length = %d, want 2", len(samples))
	}
	if got, want := samples[0].Language, "typescript"; got != want {
		t.Fatalf("first language = %q, want %q", got, want)
	}
}

func TestRenderSummaryUsesRequestedLanguageOrder(t *testing.T) {
	rows := []reportRow{
		{Language: "ruby", Sample: "ruby.rb", Mode: "cgo_full", MedianNS: 10},
		{Language: "ruby", Sample: "ruby.rb", Mode: "go_full", MedianNS: 10},
		{Language: "typescript", Sample: "a.ts", Mode: "cgo_full", MedianNS: 10},
		{Language: "typescript", Sample: "a.ts", Mode: "go_full", MedianNS: 10},
		{Language: "php", Sample: "a.php", Mode: "cgo_full", MedianNS: 10},
		{Language: "php", Sample: "a.php", Mode: "go_full", MedianNS: 10},
	}

	summary := renderSummary(rows, []string{"typescript", "php", "ruby"})
	ts := strings.Index(summary, "| typescript |")
	php := strings.Index(summary, "| php |")
	ruby := strings.Index(summary, "| ruby |")
	if ts < 0 || php < 0 || ruby < 0 {
		t.Fatalf("summary missing rows:\n%s", summary)
	}
	if !(ts < php && php < ruby) {
		t.Fatalf("summary order mismatch:\n%s", summary)
	}
}

func TestCleanErrorFileCountsSplitsUniqueSamplesByCleanliness(t *testing.T) {
	rows := []reportRow{
		{Language: "kdl", Sample: "clean1.kdl", Mode: "cgo_full", Parity: paritySummary{Clean: true}},
		{Language: "kdl", Sample: "clean1.kdl", Mode: "go_full", Parity: paritySummary{Clean: true}},
		{Language: "kdl", Sample: "clean2.kdl", Mode: "cgo_full", Parity: paritySummary{Clean: true}},
		{Language: "kdl", Sample: "clean2.kdl", Mode: "go_full", Parity: paritySummary{Clean: true}},
		{Language: "kdl", Sample: "err1.kdl", Mode: "cgo_full", Parity: paritySummary{Clean: false}},
		{Language: "kdl", Sample: "err1.kdl", Mode: "go_full", Parity: paritySummary{Clean: false}},
		{Language: "other", Sample: "x.other", Mode: "go_full", Parity: paritySummary{Clean: false}},
	}

	clean, errorCount := cleanErrorFileCounts(rows, "kdl")
	if clean != 2 {
		t.Fatalf("clean = %d, want 2", clean)
	}
	if errorCount != 1 {
		t.Fatalf("errorCount = %d, want 1", errorCount)
	}
}

func TestFileShareStringFormatsPercentageOrNA(t *testing.T) {
	if got, want := fileShareString(0, 0), "n/a"; got != want {
		t.Fatalf("fileShareString(0,0) = %q, want %q", got, want)
	}
	if got, want := fileShareString(0, 3), "0.0%"; got != want {
		t.Fatalf("fileShareString(0,3) = %q, want %q", got, want)
	}
	if got, want := fileShareString(1, 3), "33.3%"; got != want {
		t.Fatalf("fileShareString(1,3) = %q, want %q", got, want)
	}
	if got, want := fileShareString(3, 3), "100.0%"; got != want {
		t.Fatalf("fileShareString(3,3) = %q, want %q", got, want)
	}
}

func TestRenderSummaryReportsCleanAndErrorRatiosSeparately(t *testing.T) {
	rows := []reportRow{
		{Language: "kdl", Sample: "clean1.kdl", Mode: "cgo_full", MedianNS: 10, Parity: paritySummary{Clean: true}},
		{Language: "kdl", Sample: "clean1.kdl", Mode: "go_full", MedianNS: 15, Parity: paritySummary{Clean: true}},
		{Language: "kdl", Sample: "clean2.kdl", Mode: "cgo_full", MedianNS: 10, Parity: paritySummary{Clean: true}},
		{Language: "kdl", Sample: "clean2.kdl", Mode: "go_full", MedianNS: 17, Parity: paritySummary{Clean: true}},
		{Language: "kdl", Sample: "err1.kdl", Mode: "cgo_full", MedianNS: 10, Parity: paritySummary{Clean: false}},
		{Language: "kdl", Sample: "err1.kdl", Mode: "go_full", MedianNS: 1000, Parity: paritySummary{Clean: false}},
	}

	summary := renderSummary(rows, []string{"kdl"})

	// Combined ratio mixes clean and error samples: (15+17+1000)/(10+10+10) = 34.40x.
	if !strings.Contains(summary, "34.40x") {
		t.Fatalf("summary missing combined ratio 34.40x:\n%s", summary)
	}
	// Clean-only ratio should isolate the two well-behaved files: (15+17)/(10+10) = 1.60x.
	if !strings.Contains(summary, "1.60x") {
		t.Fatalf("summary missing clean_ratio 1.60x:\n%s", summary)
	}
	// Error-only ratio should isolate the single error-bearing file: 1000/10 = 100.00x.
	if !strings.Contains(summary, "100.00x") {
		t.Fatalf("summary missing error_ratio 100.00x:\n%s", summary)
	}
	// Two clean files, one error file, so error share is 1/3.
	if !strings.Contains(summary, "33.3%") {
		t.Fatalf("summary missing error_share 33.3%%:\n%s", summary)
	}
}

func TestStatsFromRuntimeReportsMemoryBudgetAndArena(t *testing.T) {
	stats := statsFromRuntime(gotreesitter.ParseRuntime{
		MemoryBudgetStopSource: "runtime_heap",
		RuntimeHeapGrowthBytes: 567,
		RuntimeSysGrowthBytes:  890,
		ArenaBytesAllocated:    2000,
	})

	if got, want := stats.MemoryBudgetStopSource, "runtime_heap"; got != want {
		t.Fatalf("MemoryBudgetStopSource = %q, want %q", got, want)
	}
	if got, want := stats.RuntimeHeapGrowthB, uint64(567); got != want {
		t.Fatalf("RuntimeHeapGrowthB = %d, want %d", got, want)
	}
	if got, want := stats.RuntimeSysGrowthB, uint64(890); got != want {
		t.Fatalf("RuntimeSysGrowthB = %d, want %d", got, want)
	}
	if got, want := stats.ArenaCapacityB, int64(2000); got != want {
		t.Fatalf("ArenaCapacityB = %d, want %d", got, want)
	}

	payload, err := json.Marshal(stats)
	if err != nil {
		t.Fatalf("marshal stats: %v", err)
	}
	jsonText := string(payload)
	for _, field := range []string{
		`"memory_budget_stop_source":"runtime_heap"`,
		`"runtime_heap_growth_b":567`,
		`"runtime_sys_growth_b":890`,
		`"arena_capacity_b":2000`,
	} {
		if !strings.Contains(jsonText, field) {
			t.Fatalf("marshal stats = %s, missing %s", jsonText, field)
		}
	}
}

func TestRunGoEditReportsIncrementalAttribution(t *testing.T) {
	lang := grammars.RustLanguage()
	r := &runner{
		name:     "rust",
		goLang:   lang,
		goParser: gotreesitter.NewParser(lang),
		support: grammars.ParseSupport{
			Name:    "rust",
			Backend: grammars.ParseBackendDFA,
		},
	}

	source := []byte(strings.Repeat("// comment abc\nfn main() { let value = 12345; }\n", 32))
	edits := []editSpec{{Language: "rust", Name: "function_body_single_byte", Selector: "first_function_body", Edit: map[string]string{"kind": "replace_middle_byte", "text": "x"}}}
	stats, err := runGoEdit(r, source, edits, false)
	if err != nil {
		t.Fatalf("runGoEdit: %v", err)
	}
	if stats.SetupParseNS <= 0 {
		t.Fatalf("SetupParseNS = %d, want > 0", stats.SetupParseNS)
	}
	if stats.TreeEditNS <= 0 {
		t.Fatalf("TreeEditNS = %d, want > 0", stats.TreeEditNS)
	}
	if stats.ParseWallNS != stats.IncrementalReuseNS+stats.IncrementalReparseNS {
		t.Fatalf("ParseWallNS = %d, want reuse + reparse = %d", stats.ParseWallNS, stats.IncrementalReuseNS+stats.IncrementalReparseNS)
	}
	if stats.EditFixture != "function_body_single_byte" || stats.EditReplacement != "x" {
		t.Fatalf("edit fixture = %q replacement=%q, want function_body_single_byte/x", stats.EditFixture, stats.EditReplacement)
	}
	if stats.EditedSHA256 == "" || stats.EditedSHA256 == stats.EditOriginalSHA256 {
		t.Fatalf("edited sha = %q original = %q, want distinct non-empty", stats.EditedSHA256, stats.EditOriginalSHA256)
	}
}

func TestRequiredParityCoverage(t *testing.T) {
	root := t.TempDir()
	missing := filepath.Join(root, "nope.go")
	if _, err := filesForSet(root, corpusSetSpec{Name: "go_real", Language: "go", Files: []string{missing}}); err == nil || !strings.Contains(err.Error(), "nope.go") {
		t.Fatalf("filesForSet missing declared file err = %v, want path-specific error naming nope.go", err)
	}
	missingRoot := filepath.Join(root, "missingroot")
	if _, err := filesForSet(root, corpusSetSpec{Name: "go_real", Language: "go", Root: missingRoot}); err == nil || !strings.Contains(err.Error(), "missingroot") {
		t.Fatalf("filesForSet missing root err = %v, want error naming missingroot", err)
	}
	manifest := corpusManifest{Sets: []corpusSetSpec{{Name: "go_real", Language: "go", Root: missingRoot}}}
	if _, err := collectSamples(root, manifest, map[string]struct{}{"go": {}}, []string{"go"}); err == nil || !strings.Contains(err.Error(), "missingroot") {
		t.Fatalf("collectSamples missing root err = %v, want error naming missingroot", err)
	}
	// Omitted required language.
	if err := validateRequiredLangs([]string{"python"}, []string{"go"}); err == nil || !strings.Contains(err.Error(), "python") {
		t.Fatalf("validateRequiredLangs omitted err = %v, want naming python", err)
	}
	goSample := sample{Language: "go", Set: "go_real", RelPath: "a.go"}
	// Unavailable backend / C init error surfaces as setup failure with
	// zero completed comparisons.
	cov := newParityCoverage([]string{"go"}, []sample{goSample})
	cov.recordSetupFailure("go", errors.New("load C oracle language: boom"))
	if err := cov.requirementError(); err == nil || !strings.Contains(err.Error(), `"go"`) || !strings.Contains(err.Error(), "zero completed") {
		t.Fatalf("setup-failure coverage err = %v, want go zero-completed failure", err)
	}
	// Entirely failed setup.
	cov = newParityCoverage([]string{"go"}, []sample{goSample, goSample})
	cov.recordSetupFailure("go", errors.New("backend unsupported"))
	cov.recordSetupFailure("go", errors.New("backend unsupported"))
	if err := cov.requirementError(); err == nil || cov.snapshot()["go"].Compared != 0 {
		t.Fatalf("all-setup-failed coverage err = %v snapshot=%+v, want failure with compared=0", err, cov.snapshot()["go"])
	}
	// One valid language plus one empty required language.
	cov = newParityCoverage([]string{"go", "python"}, []sample{goSample})
	cov.recordParity("go", paritySummary{Compared: true})
	if err := cov.requirementError(); err == nil || !strings.Contains(err.Error(), "python") || strings.Contains(err.Error(), `"go"`) {
		t.Fatalf("valid+empty coverage err = %v, want only python named", err)
	}
	// Required parity failure is not suppressed (allow-parity-fail relaxes
	// only ordinary failures; requirementError has no allow escape).
	cov = newParityCoverage([]string{"go"}, []sample{goSample})
	cov.recordParity("go", paritySummary{Compared: true, Error: "deep mismatch"})
	if err := cov.requirementError(); err == nil || !strings.Contains(err.Error(), "deep mismatch") {
		t.Fatalf("required parity failure coverage err = %v, want naming go with cause", err)
	}
	// Complete passing coverage.
	cov = newParityCoverage([]string{"go"}, []sample{goSample})
	cov.recordParity("go", paritySummary{Compared: true})
	if err := cov.requirementError(); err != nil {
		t.Fatalf("passing coverage err = %v, want nil", err)
	}
	// Gate operation with zero comparisons and no required langs.
	cov = newParityCoverage(nil, []sample{goSample})
	if err := cov.validate(true); err == nil {
		t.Fatal("gate-only zero comparisons err = nil, want failure")
	}
	// Gate operation with a completed comparison passes.
	cov.recordParity("go", paritySummary{Compared: true})
	if err := cov.validate(true); err != nil {
		t.Fatalf("gate-only with comparison err = %v, want nil", err)
	}
}

func TestReportRowsCountCompletedIterations(t *testing.T) {
	common := commonFields{}
	s := sample{Language: "go", Set: "go_real", RelPath: "x.go", Bytes: 3}
	row := buildRow(common, s, "go_full", 10, paritySummary{}, runMeasurement{err: errors.New("boom")})
	if row.Iterations != 0 {
		t.Fatalf("first failure Iterations = %d, want 0", row.Iterations)
	}
	row = buildRow(common, s, "go_full", 10, paritySummary{}, runMeasurement{durations: []int64{5, 7}, err: errors.New("boom")})
	if row.Iterations != 2 {
		t.Fatalf("failure after two successes Iterations = %d, want 2", row.Iterations)
	}
	row = gateRow(common, s, 10, paritySummary{})
	if row.Iterations != 0 {
		t.Fatalf("gate-only Iterations = %d, want 0", row.Iterations)
	}
	durations := make([]int64, 10)
	for i := range durations {
		durations[i] = int64(i + 1)
	}
	row = buildRow(common, s, "go_full", 10, paritySummary{}, runMeasurement{durations: durations})
	if row.Iterations != 10 {
		t.Fatalf("full success Iterations = %d, want 10", row.Iterations)
	}
	row = errorRow(common, s, "setup", 10, errors.New("setup boom"))
	if row.Iterations != 0 {
		t.Fatalf("setup error Iterations = %d, want 0", row.Iterations)
	}
	if row.RequestedIterations != 10 {
		t.Fatalf("setup error RequestedIterations = %d, want 10", row.RequestedIterations)
	}
	row = gateRow(common, s, 7, paritySummary{})
	if row.Iterations != 0 || row.RequestedIterations != 7 {
		t.Fatalf("gate row iterations=%d requested=%d, want 0/7", row.Iterations, row.RequestedIterations)
	}
}

func TestQueryPhaseTimingBoolean(t *testing.T) {
	lang := grammars.GoLanguage()
	parser := gotreesitter.NewParser(lang)
	source := []byte("package p\nfunc f() int { return 1 }\n")
	tree, err := parser.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	r := &runner{goLang: lang}
	for _, tc := range []struct {
		env      string
		disabled bool
	}{
		{env: "", disabled: true},
		{env: "0", disabled: true},
		{env: "false", disabled: true},
		{env: "1", disabled: false},
		{env: "true", disabled: false},
	} {
		t.Run("env="+tc.env, func(t *testing.T) {
			t.Setenv("GOT_PARSE_PHASE_TIMING", tc.env)
			enabled, err := resolveTimingBool(false, "GOT_PARSE_PHASE_TIMING")
			if err != nil {
				t.Fatal(err)
			}
			r.phaseTiming = enabled
			calls := 0
			origNow := queryPhaseNow
			queryPhaseNow = func() time.Time {
				calls++
				return time.Now()
			}
			t.Cleanup(func() { queryPhaseNow = origNow })
			_, timing, err := runGoQuery(r, tree, source, "(function_declaration) @fn")
			if err != nil {
				t.Fatal(err)
			}
			total := timing.compileNS + timing.execNS + timing.rootNS + timing.cursorNS
			if tc.disabled && (total != 0 || calls != 0) {
				t.Fatalf("disabled env %q timing total = %d clock calls=%d, want 0/0 (%+v)", tc.env, total, calls, timing)
			}
			if !tc.disabled && (total == 0 || calls == 0) {
				t.Fatalf("enabled env %q timing total = %d clock calls=%d, want >0/>0", tc.env, total, calls)
			}
		})
	}
	t.Run("unsupported", func(t *testing.T) {
		t.Setenv("GOT_PARSE_PHASE_TIMING", "yes")
		if _, err := resolveTimingBool(false, "GOT_PARSE_PHASE_TIMING"); err == nil {
			t.Fatal("resolveTimingBool(yes) err = nil, want unsupported-value error")
		}
	})
	t.Run("unset", func(t *testing.T) {
		if old, ok := os.LookupEnv("GOT_PARSE_PHASE_TIMING"); ok {
			t.Cleanup(func() { _ = os.Setenv("GOT_PARSE_PHASE_TIMING", old) })
		} else {
			t.Cleanup(func() { _ = os.Unsetenv("GOT_PARSE_PHASE_TIMING") })
		}
		_ = os.Unsetenv("GOT_PARSE_PHASE_TIMING")
		enabled, err := resolveTimingBool(false, "GOT_PARSE_PHASE_TIMING")
		if err != nil || enabled {
			t.Fatalf("resolveTimingBool(unset) = %v, %v, want false/nil", enabled, err)
		}
	})
}

func TestParseGapRejectsUnavailableModes(t *testing.T) {
	lang := grammars.GoLanguage()
	r := &runner{
		name:     "go",
		goLang:   lang,
		goParser: gotreesitter.NewParser(lang),
		support:  grammars.ParseSupport{Name: "go", Backend: grammars.ParseBackendDFA},
	}
	source := []byte("package p\nfunc f() int { return 1 }\n")
	for _, mode := range []string{"go_no_tree", "go_no_compat"} {
		_, err := runModeOnce(r, mode, source, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "unavailable") {
			t.Fatalf("mode %q err = %v, want unavailable-mode error", mode, err)
		}
		if err := validateModes([]string{mode}); err == nil || !strings.Contains(err.Error(), "unavailable") {
			t.Fatalf("validateModes(%q) = %v, want unavailable error", mode, err)
		}
	}
	for _, mode := range splitCSV(defaultModesFlag) {
		if retiredModes[mode] {
			t.Fatalf("default modes contain retired mode %q", mode)
		}
	}
	if err := validateModes(splitCSV(defaultModesFlag)); err != nil {
		t.Fatalf("default modes rejected: %v", err)
	}
	if err := validateModes([]string{"go_full", "cgo_full"}); err != nil {
		t.Fatalf("supported modes rejected: %v", err)
	}
}

func TestParseGapInstrumentationAdmission(t *testing.T) {
	cases := []struct {
		name                           string
		arena, equiv, runtime, wantErr bool
		reduce, action                 bool
		errWant                        string
	}{
		{name: "arena", arena: true, errWant: "--arena-breakdown"},
		{name: "equiv", equiv: true, errWant: "--equiv-counters"},
		{name: "runtime", runtime: true, errWant: "--runtime-audit"},
		{name: "reduce", reduce: true, errWant: "--reduce-timing"},
		{name: "action", action: true, errWant: "--action-timing"},
		{name: "none"},
	}
	for _, tc := range cases {
		err := validateInstrumentationAdmission(tc.arena, tc.equiv, tc.runtime, tc.reduce, tc.action)
		if tc.errWant != "" {
			if err == nil || !strings.Contains(err.Error(), "unsupported") || !strings.Contains(err.Error(), tc.errWant) {
				t.Fatalf("case %s err = %v, want unsupported naming %s", tc.name, err, tc.errWant)
			}
			continue
		}
		if err != nil {
			t.Fatalf("case %s err = %v, want nil for working/no instrumentation", tc.name, err)
		}
	}
	t.Run("env reduce timing", func(t *testing.T) {
		t.Setenv("GOT_PARSE_REDUCE_TIMING", "1")
		err := validateTimingEnvAdmission(false, false)
		if err == nil || !strings.Contains(err.Error(), "unsupported") || !strings.Contains(err.Error(), "--reduce-timing") {
			t.Fatalf("validateTimingEnvAdmission with GOT_PARSE_REDUCE_TIMING=1 err = %v, want unsupported naming --reduce-timing", err)
		}
	})
	t.Run("env action timing", func(t *testing.T) {
		t.Setenv("GOT_PARSE_ACTION_TIMING", "1")
		err := validateTimingEnvAdmission(false, false)
		if err == nil || !strings.Contains(err.Error(), "unsupported") || !strings.Contains(err.Error(), "--action-timing") {
			t.Fatalf("validateTimingEnvAdmission with GOT_PARSE_ACTION_TIMING=1 err = %v, want unsupported naming --action-timing", err)
		}
	})
	t.Run("env timing disabled", func(t *testing.T) {
		t.Setenv("GOT_PARSE_REDUCE_TIMING", "0")
		t.Setenv("GOT_PARSE_ACTION_TIMING", "false")
		if err := validateTimingEnvAdmission(false, false); err != nil {
			t.Fatalf("validateTimingEnvAdmission with timing env disabled err = %v, want nil", err)
		}
	})
}

func TestEditModeUsesDeclaredFixture(t *testing.T) {
	lang := grammars.GoLanguage()
	r := &runner{
		name:     "go",
		goLang:   lang,
		goParser: gotreesitter.NewParser(lang),
		support:  grammars.ParseSupport{Name: "go", Backend: grammars.ParseBackendDFA},
	}
	source := []byte("package p\nfunc add(a int, b int) int { return a + b }\n")
	if _, err := runModeOnce(r, "go_edit", source, nil, nil); err == nil {
		t.Fatal("go_edit with no fixture err = nil, want unavailable fixture error")
	}
	edits := []editSpec{{Language: "go", Name: "bad", Selector: "first_class_body", Edit: map[string]string{"kind": "replace_middle_byte", "text": "x"}}}
	if _, err := runModeOnce(r, "go_edit", source, nil, edits); err == nil {
		t.Fatal("go_edit with unknown selector err = nil, want unsupported selector error")
	}
	valid := []editSpec{{Language: "go", Name: "function_body_single_byte", Selector: "first_function_body", Edit: map[string]string{"kind": "replace_middle_byte", "text": "x"}}}
	resolved, err := resolveEdit(r, source, valid)
	if err != nil {
		t.Fatalf("resolveEdit valid: %v", err)
	}
	if !strings.HasPrefix(string(resolved.EditedSource), "package p\n") {
		t.Fatalf("edited source lost package prefix: %q", resolved.EditedSource)
	}
	if resolved.Start < resolved.BodyStart || resolved.Start >= resolved.BodyEnd {
		t.Fatalf("edit start %d outside body [%d,%d)", resolved.Start, resolved.BodyStart, resolved.BodyEnd)
	}
	if resolved.EditedSource[resolved.Start] != 'x' || source[resolved.Start] == 'x' {
		t.Fatalf("edited byte = %q original = %q, want x replacing a different byte", resolved.EditedSource[resolved.Start], source[resolved.Start])
	}
	if string(resolved.EditedSource[:resolved.Start]) != string(source[:resolved.Start]) {
		t.Fatal("edited source prefix before edit differs from original")
	}
	origSum := sha256.Sum256(source)
	editSum := sha256.Sum256(resolved.EditedSource)
	if resolved.OriginalSHA != hex.EncodeToString(origSum[:]) || resolved.EditedSHA != hex.EncodeToString(editSum[:]) {
		t.Fatalf("hashes original=%s edited=%s, want %s/%s", resolved.OriginalSHA, resolved.EditedSHA, hex.EncodeToString(origSum[:]), hex.EncodeToString(editSum[:]))
	}
	// Changing the declared replacement text changes the edited hash.
	validY := []editSpec{{Language: "go", Name: "function_body_single_byte", Selector: "first_function_body", Edit: map[string]string{"kind": "replace_middle_byte", "text": "y"}}}
	resolvedY, err := resolveEdit(r, source, validY)
	if err != nil {
		t.Fatalf("resolveEdit y: %v", err)
	}
	if resolvedY.EditedSource[resolvedY.Start] != 'y' || resolvedY.EditedSHA == resolved.EditedSHA {
		t.Fatalf("y edit byte=%q sha=%s, want y with different sha than x edit %s", resolvedY.EditedSource[resolvedY.Start], resolvedY.EditedSHA, resolved.EditedSHA)
	}
	// Unsupported kind and ambiguous entries fail.
	badKind := []editSpec{{Language: "go", Name: "badkind", Selector: "first_function_body", Edit: map[string]string{"kind": "delete", "text": "x"}}}
	if _, err := resolveEdit(r, source, badKind); err == nil {
		t.Fatal("resolveEdit bad kind err = nil, want unsupported kind error")
	}
	if _, err := resolveEdit(r, source, append(valid, valid...)); err == nil {
		t.Fatal("resolveEdit ambiguous err = nil, want ambiguous error")
	}
	stats, err := runModeOnce(r, "go_edit", source, nil, valid)
	if err != nil {
		t.Fatalf("runModeOnce go_edit valid: %v", err)
	}
	if stats.EditFixture != "function_body_single_byte" || stats.EditReplacement != "x" || stats.EditStartByte != resolved.Start || stats.EditedSHA256 != resolved.EditedSHA {
		t.Fatalf("stats edit = %+v, want fixture/replacement/start/sha matching resolved", stats)
	}
	// Measurement stages: validation once, then prepare before execute
	// for every iteration (setup is outside the timed execute section).
	var stages []string
	editMeasureStageHook = func(stage string) { stages = append(stages, stage) }
	defer func() { editMeasureStageHook = nil }()
	m := measureMode(r, "go_edit", source, 2, nil, valid)
	if m.err != nil {
		t.Fatalf("measureMode go_edit: %v", m.err)
	}
	if len(m.durations) != 2 {
		t.Fatalf("measureMode durations = %d, want 2", len(m.durations))
	}
	wantStages := []string{"validate", "prepare", "execute", "prepare", "execute"}
	if strings.Join(stages, ",") != strings.Join(wantStages, ",") {
		t.Fatalf("measure stages = %v, want %v", stages, wantStages)
	}
	if m.runtime.SetupParseNS <= 0 || m.runtime.TreeEditNS <= 0 {
		t.Fatalf("measure runtime setup=%d treeEdit=%d, want both > 0", m.runtime.SetupParseNS, m.runtime.TreeEditNS)
	}
}

func TestAllDeclaredQueriesAreCompared(t *testing.T) {
	t.Chdir("../..")
	r, err := runnerForLanguage("go", registryEntries(), map[string]*runner{}, 0)
	if err != nil {
		t.Fatalf("runnerForLanguage: %v", err)
	}
	defer r.close()
	source := []byte("package p\nfunc add(a int, b int) int { return a + b }\n")
	valid1 := querySpec{Language: "go", Name: "funcs", Query: "(function_declaration) @fn"}
	valid2 := querySpec{Language: "go", Name: "idents", Query: "(identifier) @id"}
	invalid := querySpec{Language: "go", Name: "bad-second", Query: "(nonexistent_node_xyz) @x"}
	for _, queries := range [][]querySpec{{valid1, invalid}, {invalid, valid1}} {
		summary := computeParity(r, source, queries, false)
		if !strings.Contains(summary.Error, "bad-second") {
			t.Fatalf("computeParity order %v/%v error = %q, want named bad-second failure", queries[0].Name, queries[1].Name, summary.Error)
		}
	}
	summary := computeParity(r, source, []querySpec{valid1, valid2}, false)
	if summary.Error != "" || summary.Query == nil || !*summary.Query {
		t.Fatalf("computeParity valid queries = %+v, want query ok", summary)
	}
	tree, err := parseGo(r, source)
	if err != nil {
		t.Fatal(err)
	}
	c1, _, err := runGoQuery(r, tree, source, valid1.Query)
	if err != nil {
		t.Fatal(err)
	}
	c2, _, err := runGoQuery(r, tree, source, valid2.Query)
	if err != nil {
		t.Fatal(err)
	}
	tree.Release()
	stats, err := runModeOnce(r, "go_parse_query", source, []querySpec{valid1, valid2}, nil)
	if err != nil {
		t.Fatalf("runModeOnce go_parse_query: %v", err)
	}
	if stats.QueryCaptures != c1+c2 {
		t.Fatalf("QueryCaptures = %d, want sum %d+%d=%d", stats.QueryCaptures, c1, c2, c1+c2)
	}
	if stats.QueryCount != 2 || len(stats.QueryNames) != 2 || stats.QueryNames[0] != "funcs" || stats.QueryNames[1] != "idents" {
		t.Fatalf("QueryCount/Names = %d/%v, want 2/[funcs idents]", stats.QueryCount, stats.QueryNames)
	}
	// Timed mode with an invalid second query fails naming it.
	if _, err := runModeOnce(r, "go_parse_query", source, []querySpec{valid1, invalid}, nil); err == nil || !strings.Contains(err.Error(), "bad-second") {
		t.Fatalf("go_parse_query invalid second err = %v, want naming bad-second", err)
	}
	// Duplicate query names are rejected in both gate and timed modes.
	dup := []querySpec{valid1, {Language: "go", Name: "funcs", Query: valid2.Query}}
	if summary := computeParity(r, source, dup, false); !strings.Contains(summary.Error, "duplicate") || !strings.Contains(summary.Error, "funcs") {
		t.Fatalf("computeParity duplicate error = %q, want duplicate funcs", summary.Error)
	}
	if _, err := runModeOnce(r, "go_parse_query", source, dup, nil); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("go_parse_query duplicate err = %v, want duplicate error", err)
	}
}

func TestRenderSummaryUsesPairedSamples(t *testing.T) {
	rows := []reportRow{
		{Language: "go", Sample: "a.go", Mode: "cgo_full", MedianNS: 10, Parity: paritySummary{Clean: true}},
		{Language: "go", Sample: "a.go", Mode: "go_full", MedianNS: 100, Parity: paritySummary{Clean: true}},
		{Language: "go", Sample: "b.go", Mode: "cgo_full", MedianNS: 990, Parity: paritySummary{Clean: true}},
		{Language: "go", Sample: "b.go", Mode: "go_full", MedianNS: 0, Error: "boom", Parity: paritySummary{Clean: true}},
	}
	summary := renderSummary(rows, []string{"go"})
	if !strings.Contains(summary, "10.00x") {
		t.Fatalf("summary missing paired ratio 10.00x:\n%s", summary)
	}
	if strings.Contains(summary, "0.20x") {
		t.Fatalf("summary contains unpaired ratio 0.20x:\n%s", summary)
	}
	if !strings.Contains(summary, "matched=1") {
		t.Fatalf("summary missing matched=1 paired count:\n%s", summary)
	}
}

func TestExecuteEditIterationUsesStoredInputEditWithoutPointScans(t *testing.T) {
	lang := grammars.GoLanguage()
	r := &runner{
		name:     "go",
		goLang:   lang,
		goParser: gotreesitter.NewParser(lang),
		support:  grammars.ParseSupport{Name: "go", Backend: grammars.ParseBackendDFA},
	}
	source := []byte("package p\nfunc add(a int, b int) int { return a + b }\n")
	edits := []editSpec{{Language: "go", Name: "function_body_single_byte", Selector: "first_function_body", Edit: map[string]string{"kind": "replace_middle_byte", "text": "x"}}}
	resolved, err := resolveEdit(r, source, edits)
	if err != nil {
		t.Fatalf("resolveEdit: %v", err)
	}
	wantEdit := resolved.Candidate.inputEdit(source, resolved.EditedSource)
	if resolved.InputEdit != wantEdit {
		t.Fatalf("stored InputEdit = %+v, want %+v", resolved.InputEdit, wantEdit)
	}
	prep, err := prepareEditIteration(r, source)
	if err != nil {
		t.Fatalf("prepareEditIteration: %v", err)
	}
	pointAtByteCalls = 0
	if _, err := executeEditIteration(r, prep, source, &resolved, false); err != nil {
		t.Fatalf("executeEditIteration: %v", err)
	}
	if pointAtByteCalls != 0 {
		t.Fatalf("pointAtByte calls during executeEditIteration = %d, want 0", pointAtByteCalls)
	}
}

func TestParityCoverageTimingRunWithOnlySetupFailuresFails(t *testing.T) {
	cov := newParityCoverage(nil, []sample{{Language: "go", Set: "go_real", RelPath: "a.go"}})
	cov.recordSetupFailure("go", errors.New("backend unsupported"))
	err := cov.validate(false)
	if err == nil || !strings.Contains(err.Error(), "zero parity comparisons") {
		t.Fatalf("validate(false) err = %v, want zero parity comparisons (snapshot %+v)", err, cov.snapshot())
	}
}

func TestGoEditBodylessSampleIsNotModeFailure(t *testing.T) {
	t.Chdir("../..")
	r, err := runnerForLanguage("c", registryEntries(), map[string]*runner{}, 0)
	if err != nil {
		t.Fatalf("runnerForLanguage(c): %v", err)
	}
	defer r.close()
	edits := []editSpec{{Language: "c", Name: "c_function_body", Selector: "first_function_body", Edit: map[string]string{"kind": "replace_middle_byte", "text": "x"}}}
	bodylessSrc := []byte("int f(void);\n")
	normalSrc := []byte("int f(void) { char *s = \"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\"; return s[0]; }\n")
	makeSample := func(path string, src []byte) sample {
		sum := sha256.Sum256(src)
		return sample{Language: "c", Set: "c_real", RelPath: path, Bytes: len(src), Source: src, SHA256: hex.EncodeToString(sum[:])}
	}
	m := measureMode(r, "go_edit", bodylessSrc, 1, nil, edits)
	if m.err == nil || !errors.Is(m.err, errEditTargetAbsent) {
		t.Fatalf("bodyless go_edit err = %v, want errEditTargetAbsent", m.err)
	}
	common := commonFields{}
	modes := []string{"go_edit"}
	tracker := newEditModeTracker([]string{"c"}, modes)
	bodyless := runModesForSample(common, r, makeSample("decl.c", bodylessSrc), paritySummary{}, modes, 1, nil, edits, tracker)
	normal := runModesForSample(common, r, makeSample("def.c", normalSrc), paritySummary{}, modes, 1, nil, edits, tracker)
	if got := bodyless.modeFailures + normal.modeFailures; got != 0 {
		t.Fatalf("modeFailures = %d, want 0 (bodyless %+v normal %+v)", got, bodyless.rows, normal.rows)
	}
	if got := bodyless.editNotApplicable + normal.editNotApplicable; got != 1 {
		t.Fatalf("editNotApplicable = %d, want 1", got)
	}
	if len(bodyless.rows) != 1 || bodyless.rows[0].Blocker != "edit_not_applicable" {
		t.Fatalf("bodyless rows = %+v, want one edit_not_applicable row", bodyless.rows)
	}
	if len(normal.rows) != 1 || normal.rows[0].Blocker == "edit_not_applicable" || normal.rows[0].Error != "" {
		t.Fatalf("normal rows = %+v, want one applicable go_edit row", normal.rows)
	}
	if err := tracker.validate(); err != nil {
		t.Fatalf("tracker validate with one applicable sample = %v, want nil", err)
	}
	tracker2 := newEditModeTracker([]string{"c"}, modes)
	only := runModesForSample(common, r, makeSample("decl.c", bodylessSrc), paritySummary{}, modes, 1, nil, edits, tracker2)
	if only.modeFailures != 0 || only.editNotApplicable != 1 {
		t.Fatalf("only-bodyless result = %+v, want modeFailures=0 editNotApplicable=1", only)
	}
	if err := tracker2.validate(); err == nil || !strings.Contains(err.Error(), "language(s) c") {
		t.Fatalf("tracker2 validate = %v, want failure naming c when every sample is bodyless", err)
	}
}

func TestGoEditErrorTreeIsNotEditNotApplicable(t *testing.T) {
	t.Chdir("../..")
	r, err := runnerForLanguage("c", registryEntries(), map[string]*runner{}, 0)
	if err != nil {
		t.Fatalf("runnerForLanguage(c): %v", err)
	}
	defer r.close()
	edits := []editSpec{{Language: "c", Name: "c_function_body", Selector: "first_function_body", Edit: map[string]string{"kind": "replace_middle_byte", "text": "x"}}}
	src := []byte("!!! not valid c !!!\n")
	if m := measureMode(r, "go_edit", src, 1, nil, edits); m.err == nil || !errors.Is(m.err, errEditTargetAbsent) {
		t.Fatalf("garbage go_edit err = %v, want errEditTargetAbsent precondition", m.err)
	}
	sum := sha256.Sum256(src)
	s := sample{Language: "c", Set: "c_real", RelPath: "garbage.c", Bytes: len(src), Source: src, SHA256: hex.EncodeToString(sum[:])}
	parity := paritySummary{Error: "root_error: go=true c=false", GoHasError: true, Clean: false, Compared: true}
	tracker := newEditModeTracker([]string{"c"}, []string{"go_edit"})
	result := runModesForSample(commonFields{}, r, s, parity, []string{"go_edit"}, 1, nil, edits, tracker)
	if len(result.rows) != 1 || result.rows[0].Blocker != "parity_blocked" {
		t.Fatalf("garbage go_edit rows = %+v, want one parity_blocked row", result.rows)
	}
	if result.modeFailures != 0 || result.editNotApplicable != 0 {
		t.Fatalf("garbage go_edit result modeFailures=%d editNotApplicable=%d rows=%+v, want 0/0", result.modeFailures, result.editNotApplicable, result.rows)
	}
	if got := tracker.applicable["c"]; got != 0 {
		t.Fatalf("garbage go_edit tracker.applicable[c] = %d, want 0 (parity-blocked sample has no edit target)", got)
	}
}

func TestGoEditMatchingErrorTreeIsEditNotApplicable(t *testing.T) {
	t.Chdir("../..")
	r, err := runnerForLanguage("c", registryEntries(), map[string]*runner{}, 0)
	if err != nil {
		t.Fatalf("runnerForLanguage(c): %v", err)
	}
	defer r.close()
	edits := []editSpec{{Language: "c", Name: "c_function_body", Selector: "first_function_body", Edit: map[string]string{"kind": "replace_middle_byte", "text": "x"}}}
	// Reviewer's probe: both C and Go return error trees and parity
	// agrees (parity.Error == ""), but there is no function body.
	src := []byte("int x = ;\n")
	if m := measureMode(r, "go_edit", src, 1, nil, edits); m.err == nil || !errors.Is(m.err, errEditTargetAbsent) {
		t.Fatalf("matching error tree go_edit err = %v, want errEditTargetAbsent precondition", m.err)
	}
	parity := computeParity(r, src, nil, false)
	if parity.Error != "" || !parity.GoHasError {
		t.Fatalf("matching error tree parity = %+v, want Error=\"\" and GoHasError=true", parity)
	}
	sum := sha256.Sum256(src)
	s := sample{Language: "c", Set: "c_real", RelPath: "error.c", Bytes: len(src), Source: src, SHA256: hex.EncodeToString(sum[:])}
	tracker := newEditModeTracker([]string{"c"}, []string{"go_edit"})
	result := runModesForSample(commonFields{}, r, s, parity, []string{"go_edit"}, 1, nil, edits, tracker)
	if len(result.rows) != 1 || result.rows[0].Blocker != "edit_not_applicable" {
		t.Fatalf("matching error tree go_edit rows = %+v, want one edit_not_applicable row", result.rows)
	}
	if result.modeFailures != 0 || result.editNotApplicable != 1 {
		t.Fatalf("matching error tree go_edit result modeFailures=%d editNotApplicable=%d rows=%+v, want 0/1", result.modeFailures, result.editNotApplicable, result.rows)
	}
	if got := tracker.applicable["c"]; got != 0 {
		t.Fatalf("matching error tree go_edit tracker.applicable[c] = %d, want 0", got)
	}
	if tracker.notApplicable != 1 {
		t.Fatalf("matching error tree go_edit tracker.notApplicable = %d, want 1", tracker.notApplicable)
	}
}

func TestParityCoverageParseFailureIsNotAComparison(t *testing.T) {
	cov := newParityCoverage(nil, []sample{{Language: "go", Set: "go_real", RelPath: "a.go"}})
	cov.recordParity("go", paritySummary{Error: "go_parse: boom", Compared: false})
	if err := cov.validate(true); err == nil || !strings.Contains(err.Error(), "zero") {
		t.Fatalf("validate(true) err = %v, want zero completed comparisons failure (snapshot %+v)", err, cov.snapshot())
	}
}

func TestValidateQueryManifestRejectsEmptyQueryText(t *testing.T) {
	m := queryManifest{Queries: []querySpec{
		{Language: "go", Name: "valid", Query: "(identifier) @id"},
		{Language: "go", Name: "blank-second", Query: "  "},
	}}
	err := validateQueryManifest(m)
	if err == nil || !strings.Contains(err.Error(), "blank-second") {
		t.Fatalf("validateQueryManifest err = %v, want error naming blank-second", err)
	}
	if got := len(m.byLanguage()["go"]); got != 2 {
		t.Fatalf("byLanguage go count = %d, want 2 (no silent drops)", got)
	}
	for _, tc := range []queryManifest{
		{Queries: []querySpec{{Language: "", Name: "no-lang", Query: "(identifier) @id"}}},
		{Queries: []querySpec{{Language: "go", Name: "", Query: "(identifier) @id"}}},
		{Queries: []querySpec{{Language: "go", Name: "empty-text", Query: ""}}},
	} {
		if err := validateQueryManifest(tc); err == nil {
			t.Fatalf("validateQueryManifest(%+v) err = nil, want rejection", tc)
		}
	}
	valid := queryManifest{Queries: []querySpec{{Language: "go", Name: "ok", Query: "(identifier) @id"}}}
	if err := validateQueryManifest(valid); err != nil {
		t.Fatalf("validateQueryManifest(valid) err = %v, want nil", err)
	}
}

func TestComputeParityParseFailureIsNotCompared(t *testing.T) {
	t.Chdir("../..")
	r, err := runnerForLanguage("go", registryEntries(), map[string]*runner{}, 0)
	if err != nil {
		t.Fatalf("runnerForLanguage(go): %v", err)
	}
	defer r.close()
	r.support.Backend = grammars.ParseBackendUnsupported
	summary := computeParity(r, []byte("package p\n"), nil, true)
	if summary.Compared || summary.Error == "" {
		t.Fatalf("computeParity with failing Go parse = %+v, want Error and Compared=false", summary)
	}
	cov := newParityCoverage(nil, []sample{{Language: "go", Set: "go_real", RelPath: "a.go"}})
	cov.recordParity("go", summary)
	if err := cov.validate(true); err == nil || !strings.Contains(err.Error(), "zero") {
		t.Fatalf("validate(true) err = %v, want zero completed comparisons (snapshot %+v)", err, cov.snapshot())
	}
}

// TestGoCleanMatchesCRootRequiresEqualRootStart checks that a clean Go tree
// whose root starts after leading padding is only clean when the C root
// starts at the same byte. Pinned C starts its root after the padding its
// lexer skipped (C/tree.c:55-56), so a padded JavaScript input has both
// roots at byte 1, while a bare input has its C root at byte 0.
func TestGoCleanMatchesCRootRequiresEqualRootStart(t *testing.T) {
	t.Chdir("../..")
	r, err := runnerForLanguage("javascript", registryEntries(), map[string]*runner{}, 0)
	if err != nil {
		t.Fatalf("runnerForLanguage(javascript): %v", err)
	}
	defer r.close()

	padded := []byte("\nvar x = 1;\n")
	bare := []byte("var x = 1;\n")

	goTree, err := parseGo(r, padded)
	if err != nil || goTree == nil || goTree.RootNode() == nil {
		t.Fatalf("precondition: Go parse of %q failed: %v", padded, err)
	}
	defer goTree.Release()

	cPaddedTree := r.c.Parse(padded, nil)
	if cPaddedTree == nil || cPaddedTree.RootNode() == nil {
		t.Fatal("precondition: C parse of padded input returned nil")
	}
	defer cPaddedTree.Close()
	cBareTree := r.c.Parse(bare, nil)
	if cBareTree == nil || cBareTree.RootNode() == nil {
		t.Fatal("precondition: C parse of bare input returned nil")
	}
	defer cBareTree.Close()

	cPadded := cPaddedTree.RootNode()
	cBare := cBareTree.RootNode()
	if got := goTree.RootNode().StartByte(); got != 1 {
		t.Fatalf("precondition: Go root starts at %d, want 1", got)
	}
	if got := uint32(cPadded.StartByte()); got != 1 {
		t.Fatalf("precondition: C padded root starts at %d, want 1", got)
	}
	if got := uint32(cBare.StartByte()); got != 0 {
		t.Fatalf("precondition: C bare root starts at %d, want 0", got)
	}
	if !goCleanMatchesCRoot(goTree, padded, cPadded) {
		t.Fatal("goCleanMatchesCRoot with matching C root = false, want true")
	}
	if goCleanMatchesCRoot(goTree, padded, cBare) {
		t.Fatal("goCleanMatchesCRoot with C root at a different start = true, want false")
	}

	// Through computeParity the same padded input is clean: it parses the
	// C tree from the padded source, so both roots start at byte 1.
	summary := computeParity(r, padded, nil, true)
	if !summary.Clean {
		t.Fatalf("computeParity(padded) Clean = false, want true (summary %+v)", summary)
	}
}
