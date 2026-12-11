package main

import (
	"strings"
	"testing"
)

func coverageGapLanguage(t *testing.T, r report, language string) languageReport {
	t.Helper()
	for _, lr := range r.Languages {
		if lr.Language == language {
			return lr
		}
	}
	t.Fatalf("language %q not in report languages %#v", language, r.Languages)
	return languageReport{}
}

func TestBuildReportCoverageGapGoSamplesButNoCSamples(t *testing.T) {
	samples := []sample{
		{Suite: "Full", Language: "go", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 100}},
	}
	r := buildReport(nil, samples, nil, nil, []string{"go"})
	lr := coverageGapLanguage(t, r, "go")
	if !strings.Contains(lr.Failure, "Go samples but no C samples") {
		t.Fatalf("Failure = %q, want Go-only coverage gap message", lr.Failure)
	}
	if !strings.Contains(lr.Expectation, "Go samples but no C samples") {
		t.Fatalf("Expectation = %q, want Go-only coverage gap message", lr.Expectation)
	}
	if strings.Contains(lr.Failure, "emitted no BenchmarkParityRealCorpusParse samples") {
		t.Fatalf("Failure = %q, must not use the no-samples-on-either-side message", lr.Failure)
	}
}

func TestBuildReportCoverageGapCSamplesButNoGoSamples(t *testing.T) {
	samples := []sample{
		{Suite: "Full", Language: "go", Backend: "tree-sitter-c", Metrics: map[string]float64{"ns/op": 100}},
	}
	r := buildReport(nil, samples, nil, nil, []string{"go"})
	lr := coverageGapLanguage(t, r, "go")
	if !strings.Contains(lr.Failure, "C samples but no Go samples") {
		t.Fatalf("Failure = %q, want C-only coverage gap message", lr.Failure)
	}
	if !strings.Contains(lr.Expectation, "C samples but no Go samples") {
		t.Fatalf("Expectation = %q, want C-only coverage gap message", lr.Expectation)
	}
	if strings.Contains(lr.Failure, "Go samples but no C samples") {
		t.Fatalf("Failure = %q, must not use the Go-only coverage gap message", lr.Failure)
	}
}

func TestBuildReportCoverageGapNoSamplesOnEitherSide(t *testing.T) {
	r := buildReport(nil, nil, nil, nil, []string{"go"})
	lr := coverageGapLanguage(t, r, "go")
	wantFailure := "benchmark command selected language but emitted no BenchmarkParityRealCorpusParse samples or parity failure"
	if lr.Failure != wantFailure {
		t.Fatalf("Failure = %q, want %q", lr.Failure, wantFailure)
	}
	if !strings.Contains(lr.Expectation, "emitted no full, single-byte edit, or no-edit benchmark samples") {
		t.Fatalf("Expectation = %q, want existing no-samples message", lr.Expectation)
	}
}

func TestBuildReportCoverageGapPreservedWhenFailureAlsoPresent(t *testing.T) {
	samples := []sample{
		{Suite: "Full", Language: "go", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 100}},
	}
	failures := []failureSummary{{
		Language: "go",
		Kind:     readinessParityBlocked,
		File:     "large.go",
		Detail:   "strict parity failed",
		Source:   "container.log:5",
	}}
	r := buildReport(nil, samples, nil, failures, []string{"go"})
	lr := coverageGapLanguage(t, r, "go")
	if !strings.Contains(lr.Failure, "Go samples but no C samples") {
		t.Fatalf("Failure = %q, want coverage-gap message preserved", lr.Failure)
	}
	if !strings.Contains(lr.Failure, "large.go: strict parity failed") {
		t.Fatalf("Failure = %q, want first-failure message appended", lr.Failure)
	}
	if lr.FailureSource != "container.log:5" {
		t.Fatalf("FailureSource = %q, want container.log:5", lr.FailureSource)
	}
}

func TestBuildReportCoverageGapSamplesInDifferentSuites(t *testing.T) {
	samples := []sample{
		{Suite: "Full", Language: "go", Backend: "gotreesitter", Metrics: map[string]float64{"ns/op": 100}},
		{Suite: "IncrementalNoEdit", Language: "go", Backend: "tree-sitter-c", Metrics: map[string]float64{"ns/op": 100}},
	}
	r := buildReport(nil, samples, nil, nil, []string{"go"})
	lr := coverageGapLanguage(t, r, "go")
	want := "no suite has both Go and C samples: Go has Full, C has IncrementalNoEdit"
	if lr.Failure != want {
		t.Fatalf("Failure = %q, want %q", lr.Failure, want)
	}
	if lr.Expectation == "" {
		t.Fatalf("Expectation is empty, want coverage gap explanation")
	}
}

func TestBuildReportNoSamplesWithParityFailure(t *testing.T) {
	failures := []failureSummary{{
		Language: "go",
		Kind:     readinessParityBlocked,
		File:     "large.go",
		Detail:   "strict parity failed",
		Source:   "container.log:5",
	}}
	r := buildReport(nil, nil, nil, failures, []string{"go"})
	lr := coverageGapLanguage(t, r, "go")
	if strings.Contains(lr.Failure, "or parity failure") || strings.Contains(lr.Expectation, "and no parity failure") {
		t.Fatalf("Failure = %q, Expectation = %q; must not claim no parity failure", lr.Failure, lr.Expectation)
	}
	wantExpectation := "The selected language produced no benchmark samples because strict parity failed. See the failure detail and source."
	if !strings.Contains(lr.Expectation, wantExpectation) {
		t.Fatalf("Expectation = %q, want it to contain %q", lr.Expectation, wantExpectation)
	}
	if !strings.Contains(lr.Failure, "large.go: strict parity failed") {
		t.Fatalf("Failure = %q, want failure detail kept", lr.Failure)
	}
	if lr.FailureSource != "container.log:5" {
		t.Fatalf("FailureSource = %q, want container.log:5", lr.FailureSource)
	}
}
