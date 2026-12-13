package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// The same cpp FAIL line in two different run folders must not
// collapse into one failure: the second run would look FAIL-free,
// so the exit-1 rule would abort every language in it, including
// the completed c samples.
func TestSameFailureInTwoRunDirsDoesNotAbortSiblingLanguage(t *testing.T) {
	olderRun := "20260601T000000Z-bench"
	newerRun := "20260608T000000Z-bench"
	container := strings.Join(benchLinesForRunTest("c", 1, 1), "\n") + "\n" +
		"--- FAIL: BenchmarkParityRealCorpusParseFull/cpp\n" +
		"    benchmark_real_corpus_parity_test.go:167: cpp benchmark failed\n"
	metadata := "exit_code=1\n" +
		"command=env GTS_REAL_CORPUS_BENCH_LANGS=c,cpp go test . -count=1\n"
	r, _ := buildParsedBenchFixtureReport(t, []benchFixtureFileForTest{
		{rel: olderRun + "/container.log", content: container},
		{rel: olderRun + "/metadata.txt", content: metadata},
		{rel: newerRun + "/container.log", content: container},
		{rel: newerRun + "/metadata.txt", content: metadata},
	})
	if got := benchLanguageForRunTest(t, r, "c").Readiness; got != readinessMeetsTargets {
		t.Fatalf("c readiness=%q, want %q (failures=%#v runs=%#v)", got, readinessMeetsTargets, r.Failures, r.Runs)
	}
	if got := benchLanguageForRunTest(t, r, "cpp").Readiness; got != readinessBenchmarkRunAborted {
		t.Fatalf("cpp readiness=%q, want %q (failures=%#v runs=%#v)", got, readinessBenchmarkRunAborted, r.Failures, r.Runs)
	}
	cppRuns := map[string]bool{}
	for _, failure := range r.Failures {
		if failure.Language == "c" && failure.Kind == readinessBenchmarkRunAborted {
			t.Fatalf("c has aborted failure %#v, want none (failures=%#v)", failure, r.Failures)
		}
		if failure.Language == "cpp" && failure.Kind == readinessBenchmarkRunAborted {
			cppRuns[filepath.Base(failure.RunDir)] = true
		}
	}
	if !cppRuns[olderRun] || !cppRuns[newerRun] || len(cppRuns) != 2 {
		t.Fatalf("cpp aborted failures by run=%#v, want one in each of %q and %q (failures=%#v)", cppRuns, olderRun, newerRun, r.Failures)
	}
}

// The synthetic exit-1 failures generated for a run with no FAIL
// line naming a language must also be kept per run folder.
func TestExitCodeOnePanicInTwoRunDirsKeepsFailurePerRun(t *testing.T) {
	olderRun := "20260601T000000Z-bench"
	newerRun := "20260608T000000Z-bench"
	container := strings.Join(benchLinesForRunTest("c", 1, 1), "\n") + "\n" +
		strings.Join(benchLinesForRunTest("cpp", 1, 1), "\n") + "\n" +
		"panic: runtime error: invalid memory address or nil pointer dereference\n"
	metadata := "exit_code=1\n" +
		"command=env GTS_REAL_CORPUS_BENCH_LANGS=c,cpp go test . -count=1\n"
	r, _ := buildParsedBenchFixtureReport(t, []benchFixtureFileForTest{
		{rel: olderRun + "/container.log", content: container},
		{rel: olderRun + "/metadata.txt", content: metadata},
		{rel: newerRun + "/container.log", content: container},
		{rel: newerRun + "/metadata.txt", content: metadata},
	})
	for _, language := range []string{"c", "cpp"} {
		if got := benchLanguageForRunTest(t, r, language).Readiness; got != readinessBenchmarkRunAborted {
			t.Fatalf("%s readiness=%q, want %q (failures=%#v)", language, got, readinessBenchmarkRunAborted, r.Failures)
		}
	}
	byRunLanguage := map[string]map[string]bool{}
	for _, failure := range r.Failures {
		if failure.Kind != readinessBenchmarkRunAborted {
			continue
		}
		run := filepath.Base(failure.RunDir)
		if byRunLanguage[run] == nil {
			byRunLanguage[run] = map[string]bool{}
		}
		byRunLanguage[run][failure.Language] = true
	}
	for _, run := range []string{olderRun, newerRun} {
		if !byRunLanguage[run]["c"] || !byRunLanguage[run]["cpp"] {
			t.Fatalf("aborted failures by run=%#v, want c and cpp in each run (failures=%#v)", byRunLanguage, r.Failures)
		}
	}
}
