package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	abortSiblingStaleRun           = "20260501T000000Z-real-corpus-bench-go"
	abortSiblingOlderRun           = "20260601T000000Z-real-corpus-bench-go"
	abortSiblingNewerRun           = "20260608T000000Z-real-corpus-bench-go"
	abortSiblingCompletedMetadata  = "label=real-corpus-bench-go\nexit_code=0\noom_killed=false\nstate_error=\ncommand=env GTS_REAL_CORPUS_BENCH_LANGS=go go test . -count=1\n"
	abortSiblingLabelledOOM        = "label=real-corpus-bench-go\nexit_code=137\noom_killed=true\nstate_error=\ncommand=env GTS_REAL_CORPUS_BENCH_LANGS=go go test . -count=1\n"
	abortSiblingUnlabelledOOM      = "exit_code=137\noom_killed=true\nstate_error=\n"
	abortSiblingCorpusExitMetadata = "label=real-corpus-bench-go\nexit_code=1\noom_killed=false\nstate_error=\ncommand=env GTS_REAL_CORPUS_BENCH_LANGS=go go test . -count=1\n"
	abortSiblingCorpusLog          = "--- FAIL: BenchmarkParityRealCorpusParseFull/go\n    benchmark_real_corpus_parity_test.go:401: real corpus filters selected no files under /corpus-sources/go\n--- FAIL: BenchmarkParityRealCorpusParseFull\n"
	abortSiblingOneSampleLog       = "BenchmarkParityRealCorpusParseFull/go/gotreesitter 1 1000 ns/op\n"
	abortSiblingNoSampleLog        = "signal: killed\n"
	abortSiblingNote               = "1 aborted run(s) block the verdict; ratios come from the completed run(s) and are diagnostic only"
)

// A const cannot hold a function result, so the complete log is a function.
func abortSiblingCompleteLog() string {
	return strings.Join(benchLinesForRunTest("go", 1, 1), "\n") + "\n"
}

type benchFixtureFileForTest struct {
	rel     string
	content string
}

func buildParsedBenchFixtureReport(t *testing.T, fixtures []benchFixtureFileForTest) (report, string) {
	t.Helper()
	root := t.TempDir()
	for _, fixture := range fixtures {
		path := filepath.Join(root, filepath.FromSlash(fixture.rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(fixture.content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files, err := expandInputs([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != len(fixtures) {
		t.Fatalf("expandInputs returned %d files, want %d fixtures: %#v", len(files), len(fixtures), files)
	}
	samples, err := parseBenchmarkFiles(files)
	if err != nil {
		t.Fatal(err)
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
	return buildReport(files, samples, resources, failures, attempted), root
}

func TestAbortedRunBlocksCompletedSibling(t *testing.T) {
	parsedTests := []struct {
		name     string
		log      string
		metadata string
	}{
		{name: "labelled abort after one sample", log: abortSiblingOneSampleLog, metadata: abortSiblingLabelledOOM},
		{name: "labelled abort before any sample", log: abortSiblingNoSampleLog, metadata: abortSiblingLabelledOOM},
		{name: "unlabelled abort after one sample", log: abortSiblingOneSampleLog, metadata: abortSiblingUnlabelledOOM},
		{name: "unlabelled abort before any sample", log: abortSiblingNoSampleLog, metadata: abortSiblingUnlabelledOOM},
	}
	for _, tc := range parsedTests {
		t.Run(tc.name, func(t *testing.T) {
			r, root := buildParsedBenchFixtureReport(t, []benchFixtureFileForTest{
				{rel: abortSiblingOlderRun + "/container.log", content: abortSiblingCompleteLog()},
				{rel: abortSiblingOlderRun + "/metadata.txt", content: abortSiblingCompletedMetadata},
				{rel: abortSiblingNewerRun + "/container.log", content: tc.log},
				{rel: abortSiblingNewerRun + "/metadata.txt", content: tc.metadata},
			})
			lang := benchLanguageForRunTest(t, r, "go")
			if lang.Readiness != readinessBenchmarkRunAborted {
				t.Fatalf("readiness=%q, want %q (lang=%#v failures=%#v)", lang.Readiness, readinessBenchmarkRunAborted, lang, r.Failures)
			}
			if lang.FullRatio != 0.5 || lang.EditRatio != 0.5 || lang.NoEditRatio != 0.5 {
				t.Fatalf("ratios full=%v edit=%v noedit=%v, want 0.5/0.5/0.5", lang.FullRatio, lang.EditRatio, lang.NoEditRatio)
			}
			if !lang.OOMKilled {
				t.Fatalf("OOMKilled=false, want true (lang=%#v)", lang)
			}
			if lang.Failure == "" {
				t.Fatalf("failure empty (lang=%#v)", lang)
			}
			if !strings.HasPrefix(lang.FailureSource, filepath.Join(root, abortSiblingNewerRun)) {
				t.Fatalf("failure source=%q, want prefix %q", lang.FailureSource, filepath.Join(root, abortSiblingNewerRun))
			}
			if !hasString(lang.QualityNotes, abortSiblingNote) {
				t.Fatalf("quality notes=%#v, want %q", lang.QualityNotes, abortSiblingNote)
			}
		})
	}

	t.Run("stale corpus-unavailable run exits 1", func(t *testing.T) {
		r, root := buildParsedBenchFixtureReport(t, []benchFixtureFileForTest{
			{rel: abortSiblingStaleRun + "/container.log", content: abortSiblingCorpusLog},
			{rel: abortSiblingStaleRun + "/metadata.txt", content: abortSiblingCorpusExitMetadata},
			{rel: abortSiblingOlderRun + "/container.log", content: abortSiblingCompleteLog()},
			{rel: abortSiblingOlderRun + "/metadata.txt", content: abortSiblingCompletedMetadata},
		})
		found := false
		for _, failure := range r.Failures {
			if failure.Language == "go" && failure.Kind == readinessCorpusUnavailable {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("failures=%#v, want a corpus-unavailable failure for go", r.Failures)
		}
		lang := benchLanguageForRunTest(t, r, "go")
		if lang.Readiness != readinessBenchmarkRunAborted {
			t.Fatalf("readiness=%q, want %q (lang=%#v failures=%#v)", lang.Readiness, readinessBenchmarkRunAborted, lang, r.Failures)
		}
		if !strings.Contains(lang.Failure, "exit code 1") {
			t.Fatalf("failure=%q, want it to mention exit code 1", lang.Failure)
		}
		if lang.FullRatio != 0.5 || lang.EditRatio != 0.5 || lang.NoEditRatio != 0.5 {
			t.Fatalf("ratios full=%v edit=%v noedit=%v, want 0.5/0.5/0.5", lang.FullRatio, lang.EditRatio, lang.NoEditRatio)
		}
		if !strings.HasPrefix(lang.FailureSource, filepath.Join(root, abortSiblingStaleRun)) {
			t.Fatalf("failure source=%q, want prefix %q", lang.FailureSource, filepath.Join(root, abortSiblingStaleRun))
		}
		if !hasString(lang.QualityNotes, abortSiblingNote) {
			t.Fatalf("quality notes=%#v, want %q", lang.QualityNotes, abortSiblingNote)
		}
	})

	t.Run("abort hidden behind a stale failure", func(t *testing.T) {
		completed := "/runs/20260601T000000Z-real-corpus-bench-go"
		aborted := "/runs/20260608T000000Z-custom"
		samples := completeSamplesForBenchRun("go", completed)
		resources := []runResource{
			{SourceDir: completed, Language: "go", ExitCode: intPtrForBenchRunTest(0), OOMKilled: boolPtrForBenchRunTest(false)},
			{SourceDir: aborted, ExitCode: intPtrForBenchRunTest(137), OOMKilled: boolPtrForBenchRunTest(true)},
		}
		failures := []failureSummary{
			{Language: "go", Kind: readinessCorpusUnavailable, Detail: "real corpus filters selected no files under /corpus-sources/go", Source: "/runs/20260501T000000Z-real-corpus-bench-go/container.log:7"},
			{Language: "go", Kind: readinessBenchmarkRunAborted, Detail: "benchmark container exited with code 137 (oom_killed=true)", Source: aborted + "/metadata.txt"},
		}
		r := buildReport(nil, samples, resources, failures, nil)
		lang := benchLanguageForRunTest(t, r, "go")
		if lang.Readiness != readinessBenchmarkRunAborted {
			t.Fatalf("readiness=%q, want %q (lang=%#v)", lang.Readiness, readinessBenchmarkRunAborted, lang)
		}
		if !strings.Contains(lang.Failure, "137") {
			t.Fatalf("failure=%q, want it to mention 137", lang.Failure)
		}
		if lang.FullRatio != 0.5 {
			t.Fatalf("full ratio=%v, want 0.5", lang.FullRatio)
		}
	})

	t.Run("abort in a run folder not filed under the language", func(t *testing.T) {
		completed := "/runs/20260601T000000Z-real-corpus-bench-go"
		aborted := "/runs/20260608T000000Z-retry"
		samples := completeSamplesForBenchRun("go", completed)
		samples = append(samples, sample{Suite: "Full", Language: "go", Backend: "gotreesitter", Iterations: 1, Metrics: map[string]float64{"ns/op": 1000}, Source: aborted + "/container.log"})
		resources := []runResource{
			{SourceDir: completed, Language: "go", ExitCode: intPtrForBenchRunTest(0), OOMKilled: boolPtrForBenchRunTest(false)},
			{SourceDir: aborted, ExitCode: intPtrForBenchRunTest(137), OOMKilled: boolPtrForBenchRunTest(true)},
		}
		r := buildReport(nil, samples, resources, nil, nil)
		lang := benchLanguageForRunTest(t, r, "go")
		if lang.Readiness != readinessBenchmarkRunAborted {
			t.Fatalf("readiness=%q, want %q (lang=%#v)", lang.Readiness, readinessBenchmarkRunAborted, lang)
		}
		if !strings.Contains(lang.Failure, "OOM-killed") {
			t.Fatalf("failure=%q, want it to mention OOM-killed", lang.Failure)
		}
		if lang.FailureSource != aborted {
			t.Fatalf("failure source=%q, want %q", lang.FailureSource, aborted)
		}
		if lang.FullRatio != 0.5 {
			t.Fatalf("full ratio=%v, want 0.5", lang.FullRatio)
		}
	})
}

func TestCompletedRunStillQualifiesWithoutExplicitAbort(t *testing.T) {
	assertQualifies := func(t *testing.T, r report) {
		t.Helper()
		lang := benchLanguageForRunTest(t, r, "go")
		if lang.Readiness != readinessMeetsTargets {
			t.Fatalf("readiness=%q, want %q (lang=%#v failures=%#v)", lang.Readiness, readinessMeetsTargets, lang, r.Failures)
		}
		if lang.FullRatio != 0.5 || lang.EditRatio != 0.5 || lang.NoEditRatio != 0.5 {
			t.Fatalf("ratios full=%v edit=%v noedit=%v, want 0.5/0.5/0.5", lang.FullRatio, lang.EditRatio, lang.NoEditRatio)
		}
		for _, note := range lang.QualityNotes {
			if strings.Contains(note, "aborted run(s)") {
				t.Fatalf("quality note %q claims an aborted run blocks the verdict (lang=%#v)", note, lang)
			}
		}
	}

	t.Run("runner log copy without metadata", func(t *testing.T) {
		r, _ := buildParsedBenchFixtureReport(t, []benchFixtureFileForTest{
			{rel: "docker/" + abortSiblingOlderRun + "/container.log", content: abortSiblingCompleteLog()},
			{rel: "docker/" + abortSiblingOlderRun + "/metadata.txt", content: abortSiblingCompletedMetadata},
			{rel: "go.runner.log", content: abortSiblingCompleteLog()},
			{rel: "matrix_metadata.txt", content: "schema=real-corpus-bench-matrix-v1\nlangs=go\ncount=1\n"},
		})
		assertQualifies(t, r)
	})

	t.Run("sibling run without metadata", func(t *testing.T) {
		r, _ := buildParsedBenchFixtureReport(t, []benchFixtureFileForTest{
			{rel: abortSiblingOlderRun + "/container.log", content: abortSiblingCompleteLog()},
			{rel: abortSiblingOlderRun + "/metadata.txt", content: abortSiblingCompletedMetadata},
			{rel: abortSiblingNewerRun + "/container.log", content: abortSiblingCompleteLog()},
		})
		assertQualifies(t, r)
	})

	t.Run("aborted run of another language", func(t *testing.T) {
		r, _ := buildParsedBenchFixtureReport(t, []benchFixtureFileForTest{
			{rel: abortSiblingOlderRun + "/container.log", content: abortSiblingCompleteLog()},
			{rel: abortSiblingOlderRun + "/metadata.txt", content: abortSiblingCompletedMetadata},
			{rel: "20260608T000000Z-real-corpus-bench-python/metadata.txt", content: "label=real-corpus-bench-python\nexit_code=137\noom_killed=true\nstate_error=\n"},
		})
		assertQualifies(t, r)
		if got := benchLanguageForRunTest(t, r, "python").Readiness; got != readinessBenchmarkRunAborted {
			t.Fatalf("python readiness=%q, want %q", got, readinessBenchmarkRunAborted)
		}
	})
}
