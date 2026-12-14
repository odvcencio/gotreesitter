package main

import (
	"strings"
	"testing"
)

// RF-2063a item 1: Go prints nested sub-benchmark FAIL lines indented,
// e.g. "    --- FAIL: BenchmarkParityRealCorpusParseFull/cpp/gotreesitter".
// Only the language segment (cpp) may become a report row; the backend
// segment must not create a fake "cpp/gotreesitter" language.
func TestNestedBenchmarkFailureNamesOnlyLanguage(t *testing.T) {
	run := "20260601T000000Z-bench"
	container := "BenchmarkParityRealCorpusParseFull\n" +
		"BenchmarkParityRealCorpusParseFull/cpp\n" +
		"    --- FAIL: BenchmarkParityRealCorpusParseFull/cpp/gotreesitter (0.00s)\n" +
		"        benchmark_real_corpus_parity_test.go:200: backend failed\n" +
		"    --- FAIL: BenchmarkParityRealCorpusParseFull/cpp (0.00s)\n" +
		"--- FAIL: BenchmarkParityRealCorpusParseFull (0.00s)\n"
	metadata := "exit_code=1\n" +
		"command=env GTS_REAL_CORPUS_BENCH_LANGS=cpp go test . -count=1\n"
	r, _ := buildParsedBenchFixtureReport(t, []benchFixtureFileForTest{
		{rel: run + "/container.log", content: container},
		{rel: run + "/metadata.txt", content: metadata},
	})
	for _, failure := range r.Failures {
		if strings.Contains(failure.Language, "/") {
			t.Fatalf("failure language %q contains a backend segment (failures=%#v)", failure.Language, r.Failures)
		}
	}
	if len(r.Languages) != 1 || r.Languages[0].Language != "cpp" {
		t.Fatalf("languages=%#v, want exactly one row for cpp (failures=%#v)", r.Languages, r.Failures)
	}
	if got := r.Languages[0].Readiness; got != readinessBenchmarkRunAborted {
		t.Fatalf("cpp readiness=%q, want %q (languages=%#v failures=%#v)", got, readinessBenchmarkRunAborted, r.Languages, r.Failures)
	}
	aborted := 0
	for _, failure := range r.Failures {
		if failure.Language == "cpp" && failure.Kind == readinessBenchmarkRunAborted {
			aborted++
		}
	}
	if aborted != 1 {
		t.Fatalf("cpp run-aborted failures=%d, want exactly 1 (failures=%#v)", aborted, r.Failures)
	}
}

// RF-2063a item 2: exit code 1 with no FAIL line naming a language
// (a panic or test timeout) aborts every language in the run.
func TestExitCodeOnePanicAbortsEveryLanguage(t *testing.T) {
	run := "20260601T000000Z-bench"
	container := strings.Join(benchLinesForRunTest("c", 1, 1), "\n") + "\n" +
		strings.Join(benchLinesForRunTest("cpp", 1, 1), "\n") + "\n" +
		"panic: runtime error: invalid memory address or nil pointer dereference\n" +
		"goroutine 123 [running]:\n" +
		"FAIL\tgithub.com/example/cgo_harness\t0.123s\n"
	metadata := "exit_code=1\n" +
		"command=env GTS_REAL_CORPUS_BENCH_LANGS=c,cpp go test . -count=1\n"
	r, _ := buildParsedBenchFixtureReport(t, []benchFixtureFileForTest{
		{rel: run + "/container.log", content: container},
		{rel: run + "/ownership_fixup.log", content: "chown: changing ownership of '/workspace': Operation not permitted\n"},
		{rel: run + "/metadata.txt", content: metadata},
	})
	for _, language := range []string{"c", "cpp"} {
		lang := benchLanguageForRunTest(t, r, language)
		if lang.Readiness != readinessBenchmarkRunAborted {
			t.Fatalf("%s readiness=%q, want %q (failures=%#v)", language, lang.Readiness, readinessBenchmarkRunAborted, r.Failures)
		}
	}
	aborted := map[string]bool{}
	for _, failure := range r.Failures {
		if failure.Kind == readinessBenchmarkRunAborted {
			aborted[failure.Language] = true
		}
	}
	if !aborted["c"] || !aborted["cpp"] {
		t.Fatalf("aborted failures=%#v, want entries for c and cpp (failures=%#v)", aborted, r.Failures)
	}
}
