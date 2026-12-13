package main

import (
	"strings"
	"testing"
)

// RF-2063b: ownership_fixup.log sits next to container.log in a run
// folder and shares the run's exit_code=1, but it has no FAIL lines.
// The exit-1 abort rule must be applied once per run, not once per
// log file, so a completed sibling language (c) must not be marked
// aborted because of the fixup log while the language named by a
// FAIL line in container.log (cpp) is aborted.
func TestExitCodeOneOwnershipFixupLogDoesNotAbortSibling(t *testing.T) {
	run := "20260601T000000Z-bench"
	container := strings.Join(benchLinesForRunTest("c", 1, 1), "\n") + "\n" +
		"--- FAIL: BenchmarkParityRealCorpusParseFull/cpp\n" +
		"    benchmark_real_corpus_parity_test.go:167: cpp benchmark failed\n"
	ownershipFixup := "chown: changing ownership of '/workspace': Operation not permitted\n"
	metadata := "exit_code=1\n" +
		"command=env GTS_REAL_CORPUS_BENCH_LANGS=c,cpp go test . -count=1\n"
	r, _ := buildParsedBenchFixtureReport(t, []benchFixtureFileForTest{
		{rel: run + "/container.log", content: container},
		{rel: run + "/ownership_fixup.log", content: ownershipFixup},
		{rel: run + "/metadata.txt", content: metadata},
	})
	if got := benchLanguageForRunTest(t, r, "c").Readiness; got != readinessMeetsTargets {
		t.Fatalf("c readiness=%q, want %q (failures=%#v runs=%#v)", got, readinessMeetsTargets, r.Failures, r.Runs)
	}
	if got := benchLanguageForRunTest(t, r, "cpp").Readiness; got != readinessBenchmarkRunAborted {
		t.Fatalf("cpp readiness=%q, want %q (failures=%#v runs=%#v)", got, readinessBenchmarkRunAborted, r.Failures, r.Runs)
	}
	for _, failure := range r.Failures {
		if failure.Language == "c" && failure.Kind == readinessBenchmarkRunAborted {
			t.Fatalf("c has aborted failure %#v, want none (failures=%#v)", failure, r.Failures)
		}
	}
}
