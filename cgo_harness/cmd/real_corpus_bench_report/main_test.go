package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseBenchmarkLine(t *testing.T) {
	line := "BenchmarkParityRealCorpusParseIncrementalSingleByteEdit/rust/tree-sitter-c-16 123 225000 ns/op 2048 B/op 3 allocs/op 2 files/op 100000 parse_wall_ns/op"
	s, ok, err := parseBenchmarkLine(line)
	if err != nil {
		t.Fatalf("parseBenchmarkLine error: %v", err)
	}
	if !ok {
		t.Fatal("parseBenchmarkLine did not match")
	}
	if s.Suite != "IncrementalSingleByteEdit" || s.Language != "rust" || s.Backend != "tree-sitter-c" {
		t.Fatalf("unexpected identity: %#v", s)
	}
	if s.Iterations != 123 {
		t.Fatalf("iterations=%d", s.Iterations)
	}
	if got := s.Metrics["ns/op"]; got != 225000 {
		t.Fatalf("ns/op=%v", got)
	}
	if got := s.Metrics["parse_wall_ns/op"]; got != 100000 {
		t.Fatalf("parse_wall_ns/op=%v", got)
	}
}

func TestBuildReportRanksWorstRatio(t *testing.T) {
	samples := []sample{
		{Suite: "Full", Language: "go", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 100}},
		{Suite: "Full", Language: "go", Backend: "tree-sitter-c", Metrics: map[string]float64{"ns/op": 100}},
		{Suite: "IncrementalSingleByteEdit", Language: "go", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 300, "parse_wall_ns/op": 250}},
		{Suite: "IncrementalSingleByteEdit", Language: "go", Backend: "tree-sitter-c", Metrics: map[string]float64{"ns/op": 100}},
		{Suite: "IncrementalNoEdit", Language: "go", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 50}},
		{Suite: "IncrementalNoEdit", Language: "go", Backend: "tree-sitter-c", Metrics: map[string]float64{"ns/op": 100}},
		{Suite: "Full", Language: "rust", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 600, "result_tree_build_ns/op": 400}},
		{Suite: "Full", Language: "rust", Backend: "tree-sitter-c", Metrics: map[string]float64{"ns/op": 100}},
		{Suite: "IncrementalSingleByteEdit", Language: "rust", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 80}},
		{Suite: "IncrementalSingleByteEdit", Language: "rust", Backend: "tree-sitter-c", Metrics: map[string]float64{"ns/op": 100}},
		{Suite: "IncrementalNoEdit", Language: "rust", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 50}},
		{Suite: "IncrementalNoEdit", Language: "rust", Backend: "tree-sitter-c", Metrics: map[string]float64{"ns/op": 100}},
	}
	r := buildReport([]string{"bench.txt"}, samples, nil, nil, nil)
	if len(r.Languages) != 2 {
		t.Fatalf("languages=%d", len(r.Languages))
	}
	if r.Languages[0].Language != "rust" {
		t.Fatalf("first language=%s", r.Languages[0].Language)
	}
	if got := r.Languages[0].WorstRatio; got != 6 {
		t.Fatalf("rust worst ratio=%v", got)
	}
	if len(r.Languages[0].TopAttribution) == 0 || r.Languages[0].TopAttribution[0].Name != "result_tree_build_ns/op" {
		t.Fatalf("unexpected attribution: %#v", r.Languages[0].TopAttribution)
	}
	if got := r.Languages[0].Readiness; got != readinessNeedsFullParseWork {
		t.Fatalf("rust readiness=%q", got)
	}
	if got := r.Languages[1].Readiness; got != readinessNeedsIncrementalWork {
		t.Fatalf("go readiness=%q", got)
	}
}

func TestBuildReportIncludesParityBlockedFailureOnlyLanguage(t *testing.T) {
	failures := []failureSummary{{
		Language: "hcl",
		Kind:     readinessParityBlocked,
		File:     "large.tf",
		Detail:   "first=/config_file/body[0]/block[0]/block_start[2] shape go=children=0 c=children=1",
		Source:   "container.log:5",
	}}

	r := buildReport([]string{"container.log"}, nil, nil, failures, nil)
	if r.Samples != 0 {
		t.Fatalf("samples=%d, want 0", r.Samples)
	}
	if len(r.Failures) != 1 {
		t.Fatalf("failures=%d, want 1", len(r.Failures))
	}
	if len(r.Languages) != 1 {
		t.Fatalf("languages=%d, want 1", len(r.Languages))
	}
	lang := r.Languages[0]
	if lang.Language != "hcl" {
		t.Fatalf("language=%q, want hcl", lang.Language)
	}
	if lang.Readiness != readinessParityBlocked {
		t.Fatalf("readiness=%q, want %q", lang.Readiness, readinessParityBlocked)
	}
	if lang.Failure == "" || lang.FailureSource != "container.log:5" {
		t.Fatalf("failure fields missing: %#v", lang)
	}
}

func TestBuildReportParityFailureOverridesSamples(t *testing.T) {
	samples := []sample{
		{Suite: "Full", Language: "yaml", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 200}},
		{Suite: "Full", Language: "yaml", Backend: "tree-sitter-c", Metrics: map[string]float64{"ns/op": 100}},
		{Suite: "IncrementalSingleByteEdit", Language: "yaml", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 80}},
		{Suite: "IncrementalSingleByteEdit", Language: "yaml", Backend: "tree-sitter-c", Metrics: map[string]float64{"ns/op": 100}},
		{Suite: "IncrementalNoEdit", Language: "yaml", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 50}},
		{Suite: "IncrementalNoEdit", Language: "yaml", Backend: "tree-sitter-c", Metrics: map[string]float64{"ns/op": 100}},
	}
	failures := []failureSummary{{
		Language: "yaml",
		Kind:     readinessParityBlocked,
		File:     "in.yaml",
		Detail:   "first=/stream/document[0]/block_sequence[0] type go=block_sequence c=block_node",
		Source:   "container.log:12",
	}}

	r := buildReport([]string{"sampled.log", "full-source.log"}, samples, nil, failures, nil)
	if len(r.Languages) != 1 {
		t.Fatalf("languages=%d, want 1", len(r.Languages))
	}
	lang := r.Languages[0]
	if lang.Readiness != readinessParityBlocked {
		t.Fatalf("readiness=%q, want %q", lang.Readiness, readinessParityBlocked)
	}
	if lang.FailureSource != "container.log:12" || !strings.Contains(lang.Failure, "in.yaml") {
		t.Fatalf("failure fields missing: %#v", lang)
	}
	if lang.FullRatio != 2 {
		t.Fatalf("full ratio=%v, want metrics preserved", lang.FullRatio)
	}
	if len(r.Benchmarks) == 0 {
		t.Fatal("benchmark metric rows were dropped")
	}
}

func TestBuildReportParityFailureOverridesRunAbort(t *testing.T) {
	failures := []failureSummary{
		{
			Language: "bitbake",
			Kind:     readinessBenchmarkRunAborted,
			Detail:   "benchmark container exited with code 1 (oom_killed=false)",
			Source:   "metadata.txt",
		},
		{
			Language: "bitbake",
			Kind:     readinessParityBlocked,
			File:     "3.2.bb",
			Detail:   "gotreesitter full parse truncated: root.EndByte=142 want=146",
			Source:   "container.log:27",
		},
	}

	r := buildReport([]string{"metadata.txt", "container.log"}, nil, nil, failures, nil)
	if len(r.Languages) != 1 {
		t.Fatalf("languages=%d, want 1", len(r.Languages))
	}
	lang := r.Languages[0]
	if lang.Readiness != readinessParityBlocked {
		t.Fatalf("readiness=%q, want %q", lang.Readiness, readinessParityBlocked)
	}
	if lang.FailureSource != "container.log:27" || !strings.Contains(lang.Failure, "3.2.bb") {
		t.Fatalf("wrong failure selected: %#v", lang)
	}
}

func TestBuildReportIncludesBenchmarkRunAbortedLanguage(t *testing.T) {
	failures := []failureSummary{{
		Language: "bibtex",
		Kind:     readinessBenchmarkRunAborted,
		Detail:   "benchmark container exited with code 137 (oom_killed=false)",
		Source:   "metadata.txt",
	}}

	r := buildReport([]string{"metadata.txt"}, nil, nil, failures, nil)
	if len(r.Languages) != 1 {
		t.Fatalf("languages=%d, want 1", len(r.Languages))
	}
	lang := r.Languages[0]
	if lang.Readiness != readinessBenchmarkRunAborted {
		t.Fatalf("readiness=%q, want %q", lang.Readiness, readinessBenchmarkRunAborted)
	}
	if !strings.Contains(lang.Expectation, "partial metrics") {
		t.Fatalf("expectation=%q", lang.Expectation)
	}
	if !strings.Contains(lang.Failure, "137") {
		t.Fatalf("failure=%q", lang.Failure)
	}
	if strings.HasPrefix(lang.Failure, ":") {
		t.Fatalf("failure has leading separator: %q", lang.Failure)
	}
}

func TestBuildReportIncludesCorpusUnavailableLanguage(t *testing.T) {
	failures := []failureSummary{{
		Language: "ada",
		Kind:     readinessCorpusUnavailable,
		Detail:   "real corpus filters selected no files under /corpus-sources/ada",
		Source:   "container.log:7",
	}}

	r := buildReport([]string{"container.log"}, nil, nil, failures, nil)
	if len(r.Languages) != 1 {
		t.Fatalf("languages=%d, want 1", len(r.Languages))
	}
	lang := r.Languages[0]
	if lang.Readiness != readinessCorpusUnavailable {
		t.Fatalf("readiness=%q, want %q", lang.Readiness, readinessCorpusUnavailable)
	}
	if !strings.Contains(lang.Expectation, "No source files matched") {
		t.Fatalf("expectation=%q", lang.Expectation)
	}
	if !strings.Contains(lang.Failure, "/corpus-sources/ada") {
		t.Fatalf("failure=%q", lang.Failure)
	}
}

// This input has no run metadata. A real run that hit this failure exits 1
// (tb.Fatalf at benchmark_real_corpus_parity_test.go:401 and :421), so its
// run folder is an explicit abort and blocks the language; see
// TestAbortedRunBlocksCompletedSibling/"stale corpus-unavailable run exits 1".
func TestBuildReportCompleteMeasurementsOverrideStaleCorpusUnavailableFailure(t *testing.T) {
	samples := []sample{
		{Suite: "Full", Language: "gomod", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 300}},
		{Suite: "Full", Language: "gomod", Backend: "tree-sitter-c", Metrics: map[string]float64{"ns/op": 100}},
		{Suite: "IncrementalSingleByteEdit", Language: "gomod", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 80}},
		{Suite: "IncrementalSingleByteEdit", Language: "gomod", Backend: "tree-sitter-c", Metrics: map[string]float64{"ns/op": 100}},
		{Suite: "IncrementalNoEdit", Language: "gomod", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 50}},
		{Suite: "IncrementalNoEdit", Language: "gomod", Backend: "tree-sitter-c", Metrics: map[string]float64{"ns/op": 100}},
	}
	failures := []failureSummary{{
		Language: "gomod",
		Kind:     readinessCorpusUnavailable,
		Detail:   "real corpus filters selected no files under /corpus-sources/gomod",
		Source:   "old/container.log:7",
	}}

	r := buildReport([]string{"old/container.log", "new/container.log"}, samples, nil, failures, nil)
	if len(r.Languages) != 1 {
		t.Fatalf("languages=%d, want 1", len(r.Languages))
	}
	lang := r.Languages[0]
	if lang.Readiness != readinessNeedsFullParseWork {
		t.Fatalf("readiness=%q, want %q", lang.Readiness, readinessNeedsFullParseWork)
	}
	if lang.Failure != "" || lang.FailureSource != "" {
		t.Fatalf("stale failure should not override complete measurements: %#v", lang)
	}
	if lang.FullRatio != 3 || lang.EditRatio != 0.8 || lang.NoEditRatio != 0.5 {
		t.Fatalf("ratios not preserved: full=%v edit=%v noedit=%v", lang.FullRatio, lang.EditRatio, lang.NoEditRatio)
	}
}

func TestBuildReportCompleteMeasurementsOverrideEditCandidateParityFailure(t *testing.T) {
	samples := []sample{
		{Suite: "Full", Language: "authzed", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 1200}},
		{Suite: "Full", Language: "authzed", Backend: "tree-sitter-c", Metrics: map[string]float64{"ns/op": 100}},
		{Suite: "IncrementalSingleByteEdit", Language: "authzed", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 50}},
		{Suite: "IncrementalSingleByteEdit", Language: "authzed", Backend: "tree-sitter-c", Metrics: map[string]float64{"ns/op": 100}},
		{Suite: "IncrementalNoEdit", Language: "authzed", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 40}},
		{Suite: "IncrementalNoEdit", Language: "authzed", Backend: "tree-sitter-c", Metrics: map[string]float64{"ns/op": 100}},
	}
	failures := []failureSummary{{
		Language: "authzed",
		Kind:     readinessParityBlocked,
		File:     "associativity.zed",
		Detail:   "single-byte edit parity failed: candidate=replace@156:'1'->'2': gotreesitter incremental mismatch against fresh",
		Source:   "container.log:42",
	}}

	r := buildReport([]string{"container.log"}, samples, nil, failures, []string{"authzed"})
	if len(r.Languages) != 1 {
		t.Fatalf("languages=%d, want 1", len(r.Languages))
	}
	lang := r.Languages[0]
	if lang.Readiness != readinessNeedsFullParseWork {
		t.Fatalf("readiness=%q, want %q", lang.Readiness, readinessNeedsFullParseWork)
	}
	if lang.Failure != "" || lang.FailureSource != "" {
		t.Fatalf("edit candidate rejection should not override complete measurements: %#v", lang)
	}
	if lang.FullRatio != 12 || lang.EditRatio != 0.5 || lang.NoEditRatio != 0.4 {
		t.Fatalf("ratios not preserved: full=%v edit=%v noedit=%v", lang.FullRatio, lang.EditRatio, lang.NoEditRatio)
	}
}

func TestBuildReportIncludesAttemptedOnlyLanguage(t *testing.T) {
	r := buildReport([]string{"metadata.txt"}, nil, nil, nil, []string{"agda"})
	if len(r.Languages) != 1 {
		t.Fatalf("languages=%d, want 1", len(r.Languages))
	}
	lang := r.Languages[0]
	if lang.Language != "agda" {
		t.Fatalf("language=%q, want agda", lang.Language)
	}
	if lang.Readiness != readinessIncompleteMeasurement {
		t.Fatalf("readiness=%q, want %q", lang.Readiness, readinessIncompleteMeasurement)
	}
	if !strings.Contains(lang.Expectation, "emitted no full") {
		t.Fatalf("expectation=%q", lang.Expectation)
	}
	if !strings.Contains(lang.Failure, "emitted no BenchmarkParityRealCorpusParse samples") {
		t.Fatalf("failure=%q", lang.Failure)
	}
}

func TestBuildReportMarksAllowMismatchQuality(t *testing.T) {
	allowMismatch := true
	samples := []sample{
		{Suite: "Full", Language: "go", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 200}},
		{Suite: "Full", Language: "go", Backend: "tree-sitter-c", Metrics: map[string]float64{"ns/op": 100}},
	}
	r := buildReport([]string{"bench.txt"}, samples, []runResource{
		{Language: "go", AllowMismatch: &allowMismatch},
	}, nil, nil)
	if len(r.Languages) != 1 {
		t.Fatalf("languages=%d", len(r.Languages))
	}
	if !hasString(r.Languages[0].QualityNotes, "parity precheck disabled") {
		t.Fatalf("quality notes=%v", r.Languages[0].QualityNotes)
	}
}

func TestSummarizeValuesIncludesSpread(t *testing.T) {
	s := summarizeValues([]float64{90, 100, 110})
	if s.Samples != 3 {
		t.Fatalf("samples=%d", s.Samples)
	}
	if s.Median != 100 || s.Mean != 100 || s.Min != 90 || s.Max != 110 {
		t.Fatalf("unexpected summary: %#v", s)
	}
	if !near(s.StdDev, 10) {
		t.Fatalf("stddev=%v", s.StdDev)
	}
	if !near(s.RelStdDev, 0.1) {
		t.Fatalf("rel stddev=%v", s.RelStdDev)
	}
	if !near(s.MedianAbsDev, 10) {
		t.Fatalf("median abs dev=%v", s.MedianAbsDev)
	}
	if !near(s.RelMedianAbsDev, 0.1) {
		t.Fatalf("rel median abs dev=%v", s.RelMedianAbsDev)
	}
}

func hasString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func near(got, want float64) bool {
	return math.Abs(got-want) < 1e-9
}

func TestParseRunResources(t *testing.T) {
	root := t.TempDir()
	runDir := filepath.Join(root, "20260605T030054Z-real-corpus-bench-toml")
	if err := os.Mkdir(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	containerLog := filepath.Join(runDir, "container.log")
	if err := os.WriteFile(containerLog, []byte(`
Maximum resident set size (kbytes): 1156904
`), 0o644); err != nil {
		t.Fatal(err)
	}
	metadata := filepath.Join(runDir, "metadata.txt")
	if err := os.WriteFile(metadata, []byte(`
	memory = 4g
	gomemlimit = 3GiB
	exit_code = 0
	oom_killed = false
	command=env GOMAXPROCS=1 GTS_REAL_CORPUS_BENCH_ALLOW_MISMATCH=1 GTS_REAL_CORPUS_BENCH_SKIP_MISMATCH=0 go test .
	`), 0o644); err != nil {
		t.Fatal(err)
	}
	files, err := expandInputs([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	resources, err := parseRunResources(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(resources) != 1 {
		t.Fatalf("resources=%d", len(resources))
	}
	r := resources[0]
	if r.Language != "toml" {
		t.Fatalf("language=%q", r.Language)
	}
	if r.MaxRSSKB != 1156904 {
		t.Fatalf("max rss=%d", r.MaxRSSKB)
	}
	if r.OOMKilled == nil || *r.OOMKilled {
		t.Fatalf("oom killed=%v", r.OOMKilled)
	}
	if r.ExitCode == nil || *r.ExitCode != 0 {
		t.Fatalf("exit code=%v", r.ExitCode)
	}
	if r.Memory != "4g" || r.GOMEMLimit != "3GiB" {
		t.Fatalf("limits=%q/%q", r.Memory, r.GOMEMLimit)
	}
	if r.AllowMismatch == nil || !*r.AllowMismatch {
		t.Fatalf("allow mismatch=%v", r.AllowMismatch)
	}
	if r.SkipMismatch == nil || *r.SkipMismatch {
		t.Fatalf("skip mismatch=%v", r.SkipMismatch)
	}
}

func TestParseBenchmarkFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bench.log")
	err := os.WriteFile(path, []byte(`
BenchmarkParityRealCorpusParseFull/python/gotreesitter-16 10 1000 ns/op 1 files/op
BenchmarkParityRealCorpusParseFull/python/tree-sitter-c-16 10 500 ns/op 1 files/op
`), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	files, err := expandInputs([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	samples, err := parseBenchmarkFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(samples) != 2 {
		t.Fatalf("samples=%d", len(samples))
	}
}

func TestParseBenchmarkFilesAllowsLargeCorpusLogLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "container.log")
	data := strings.Join([]string{
		"    benchmark_real_corpus_parity_test.go:167: real corpus glsl: files=583 cases=" + strings.Repeat("shader.glsl:1024B,", 5000),
		"Maximum resident set size (kbytes): 1234567",
		"--- FAIL: BenchmarkParityRealCorpusParseFull/glsl",
		"    benchmark_real_corpus_parity_test.go:169: structural parity mismatch before benchmark for glsl/shader.glsl: first=/ERROR type go=ERROR c=translation_unit",
		"BenchmarkParityRealCorpusParseFull/groovy/gotreesitter-16 10 1000 ns/op 1 files/op",
		"",
	}, "\n")
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	metadataPath := filepath.Join(dir, "metadata.txt")
	metadata := "exit_code=0\n" +
		"oom_killed=false\n" +
		"command=env " + strings.Repeat("PAD=xxxxxxxxxx ", 20000) + "GTS_REAL_CORPUS_BENCH_ALLOW_MISMATCH=1 go test . -count=3\n"
	if err := os.WriteFile(metadataPath, []byte(metadata), 0o644); err != nil {
		t.Fatal(err)
	}

	files, err := expandInputs([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	samples, err := parseBenchmarkFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(samples) != 1 {
		t.Fatalf("samples=%d, want 1", len(samples))
	}
	failures, err := parseFailureFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 1 {
		t.Fatalf("failures=%d, want 1", len(failures))
	}
	if failures[0].Language != "glsl" || failures[0].Kind != readinessParityBlocked {
		t.Fatalf("unexpected failure: %#v", failures[0])
	}
	resources, err := parseRunResources(files)
	if err != nil {
		t.Fatalf("parseRunResources error on long lines: %v", err)
	}
	if len(resources) != 1 {
		t.Fatalf("resources=%d, want 1", len(resources))
	}
	if resources[0].MaxRSSKB != 1234567 {
		t.Fatalf("max rss=%d, want 1234567", resources[0].MaxRSSKB)
	}
	if resources[0].ExitCode == nil || *resources[0].ExitCode != 0 {
		t.Fatalf("exit code=%v, want 0", resources[0].ExitCode)
	}
	if resources[0].AllowMismatch == nil || !*resources[0].AllowMismatch {
		t.Fatalf("allow mismatch=%v, want true from long command", resources[0].AllowMismatch)
	}
	if resources[0].ExpectedRepetitions != 3 {
		t.Fatalf("expected repetitions=%d, want 3 from long command -count=3", resources[0].ExpectedRepetitions)
	}
}

func TestParseAttemptedLanguagesFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "metadata.txt")
	err := os.WriteFile(path, []byte(`
command=env GTS_REAL_CORPUS_BENCH_LANGS=agda,apex go test .
other=env GTS_PARITY_BENCH_LANGS=top50 go test .
`), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	files, err := expandInputs([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	languages, err := parseAttemptedLanguagesFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(languages, ",")
	if got != "agda,apex" {
		t.Fatalf("languages=%q", got)
	}
}

func TestParseFailureFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "container.log")
	err := os.WriteFile(path, []byte(`
--- FAIL: BenchmarkParityRealCorpusParseFull/hcl
    benchmark_real_corpus_parity_test.go:168: structural parity mismatch before benchmark for hcl/large.tf: first=/config_file/body[0]/block[0]/block_start[2] shape go=children=0 c=children=1
`), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	files, err := expandInputs([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	failures, err := parseFailureFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 1 {
		t.Fatalf("failures=%d, want 1", len(failures))
	}
	if failures[0].Language != "hcl" || failures[0].File != "large.tf" {
		t.Fatalf("unexpected failure: %#v", failures[0])
	}
	if failures[0].Kind != readinessParityBlocked {
		t.Fatalf("failure kind=%q", failures[0].Kind)
	}
	if failures[0].Source == "" {
		t.Fatalf("missing source: %#v", failures[0])
	}
}

func TestParseFailureFilesKnownMismatchSkip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "container.log")
	err := os.WriteFile(path, []byte(`
BenchmarkParityRealCorpusParseFull
BenchmarkParityRealCorpusParseFull/cue
    benchmark_real_corpus_parity_test.go:167: known mismatch: known degraded structural parity: named wrapper/runtime alias shape still diverges from C reference
--- SKIP: BenchmarkParityRealCorpusParseFull/cue
`), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	files, err := expandInputs([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	failures, err := parseFailureFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 1 {
		t.Fatalf("failures=%d, want 1", len(failures))
	}
	if failures[0].Language != "cue" || failures[0].Kind != readinessParityBlocked {
		t.Fatalf("unexpected failure: %#v", failures[0])
	}
	if !strings.Contains(failures[0].Detail, "known degraded structural parity") {
		t.Fatalf("detail=%q", failures[0].Detail)
	}
}

func TestParseFailureFilesGotreesitterTruncated(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "container.log")
	err := os.WriteFile(path, []byte(`
--- FAIL: BenchmarkParityRealCorpusParseIncrementalSingleByteEdit/bitbake
    benchmark_real_corpus_parity_test.go:190: gotreesitter full bitbake/3.2.bb truncated: root.EndByte=142 want=146 truncated=true stopReason=accepted
`), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	files, err := expandInputs([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	failures, err := parseFailureFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 1 {
		t.Fatalf("failures=%d, want 1", len(failures))
	}
	if failures[0].Language != "bitbake" || failures[0].File != "3.2.bb" || failures[0].Kind != readinessParityBlocked {
		t.Fatalf("unexpected failure: %#v", failures[0])
	}
	if !strings.Contains(failures[0].Detail, "root.EndByte=142") {
		t.Fatalf("detail=%q", failures[0].Detail)
	}
}

func TestParseFailureFilesEditLaneSkipDiagnostics(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "container.log")
	err := os.WriteFile(path, []byte(`
BenchmarkParityRealCorpusParseIncrementalSingleByteEdit
BenchmarkParityRealCorpusParseIncrementalSingleByteEdit/json
    benchmark_real_corpus_parity_test.go:190: skip /corpus-sources/json/package-lock.json: no single-byte incremental edit site matched benchmark constraints
    benchmark_real_corpus_parity_test.go:190: skip json/node-types.json candidate=replace@41:'t'->'u': truncated: root.EndByte=2686 want=2698
    benchmark_real_corpus_parity_test.go:190: no selected files had a single-byte incremental edit site matching benchmark constraints
--- SKIP: BenchmarkParityRealCorpusParseIncrementalSingleByteEdit/json
`), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	files, err := expandInputs([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	failures, err := parseFailureFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	var candidate failureSummary
	for _, failure := range failures {
		if strings.Contains(failure.Detail, "candidate=") {
			candidate = failure
			break
		}
	}
	if candidate.Language != "json" || candidate.Kind != readinessIncompleteMeasurement {
		t.Fatalf("missing candidate diagnostic: %#v", failures)
	}
	if candidate.File != "node-types.json" {
		t.Fatalf("file=%q", candidate.File)
	}
	if !strings.Contains(candidate.Detail, "root.EndByte=2686") {
		t.Fatalf("detail=%q", candidate.Detail)
	}
}

func TestBuildReportUsesEditLaneSkipDiagnostic(t *testing.T) {
	samples := []sample{
		{Suite: "Full", Language: "json", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 200}},
		{Suite: "Full", Language: "json", Backend: "tree-sitter-c", Metrics: map[string]float64{"ns/op": 100}},
		{Suite: "IncrementalNoEdit", Language: "json", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 50}},
		{Suite: "IncrementalNoEdit", Language: "json", Backend: "tree-sitter-c", Metrics: map[string]float64{"ns/op": 100}},
	}
	failures := []failureSummary{
		{
			Language: "json",
			Kind:     readinessIncompleteMeasurement,
			File:     "package-lock.json",
			Detail:   "no single-byte incremental edit site matched benchmark constraints",
			Source:   "container.log:3",
		},
		{
			Language: "json",
			Kind:     readinessIncompleteMeasurement,
			File:     "node-types.json",
			Detail:   "single-byte edit candidate skipped: candidate=replace@41:'t'->'u': truncated: root.EndByte=2686 want=2698",
			Source:   "container.log:4",
		},
	}

	r := buildReport([]string{"container.log"}, samples, nil, failures, []string{"json"})
	if len(r.Languages) != 1 {
		t.Fatalf("languages=%d, want 1", len(r.Languages))
	}
	lang := r.Languages[0]
	if lang.Readiness != readinessIncompleteMeasurement {
		t.Fatalf("readiness=%q", lang.Readiness)
	}
	if lang.FullRatio != 2 || lang.NoEditRatio != 0.5 {
		t.Fatalf("ratios not preserved: full=%v noedit=%v", lang.FullRatio, lang.NoEditRatio)
	}
	if !strings.Contains(lang.Failure, "node-types.json") || !strings.Contains(lang.Failure, "root.EndByte=2686") {
		t.Fatalf("failure=%q", lang.Failure)
	}
	if !strings.Contains(lang.Expectation, "selected but skipped") || !strings.Contains(lang.Expectation, "edit readiness is unknown") {
		t.Fatalf("expectation=%q", lang.Expectation)
	}
}

func TestBuildReportClassifiesEditCandidateParityFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "container.log")
	err := os.WriteFile(path, []byte(`
BenchmarkParityRealCorpusParseIncrementalSingleByteEdit
BenchmarkParityRealCorpusParseIncrementalSingleByteEdit/json
    benchmark_real_corpus_parity_test.go:190: skip json/package-lock.json candidate=replace@46:'0'->'1': gotreesitter incremental mismatch against fresh: root: Type left="ERROR" right="document"
--- SKIP: BenchmarkParityRealCorpusParseIncrementalSingleByteEdit/json
`), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	files, err := expandInputs([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	failures, err := parseFailureFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 1 {
		t.Fatalf("failures=%d, want 1", len(failures))
	}
	if failures[0].Kind != readinessParityBlocked {
		t.Fatalf("kind=%q, want %q: %#v", failures[0].Kind, readinessParityBlocked, failures[0])
	}

	r := buildReport([]string{path}, nil, nil, failures, []string{"json"})
	if len(r.Languages) != 1 {
		t.Fatalf("languages=%d, want 1", len(r.Languages))
	}
	lang := r.Languages[0]
	if lang.Readiness != readinessParityBlocked {
		t.Fatalf("readiness=%q, want %q", lang.Readiness, readinessParityBlocked)
	}
	if !strings.Contains(lang.Expectation, "Single-byte incremental parity failed") {
		t.Fatalf("expectation=%q", lang.Expectation)
	}
	if !strings.Contains(lang.Failure, "package-lock.json") || !strings.Contains(lang.Failure, "ERROR") {
		t.Fatalf("failure=%q", lang.Failure)
	}
}

func TestParseFailureFilesMetadataExit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "metadata.txt")
	err := os.WriteFile(path, []byte(`
label=real-corpus-bench-bibtex
exit_code=137
oom_killed=false
state_error=
command=env GTS_REAL_CORPUS_BENCH_LANGS=bibtex go test .
`), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	files, err := expandInputs([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	failures, err := parseFailureFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 1 {
		t.Fatalf("failures=%d, want 1", len(failures))
	}
	if failures[0].Language != "bibtex" || failures[0].Kind != readinessBenchmarkRunAborted {
		t.Fatalf("unexpected failure: %#v", failures[0])
	}
	if !strings.Contains(failures[0].Detail, "137") || !strings.Contains(failures[0].Detail, "oom_killed=false") {
		t.Fatalf("detail=%q", failures[0].Detail)
	}
}

func TestParseFailureFilesMetadataTimeout(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "metadata.txt")
	err := os.WriteFile(path, []byte(`
label=real-corpus-bench-bibtex
exit_code=124
oom_killed=false
state_error=
command=timeout --foreground --kill-after=30s 2m env GTS_REAL_CORPUS_BENCH_LANGS=bibtex go test .
`), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	files, err := expandInputs([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	failures, err := parseFailureFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 1 {
		t.Fatalf("failures=%d, want 1", len(failures))
	}
	if failures[0].Language != "bibtex" || failures[0].Kind != readinessBenchmarkRunAborted {
		t.Fatalf("unexpected failure: %#v", failures[0])
	}
	if !strings.Contains(failures[0].Detail, "timed out") || !strings.Contains(failures[0].Detail, "124") {
		t.Fatalf("detail=%q", failures[0].Detail)
	}
}

func TestParseFailureFilesNoCorpusFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "container.log")
	err := os.WriteFile(path, []byte(`
--- FAIL: BenchmarkParityRealCorpusParseFull/ada
    benchmark_real_corpus_parity_test.go:354: real corpus filters selected no files under /corpus-sources/ada
--- FAIL: BenchmarkParityRealCorpusParseFull
`), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	files, err := expandInputs([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	failures, err := parseFailureFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 1 {
		t.Fatalf("failures=%d, want 1", len(failures))
	}
	if failures[0].Language != "ada" || failures[0].Kind != readinessCorpusUnavailable {
		t.Fatalf("unexpected failure: %#v", failures[0])
	}
	if !strings.Contains(failures[0].Detail, "/corpus-sources/ada") {
		t.Fatalf("detail=%q", failures[0].Detail)
	}
}

func TestParseFailureFilesNoParityCleanFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "container.log")
	err := os.WriteFile(path, []byte(`
BenchmarkParityRealCorpusParseFull
BenchmarkParityRealCorpusParseFull/ron
    benchmark_real_corpus_parity_test.go:167: GTS_REAL_CORPUS_BENCH_SKIP_MISMATCH selected no parity-clean files; skipped=example.ron(/source_file/struct[0]/([0] field go= c=body), preserve_sequence_ex1.ron(/source_file/struct[0]/([0] field go= c=body)
--- FAIL: BenchmarkParityRealCorpusParseFull/ron
`), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	files, err := expandInputs([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	failures, err := parseFailureFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 1 {
		t.Fatalf("failures=%d, want 1", len(failures))
	}
	if failures[0].Language != "ron" || failures[0].File != "example.ron" || failures[0].Kind != readinessParityBlocked {
		t.Fatalf("unexpected failure: %#v", failures[0])
	}
	if !strings.Contains(failures[0].Detail, "selected no parity-clean files") {
		t.Fatalf("detail=%q", failures[0].Detail)
	}
}

func TestParseFailureFilesPartialSkipMismatchOverridesCompleteMetrics(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "container.log")
	err := os.WriteFile(path, []byte(`
BenchmarkParityRealCorpusParseFull
BenchmarkParityRealCorpusParseFull/twig
    benchmark_real_corpus_parity_test.go:167: GTS_REAL_CORPUS_BENCH_SKIP_MISMATCH skipped 1/13 file(s): no_line.twig(/template/output_directive[0] shape go=children=3 c=children=1)
BenchmarkParityRealCorpusParseFull/twig/gotreesitter-16 10 200 ns/op
BenchmarkParityRealCorpusParseFull/twig/tree-sitter-c-16 10 100 ns/op
BenchmarkParityRealCorpusParseIncrementalSingleByteEdit/twig
    benchmark_real_corpus_parity_test.go:190: skip twig/markdown_to_html.html.twig candidate=replace@3:'a'->'b': gotreesitter incremental mismatch against fresh: root: ChildCount left=3 right=4
BenchmarkParityRealCorpusParseIncrementalSingleByteEdit/twig/gotreesitter-16 10 50 ns/op
BenchmarkParityRealCorpusParseIncrementalSingleByteEdit/twig/tree-sitter-c-16 10 100 ns/op
BenchmarkParityRealCorpusParseIncrementalNoEdit/twig/gotreesitter-16 10 40 ns/op
BenchmarkParityRealCorpusParseIncrementalNoEdit/twig/tree-sitter-c-16 10 100 ns/op
`), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	files, err := expandInputs([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	samples, err := parseBenchmarkFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	failures, err := parseFailureFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	r := buildReport([]string{path}, samples, nil, failures, []string{"twig"})
	if len(r.Languages) != 1 {
		t.Fatalf("languages=%d, want 1", len(r.Languages))
	}
	lang := r.Languages[0]
	if lang.Readiness != readinessParityBlocked {
		t.Fatalf("readiness=%q, want %q", lang.Readiness, readinessParityBlocked)
	}
	if lang.FullRatio != 2 || lang.EditRatio != 0.5 || lang.NoEditRatio != 0.4 {
		t.Fatalf("ratios not preserved: full=%v edit=%v noedit=%v", lang.FullRatio, lang.EditRatio, lang.NoEditRatio)
	}
	if !strings.Contains(lang.Failure, "no_line.twig") || !strings.Contains(lang.Failure, "strict parity filtered files") {
		t.Fatalf("failure=%q", lang.Failure)
	}
}

func TestWriteMarkdownIncludesBenchmarkMetrics(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "report.md")
	r := report{
		GeneratedAt: "2026-06-07T00:00:00Z",
		Samples:     2,
		Languages: []languageReport{
			{
				Language:  "go",
				Readiness: readinessMeetsTargets,
				FullRatio: 1.2,
			},
		},
		Benchmarks: []benchmarkSummary{
			{
				Language: "go",
				Suite:    "Full",
				Backend:  "gotreesitter",
				Metrics: map[string]metricSummary{
					"ns/op":            {Samples: 2, Median: 1200},
					"B/op":             {Samples: 2, Median: 64},
					"allocs/op":        {Samples: 2, Median: 3},
					"parse_wall_ns/op": {Samples: 2, Median: 1000},
				},
			},
		},
	}
	if err := writeMarkdown(path, r); err != nil {
		t.Fatalf("writeMarkdown: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		"## Benchmark Metrics",
		"| go | Full | gotreesitter | 2 | 1.200us | 64 | 3 |  | parse_wall_ns/op=1000 |",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("markdown missing %q:\n%s", want, text)
		}
	}
}

func TestClassifyReadiness(t *testing.T) {
	tests := []struct {
		name string
		lr   languageReport
		want string
	}{
		{
			name: "meets targets",
			lr:   languageReport{FullRatio: 0.9, EditRatio: 0.5, NoEditRatio: 0.1},
			want: readinessMeetsTargets,
		},
		{
			name: "needs full",
			lr:   languageReport{FullRatio: 1.1, EditRatio: 0.5, NoEditRatio: 0.1},
			want: readinessNeedsFullParseWork,
		},
		{
			name: "needs incremental",
			lr:   languageReport{FullRatio: 0.9, EditRatio: 1.1, NoEditRatio: 0.1},
			want: readinessNeedsIncrementalWork,
		},
		{
			name: "needs both",
			lr:   languageReport{FullRatio: 1.1, EditRatio: 1.1, NoEditRatio: 0.1},
			want: readinessNeedsFullAndIncrWork,
		},
		{
			name: "incomplete",
			lr:   languageReport{FullRatio: 0.9, EditRatio: 0.5},
			want: readinessIncompleteMeasurement,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, expectation := classifyReadiness(tt.lr)
			if got != tt.want {
				t.Fatalf("readiness=%q want=%q", got, tt.want)
			}
			if expectation == "" {
				t.Fatal("empty expectation")
			}
		})
	}
}

func boolPtrForBenchRunTest(v bool) *bool { return &v }

func intPtrForBenchRunTest(v int) *int { return &v }

func completeSamplesForBenchRun(language, runDir string) []sample {
	var samples []sample
	for _, suite := range []string{"Full", "IncrementalSingleByteEdit", "IncrementalNoEdit"} {
		samples = append(samples,
			sample{Suite: suite, Language: language, Backend: "gotreesitter", Iterations: 1, Metrics: map[string]float64{"ns/op": 50}, Source: runDir + "/container.log"},
			sample{Suite: suite, Language: language, Backend: "tree-sitter-c", Iterations: 1, Metrics: map[string]float64{"ns/op": 100}, Source: runDir + "/container.log"},
		)
	}
	return samples
}

func benchRunSamplesWithGoValues(language, runDir string, fullGo, editGo, noEditGo float64) []sample {
	goBySuite := map[string]float64{
		"Full":                      fullGo,
		"IncrementalSingleByteEdit": editGo,
		"IncrementalNoEdit":         noEditGo,
	}
	var samples []sample
	for _, suite := range []string{"Full", "IncrementalSingleByteEdit", "IncrementalNoEdit"} {
		samples = append(samples,
			sample{Suite: suite, Language: language, Backend: "gotreesitter", Iterations: 1, Metrics: map[string]float64{"ns/op": goBySuite[suite]}, Source: runDir + "/container.log"},
			sample{Suite: suite, Language: language, Backend: "tree-sitter-c", Iterations: 1, Metrics: map[string]float64{"ns/op": 100}, Source: runDir + "/container.log"},
		)
	}
	return samples
}

func benchLanguageForRunTest(t *testing.T, r report, language string) languageReport {
	t.Helper()
	for _, lr := range r.Languages {
		if lr.Language == language {
			return lr
		}
	}
	t.Fatalf("language %q not in report languages %#v", language, r.Languages)
	return languageReport{}
}

func benchLinesForRunTest(language string, goCount, cCount int) []string {
	var lines []string
	for _, suite := range []string{"Full", "IncrementalSingleByteEdit", "IncrementalNoEdit"} {
		for i := 0; i < goCount; i++ {
			lines = append(lines, fmt.Sprintf("BenchmarkParityRealCorpusParse%s/%s/gotreesitter-16 1 50 ns/op 1 files/op", suite, language))
		}
		for i := 0; i < cCount; i++ {
			lines = append(lines, fmt.Sprintf("BenchmarkParityRealCorpusParse%s/%s/tree-sitter-c-16 1 100 ns/op 1 files/op", suite, language))
		}
	}
	return lines
}

func buildParsedBenchRunReport(t *testing.T, containerLog, metadata string) report {
	t.Helper()
	root := t.TempDir()
	runDir := filepath.Join(root, "20260601T000000Z-real-corpus-bench-go")
	if err := os.Mkdir(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if containerLog != "" {
		if err := os.WriteFile(filepath.Join(runDir, "container.log"), []byte(containerLog), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if metadata != "" {
		if err := os.WriteFile(filepath.Join(runDir, "metadata.txt"), []byte(metadata), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files, err := expandInputs([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	samples, err := parseBenchmarkFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	for _, sample := range samples {
		if sample.RunDir != runDir {
			t.Fatalf("sample run dir=%q, want %q (sample=%#v)", sample.RunDir, runDir, sample)
		}
	}
	failures, err := parseFailureFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	resources, err := parseRunResources(files)
	if err != nil {
		t.Fatal(err)
	}
	attempted, err := parseAttemptedLanguagesFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	return buildReport(files, samples, resources, failures, attempted)
}

func TestAbortedRunCannotMeetTargets(t *testing.T) {
	runDir := "/runs/20260601T000000Z-real-corpus-bench-go"
	abortedFailure := func(detail string) []failureSummary {
		return []failureSummary{{
			Language: "go",
			Kind:     readinessBenchmarkRunAborted,
			Detail:   detail,
			Source:   runDir + "/metadata.txt",
		}}
	}
	tests := []struct {
		name     string
		resource *runResource
		failures []failureSummary
		want     string
	}{
		{
			name:     "completed exit zero",
			resource: &runResource{SourceDir: runDir, Language: "go", ExitCode: intPtrForBenchRunTest(0), OOMKilled: boolPtrForBenchRunTest(false)},
			want:     readinessMeetsTargets,
		},
		{
			name:     "exit 137",
			resource: &runResource{SourceDir: runDir, Language: "go", ExitCode: intPtrForBenchRunTest(137), OOMKilled: boolPtrForBenchRunTest(false)},
			failures: abortedFailure("benchmark container exited with code 137 (oom_killed=false)"),
			want:     readinessBenchmarkRunAborted,
		},
		{
			name:     "exit 124 timeout",
			resource: &runResource{SourceDir: runDir, Language: "go", ExitCode: intPtrForBenchRunTest(124), OOMKilled: boolPtrForBenchRunTest(false)},
			failures: abortedFailure("benchmark command timed out with exit code 124"),
			want:     readinessBenchmarkRunAborted,
		},
		{
			name:     "exit 1",
			resource: &runResource{SourceDir: runDir, Language: "go", ExitCode: intPtrForBenchRunTest(1), OOMKilled: boolPtrForBenchRunTest(false)},
			failures: abortedFailure("benchmark container exited with code 1 (oom_killed=false)"),
			want:     readinessBenchmarkRunAborted,
		},
		{
			name:     "oom killed",
			resource: &runResource{SourceDir: runDir, Language: "go", ExitCode: intPtrForBenchRunTest(0), OOMKilled: boolPtrForBenchRunTest(true)},
			want:     readinessBenchmarkRunAborted,
		},
		{
			name:     "missing completion evidence in resource",
			resource: &runResource{SourceDir: runDir, Language: "go"},
			want:     readinessBenchmarkRunAborted,
		},
		{
			name: "missing completion evidence without resource",
			want: readinessBenchmarkRunAborted,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			samples := completeSamplesForBenchRun("go", runDir)
			var resources []runResource
			if tc.resource != nil {
				resources = append(resources, *tc.resource)
			}
			r := buildReport([]string{runDir + "/container.log"}, samples, resources, tc.failures, nil)
			lang := benchLanguageForRunTest(t, r, "go")
			if lang.Readiness != tc.want {
				t.Fatalf("readiness=%q, want %q (lang=%#v)", lang.Readiness, tc.want, lang)
			}
			if lang.FullRatio != 0.5 || lang.EditRatio != 0.5 || lang.NoEditRatio != 0.5 {
				t.Fatalf("diagnostic ratios not preserved: full=%v edit=%v noedit=%v", lang.FullRatio, lang.EditRatio, lang.NoEditRatio)
			}
			if len(r.Benchmarks) != 6 {
				t.Fatalf("benchmark summaries=%d, want 6 diagnostic rows", len(r.Benchmarks))
			}
		})
	}

	completedMetadata := "label=real-corpus-bench-go\nexit_code=0\noom_killed=false\nstate_error=\ncommand=env GTS_REAL_CORPUS_BENCH_LANGS=go go test . -count=1\n"
	containerLog := strings.Join(benchLinesForRunTest("go", 1, 1), "\n") + "\n"
	parsedTests := []struct {
		name      string
		container string
		metadata  string
		want      string
	}{
		{"parsed completed run", containerLog, completedMetadata, readinessMeetsTargets},
		{"parsed exit 137 run", containerLog, strings.Replace(completedMetadata, "exit_code=0", "exit_code=137", 1), readinessBenchmarkRunAborted},
		{"parsed state error run", containerLog, strings.Replace(completedMetadata, "state_error=\n", "state_error=docker exploded\n", 1), readinessBenchmarkRunAborted},
		{"parsed wall timed out run", containerLog, "label=real-corpus-bench-go\nexit_code=0\noom_killed=false\nstate_error=\nwall_timed_out=true\ncommand=timeout --foreground --kill-after=30s 2m env GTS_REAL_CORPUS_BENCH_LANGS=go go test . -count=1\n", readinessBenchmarkRunAborted},
		{"parsed missing completion run", containerLog, "", readinessBenchmarkRunAborted},
		{"parsed incomplete backend repetitions", strings.Join(benchLinesForRunTest("go", 3, 2), "\n") + "\n", strings.Replace(completedMetadata, "-count=1", "-count=3", 1), readinessIncompleteMeasurement},
	}
	for _, tc := range parsedTests {
		t.Run(tc.name, func(t *testing.T) {
			r := buildParsedBenchRunReport(t, tc.container, tc.metadata)
			lang := benchLanguageForRunTest(t, r, "go")
			if lang.Readiness != tc.want {
				t.Fatalf("readiness=%q, want %q (lang=%#v failures=%#v runs=%#v)", lang.Readiness, tc.want, lang, r.Failures, r.Runs)
			}
			if lang.FullRatio != 0.5 || lang.EditRatio != 0.5 || lang.NoEditRatio != 0.5 {
				t.Fatalf("diagnostic ratios not preserved: full=%v edit=%v noedit=%v", lang.FullRatio, lang.EditRatio, lang.NoEditRatio)
			}
		})
	}
}

func TestIncompleteRunPairing(t *testing.T) {
	t.Run("split across completed runs", func(t *testing.T) {
		runA := "/runs/a-real-corpus-bench-go"
		runB := "/runs/b-real-corpus-bench-go"
		var samples []sample
		for _, suite := range []string{"Full", "IncrementalSingleByteEdit", "IncrementalNoEdit"} {
			samples = append(samples,
				sample{Suite: suite, Language: "go", Backend: "gotreesitter", Iterations: 1, Metrics: map[string]float64{"ns/op": 50}, Source: runA + "/container.log"},
				sample{Suite: suite, Language: "go", Backend: "tree-sitter-c", Iterations: 1, Metrics: map[string]float64{"ns/op": 100}, Source: runB + "/container.log"},
			)
		}
		resources := []runResource{
			{SourceDir: runA, Language: "go", ExitCode: intPtrForBenchRunTest(0), OOMKilled: boolPtrForBenchRunTest(false)},
			{SourceDir: runB, Language: "go", ExitCode: intPtrForBenchRunTest(0), OOMKilled: boolPtrForBenchRunTest(false)},
		}
		r := buildReport(nil, samples, resources, nil, nil)
		lang := benchLanguageForRunTest(t, r, "go")
		if lang.Readiness == readinessMeetsTargets {
			t.Fatalf("split runs combined into apparent completeness: %#v", lang)
		}
		if lang.Readiness != readinessIncompleteMeasurement {
			t.Fatalf("readiness=%q, want %q (lang=%#v)", lang.Readiness, readinessIncompleteMeasurement, lang)
		}
		if lang.FullRatio != 0.5 || lang.EditRatio != 0.5 || lang.NoEditRatio != 0.5 {
			t.Fatalf("diagnostic ratios not preserved: full=%v edit=%v noedit=%v", lang.FullRatio, lang.EditRatio, lang.NoEditRatio)
		}
	})

	t.Run("aborted sibling blocks completed run", func(t *testing.T) {
		runA := "/runs/a-real-corpus-bench-go"
		runB := "/runs/b-real-corpus-bench-go"
		samples := completeSamplesForBenchRun("go", runA)
		samples = append(samples, sample{Suite: "Full", Language: "go", Backend: "gotreesitter", Iterations: 1, Metrics: map[string]float64{"ns/op": 1000}, Source: runB + "/container.log"})
		resources := []runResource{
			{SourceDir: runA, Language: "go", ExitCode: intPtrForBenchRunTest(0), OOMKilled: boolPtrForBenchRunTest(false)},
			{SourceDir: runB, Language: "go", ExitCode: intPtrForBenchRunTest(137), OOMKilled: boolPtrForBenchRunTest(false)},
		}
		failures := []failureSummary{{
			Language: "go",
			Kind:     readinessBenchmarkRunAborted,
			Detail:   "benchmark container exited with code 137 (oom_killed=false)",
			Source:   runB + "/metadata.txt",
		}}
		r := buildReport(nil, samples, resources, failures, nil)
		lang := benchLanguageForRunTest(t, r, "go")
		if lang.Readiness != readinessBenchmarkRunAborted {
			t.Fatalf("readiness=%q, want %q (lang=%#v)", lang.Readiness, readinessBenchmarkRunAborted, lang)
		}
		if lang.FullRatio != 0.5 {
			t.Fatalf("full ratio=%v, want qualifying-run ratio 0.5", lang.FullRatio)
		}
		if !strings.Contains(lang.Failure, "137") {
			t.Fatalf("failure=%q, want it to mention exit 137", lang.Failure)
		}
	})

	t.Run("incomplete backend repetitions", func(t *testing.T) {
		containerLog := strings.Join(benchLinesForRunTest("go", 3, 2), "\n") + "\n"
		metadata := "label=real-corpus-bench-go\nexit_code=0\noom_killed=false\nstate_error=\ncommand=env GTS_REAL_CORPUS_BENCH_LANGS=go go test . -count=3\n"
		r := buildParsedBenchRunReport(t, containerLog, metadata)
		lang := benchLanguageForRunTest(t, r, "go")
		if lang.Readiness != readinessIncompleteMeasurement {
			t.Fatalf("readiness=%q, want %q (lang=%#v runs=%#v)", lang.Readiness, readinessIncompleteMeasurement, lang, r.Runs)
		}
	})

	t.Run("two qualifying runs do not pool", func(t *testing.T) {
		older := "/runs/20260601T000000Z-real-corpus-bench-go"
		newer := "/runs/20260608T000000Z-real-corpus-bench-go"
		samples := benchRunSamplesWithGoValues("go", older, 50, 50, 50)
		samples = append(samples, benchRunSamplesWithGoValues("go", newer, 120, 50, 50)...)
		resources := []runResource{
			{SourceDir: older, Language: "go", ExitCode: intPtrForBenchRunTest(0), OOMKilled: boolPtrForBenchRunTest(false)},
			{SourceDir: newer, Language: "go", ExitCode: intPtrForBenchRunTest(0), OOMKilled: boolPtrForBenchRunTest(false)},
		}
		r := buildReport(nil, samples, resources, nil, nil)
		lang := benchLanguageForRunTest(t, r, "go")
		if lang.Readiness == readinessMeetsTargets {
			t.Fatalf("two qualifying runs pooled into a pass: %#v", lang)
		}
		if lang.Readiness != readinessNeedsFullParseWork {
			t.Fatalf("readiness=%q, want %q (lang=%#v)", lang.Readiness, readinessNeedsFullParseWork, lang)
		}
		if lang.FullRatio != 1.2 {
			t.Fatalf("full ratio=%v, want 1.2 from the worst qualifying run", lang.FullRatio)
		}
		if lang.FullGoNanos != 120 || lang.FullCNanos != 100 {
			t.Fatalf("full nanos go=%v c=%v, want 120/100 from the run that set the full ratio", lang.FullGoNanos, lang.FullCNanos)
		}
		if lang.EditRatio != 0.5 || lang.NoEditRatio != 0.5 {
			t.Fatalf("edit=%v noedit=%v, want 0.5/0.5", lang.EditRatio, lang.NoEditRatio)
		}
		if got := lang.GoSuiteMetrics["Full"]["ns/op"]; got != 85 {
			t.Fatalf("pooled diagnostic Full go ns/op=%v, want 85", got)
		}
		foundNote := false
		for _, note := range lang.QualityNotes {
			if note == "2 qualifying runs; verdict uses the worst run" {
				foundNote = true
			}
		}
		if !foundNote {
			t.Fatalf("quality notes=%#v, want worst-run note for 2 qualifying runs", lang.QualityNotes)
		}
	})

	t.Run("two qualifying runs worst per lane", func(t *testing.T) {
		runA := "/runs/20260601T000000Z-real-corpus-bench-go"
		runB := "/runs/20260608T000000Z-real-corpus-bench-go"
		samples := benchRunSamplesWithGoValues("go", runA, 90, 105, 50)
		samples = append(samples, benchRunSamplesWithGoValues("go", runB, 105, 90, 50)...)
		resources := []runResource{
			{SourceDir: runA, Language: "go", ExitCode: intPtrForBenchRunTest(0), OOMKilled: boolPtrForBenchRunTest(false)},
			{SourceDir: runB, Language: "go", ExitCode: intPtrForBenchRunTest(0), OOMKilled: boolPtrForBenchRunTest(false)},
		}
		r := buildReport(nil, samples, resources, nil, nil)
		lang := benchLanguageForRunTest(t, r, "go")
		if lang.Readiness != readinessNeedsFullAndIncrWork {
			t.Fatalf("readiness=%q, want %q (lang=%#v)", lang.Readiness, readinessNeedsFullAndIncrWork, lang)
		}
		if lang.FullRatio != 1.05 || lang.EditRatio != 1.05 || lang.NoEditRatio != 0.5 {
			t.Fatalf("ratios full=%v edit=%v noedit=%v, want 1.05/1.05/0.5", lang.FullRatio, lang.EditRatio, lang.NoEditRatio)
		}
		if lang.FullGoNanos != 105 || lang.FullCNanos != 100 || lang.EditGoNanos != 105 || lang.EditCNanos != 100 {
			t.Fatalf("nanos full=%v/%v edit=%v/%v, want 105/100 for both worst lanes", lang.FullGoNanos, lang.FullCNanos, lang.EditGoNanos, lang.EditCNanos)
		}
	})
}

func TestLogScannerRejectsOversizedRecord(t *testing.T) {
	t.Run("container log", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "container.log")
		data := strings.Repeat("x", logScannerMaxTokenSize+1) + "\nMaximum resident set size (kbytes): 1234\n"
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		files, err := expandInputs([]string{dir})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parseRunResources(files); err == nil {
			t.Fatal("parseRunResources accepted oversized record")
		} else {
			if !strings.Contains(err.Error(), path) {
				t.Fatalf("error %q does not retain input path %q", err, path)
			}
			if !strings.Contains(err.Error(), "token too long") {
				t.Fatalf("error %q does not report token too long", err)
			}
		}
	})
	t.Run("metadata", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "metadata.txt")
		data := "command=" + strings.Repeat("y", logScannerMaxTokenSize+1) + "\n"
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		files, err := expandInputs([]string{dir})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parseRunResources(files); err == nil {
			t.Fatal("parseRunResources accepted oversized metadata record")
		} else {
			if !strings.Contains(err.Error(), path) {
				t.Fatalf("error %q does not retain input path %q", err, path)
			}
			if !strings.Contains(err.Error(), "token too long") {
				t.Fatalf("error %q does not report token too long", err)
			}
		}
	})
}

// FU-012: a multi-language run that exits 1 because one language's
// benchmark failed must not mark the other languages aborted.
func TestExitCodeOneRunDoesNotAbortOtherLanguages(t *testing.T) {
	run := "20260601T000000Z-bench"
	container := strings.Join(benchLinesForRunTest("c", 1, 1), "\n") + "\n" +
		"--- FAIL: BenchmarkParityRealCorpusParseFull/cpp\n" +
		"    benchmark_real_corpus_parity_test.go:167: structural parity mismatch before benchmark for cpp/x.cpp: shape go=children=0 c=children=1\n"
	metadata := "exit_code=1\noom_killed=false\n" +
		"command=env GTS_REAL_CORPUS_BENCH_LANGS=c,cpp go test . -count=1\n"
	r, _ := buildParsedBenchFixtureReport(t, []benchFixtureFileForTest{
		{rel: run + "/container.log", content: container},
		{rel: run + "/metadata.txt", content: metadata},
	})
	if got := benchLanguageForRunTest(t, r, "c").Readiness; got != readinessMeetsTargets {
		t.Fatalf("c readiness=%q, want %q (failures=%#v runs=%#v)", got, readinessMeetsTargets, r.Failures, r.Runs)
	}
	if got := benchLanguageForRunTest(t, r, "cpp").Readiness; got != readinessParityBlocked {
		t.Fatalf("cpp readiness=%q, want %q (failures=%#v runs=%#v)", got, readinessParityBlocked, r.Failures, r.Runs)
	}
}

// FU-113: pooled medians across runs must not replace the worst-run
// verdict when the pooled ratio exceeds every run's own ratio.
func TestPooledMedianDoesNotRejectIndividuallyPassingRuns(t *testing.T) {
	suites := []string{"Full", "IncrementalSingleByteEdit", "IncrementalNoEdit"}
	var samples []sample
	addRun := func(runDir string, goVals, cVals []float64) {
		for _, suite := range suites {
			for _, v := range goVals {
				samples = append(samples, sample{Suite: suite, Language: "go", Backend: "gotreesitter", Iterations: 1, Metrics: map[string]float64{"ns/op": v}, Source: runDir + "/container.log"})
			}
			for _, v := range cVals {
				samples = append(samples, sample{Suite: suite, Language: "go", Backend: "tree-sitter-c", Iterations: 1, Metrics: map[string]float64{"ns/op": v}, Source: runDir + "/container.log"})
			}
		}
	}
	run1 := "/runs/20260601T000000Z-real-corpus-bench-go"
	run2 := "/runs/20260608T000000Z-real-corpus-bench-go"
	addRun(run1, []float64{100, 100, 100}, []float64{1, 100, 100})
	addRun(run2, []float64{1, 1, 1}, []float64{1, 1, 1})
	resources := []runResource{
		{SourceDir: run1, Language: "go", ExitCode: intPtrForBenchRunTest(0), OOMKilled: boolPtrForBenchRunTest(false), ExpectedRepetitions: 3},
		{SourceDir: run2, Language: "go", ExitCode: intPtrForBenchRunTest(0), OOMKilled: boolPtrForBenchRunTest(false), ExpectedRepetitions: 3},
	}
	r := buildReport(nil, samples, resources, nil, nil)
	lang := benchLanguageForRunTest(t, r, "go")
	if lang.FullRatio != 1.0 || lang.EditRatio != 1.0 || lang.NoEditRatio != 1.0 {
		t.Fatalf("ratios full=%v edit=%v noedit=%v, want 1/1/1 (lang=%#v)", lang.FullRatio, lang.EditRatio, lang.NoEditRatio, lang)
	}
	if lang.Readiness != readinessMeetsTargets {
		t.Fatalf("readiness=%q, want %q (lang=%#v)", lang.Readiness, readinessMeetsTargets, lang)
	}
}

// FU-114: unequal backend repetitions in one run are not paired.
func TestUnequalBackendRepetitionsAreNotPaired(t *testing.T) {
	suites := []string{"Full", "IncrementalSingleByteEdit", "IncrementalNoEdit"}
	runDir := "/runs/20260601T000000Z-real-corpus-bench-go"
	makeSamples := func(goVals, cVals []float64) []sample {
		var samples []sample
		for _, suite := range suites {
			for _, v := range goVals {
				samples = append(samples, sample{Suite: suite, Language: "go", Backend: "gotreesitter", Iterations: 1, Metrics: map[string]float64{"ns/op": v}, Source: runDir + "/container.log"})
			}
			for _, v := range cVals {
				samples = append(samples, sample{Suite: suite, Language: "go", Backend: "tree-sitter-c", Iterations: 1, Metrics: map[string]float64{"ns/op": v}, Source: runDir + "/container.log"})
			}
		}
		return samples
	}
	build := func(goVals, cVals []float64, expected int) report {
		resources := []runResource{{SourceDir: runDir, Language: "go", ExitCode: intPtrForBenchRunTest(0), OOMKilled: boolPtrForBenchRunTest(false), ExpectedRepetitions: expected}}
		return buildReport(nil, makeSamples(goVals, cVals), resources, nil, nil)
	}
	if complete, reason := runPairingComplete("go", makeSamples([]float64{50, 120}, []float64{100}), 1); complete || !strings.Contains(reason, "2") || !strings.Contains(reason, "1") {
		t.Fatalf("runPairingComplete unequal = %v, %q, want incomplete with both counts", complete, reason)
	}
	lang := benchLanguageForRunTest(t, build([]float64{50, 120}, []float64{100}, 1), "go")
	if lang.Readiness == readinessMeetsTargets {
		t.Fatalf("unequal repetitions qualified as paired: %#v", lang)
	}
	if lang.Readiness != readinessIncompleteMeasurement {
		t.Fatalf("readiness=%q, want %q (lang=%#v)", lang.Readiness, readinessIncompleteMeasurement, lang)
	}
	lang = benchLanguageForRunTest(t, build([]float64{50, 120}, []float64{100, 100}, 2), "go")
	if lang.Readiness != readinessMeetsTargets {
		t.Fatalf("equal repetitions readiness=%q, want %q (lang=%#v)", lang.Readiness, readinessMeetsTargets, lang)
	}
}
