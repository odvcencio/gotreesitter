package main

import (
	"io"
	"os"
	"strings"
	"testing"
)

func TestScoreRowsSplitsCleanAndErrorRatios(t *testing.T) {
	rows := []reportRow{
		{Language: "kdl", Sample: "clean1.kdl", Mode: "cgo_full", MedianNS: 10, Parity: paritySummary{Clean: true}},
		{Language: "kdl", Sample: "clean1.kdl", Mode: "go_full", MedianNS: 15, Parity: paritySummary{Clean: true}},
		{Language: "kdl", Sample: "clean2.kdl", Mode: "cgo_full", MedianNS: 10, Parity: paritySummary{Clean: true}},
		{Language: "kdl", Sample: "clean2.kdl", Mode: "go_full", MedianNS: 17, Parity: paritySummary{Clean: true}},
		{Language: "kdl", Sample: "err1.kdl", Mode: "cgo_full", MedianNS: 10, Parity: paritySummary{Clean: false}},
		{Language: "kdl", Sample: "err1.kdl", Mode: "go_full", MedianNS: 1000, Parity: paritySummary{Clean: false}},
	}

	scores := scoreRows(rows)
	if len(scores) != 1 {
		t.Fatalf("scores length = %d, want 1", len(scores))
	}
	s := scores[0]

	// Combined ratio still reflects every sample: (15+17+1000)/(10+10+10) = 34.4x.
	if got, want := s.fullRatio, 1032.0/30.0; !almostEqual(got, want) {
		t.Fatalf("fullRatio = %v, want %v", got, want)
	}
	// Clean ratio isolates the two well-behaved files: (15+17)/(10+10) = 1.6x.
	if got, want := s.cleanRatio, 32.0/20.0; !almostEqual(got, want) {
		t.Fatalf("cleanRatio = %v, want %v", got, want)
	}
	// Error ratio isolates the single error-bearing file: 1000/10 = 100x.
	if got, want := s.errorRatio, 100.0; !almostEqual(got, want) {
		t.Fatalf("errorRatio = %v, want %v", got, want)
	}
	if got, want := s.cleanFileCount, 2; got != want {
		t.Fatalf("cleanFileCount = %d, want %d", got, want)
	}
	if got, want := s.errorFileCount, 1; got != want {
		t.Fatalf("errorFileCount = %d, want %d", got, want)
	}
	if got, want := s.errorFileShare, 1.0/3.0; !almostEqual(got, want) {
		t.Fatalf("errorFileShare = %v, want %v", got, want)
	}
}

func TestScoreRowsCleanRatioZeroWhenNoCleanFiles(t *testing.T) {
	rows := []reportRow{
		{Language: "kdl", Sample: "err1.kdl", Mode: "cgo_full", MedianNS: 10, Parity: paritySummary{Clean: false}},
		{Language: "kdl", Sample: "err1.kdl", Mode: "go_full", MedianNS: 1000, Parity: paritySummary{Clean: false}},
	}

	scores := scoreRows(rows)
	if len(scores) != 1 {
		t.Fatalf("scores length = %d, want 1", len(scores))
	}
	s := scores[0]
	if s.cleanRatio != 0 {
		t.Fatalf("cleanRatio = %v, want 0 (no clean samples measured)", s.cleanRatio)
	}
	if s.cleanFileCount != 0 {
		t.Fatalf("cleanFileCount = %d, want 0", s.cleanFileCount)
	}
	if got, want := s.errorFileShare, 1.0; !almostEqual(got, want) {
		t.Fatalf("errorFileShare = %v, want %v", got, want)
	}
}

func TestModeNSFromMap(t *testing.T) {
	if got := modeNSFromMap(nil, "go_full"); got != 0 {
		t.Fatalf("modeNSFromMap(nil) = %d, want 0", got)
	}
	modes := map[string]*modeAgg{"go_full": {ns: 42}}
	if got, want := modeNSFromMap(modes, "go_full"), int64(42); got != want {
		t.Fatalf("modeNSFromMap = %d, want %d", got, want)
	}
	if got := modeNSFromMap(modes, "cgo_full"); got != 0 {
		t.Fatalf("modeNSFromMap(missing mode) = %d, want 0", got)
	}
}

func TestFileShareText(t *testing.T) {
	if got, want := fileShareText(0, 0), "n/a"; got != want {
		t.Fatalf("fileShareText(0,0) = %q, want %q", got, want)
	}
	if got, want := fileShareText(0, 4), "0.0%"; got != want {
		t.Fatalf("fileShareText(0,4) = %q, want %q", got, want)
	}
	if got, want := fileShareText(1, 3), "33.3%"; got != want {
		t.Fatalf("fileShareText(1,3) = %q, want %q", got, want)
	}
}

func almostEqual(a, b float64) bool {
	const epsilon = 1e-9
	diff := a - b
	if diff < 0 {
		diff = -diff
	}
	return diff <= epsilon
}

func TestScoreRowsUsesPairedSamples(t *testing.T) {
	rows := []reportRow{
		{Language: "go", Sample: "a.go", Mode: "cgo_full", MedianNS: 10, Parity: paritySummary{Clean: true}},
		{Language: "go", Sample: "a.go", Mode: "go_full", MedianNS: 100, Parity: paritySummary{Clean: true}},
		{Language: "go", Sample: "b.go", Mode: "cgo_full", MedianNS: 990, Parity: paritySummary{Clean: true}},
		{Language: "go", Sample: "b.go", Mode: "go_full", MedianNS: 0, Error: "boom", Parity: paritySummary{Clean: true}},
	}
	scores := scoreRows(rows)
	if len(scores) != 1 {
		t.Fatalf("scores length = %d, want 1", len(scores))
	}
	s := scores[0]
	if !almostEqual(s.fullRatio, 10.0) {
		t.Fatalf("fullRatio = %v, want 10 (paired only)", s.fullRatio)
	}
	// Reverse the failing arm.
	rows2 := []reportRow{
		{Language: "go", Sample: "a.go", Mode: "cgo_full", MedianNS: 10, Parity: paritySummary{Clean: true}},
		{Language: "go", Sample: "a.go", Mode: "go_full", MedianNS: 100, Parity: paritySummary{Clean: true}},
		{Language: "go", Sample: "b.go", Mode: "cgo_full", MedianNS: 0, Error: "boom", Parity: paritySummary{Clean: true}},
		{Language: "go", Sample: "b.go", Mode: "go_full", MedianNS: 990, Parity: paritySummary{Clean: true}},
	}
	s2 := scoreRows(rows2)[0]
	if !almostEqual(s2.fullRatio, 10.0) {
		t.Fatalf("reversed fullRatio = %v, want 10", s2.fullRatio)
	}
	// Parity failures repeated across modes count once per sample.
	rows4 := []reportRow{
		{Language: "go", Sample: "a.go", Mode: "cgo_full", MedianNS: 10, Parity: paritySummary{Clean: true, Error: "x"}},
		{Language: "go", Sample: "a.go", Mode: "go_full", MedianNS: 10, Parity: paritySummary{Clean: true, Error: "x"}},
		{Language: "go", Sample: "a.go", Mode: "go_parse_query", MedianNS: 10, Parity: paritySummary{Clean: true, Error: "x"}},
	}
	s4 := scoreRows(rows4)[0]
	if s4.parityFailures != 1 {
		t.Fatalf("parityFailures = %d, want 1 once per sample", s4.parityFailures)
	}
	if s.fullMatchedPairs != 1 || s.fullMissingPairs != 1 {
		t.Fatalf("matched/missing = %d/%d, want 1/1", s.fullMatchedPairs, s.fullMissingPairs)
	}
	// Mismatched source hashes for one sample path never pair.
	rowsHash := []reportRow{
		{Language: "go", Corpus: "go_real", RunID: "r1", SourceSHA256: "sha-1", Sample: "a.go", Mode: "cgo_full", MedianNS: 10, Parity: paritySummary{Clean: true}},
		{Language: "go", Corpus: "go_real", RunID: "r1", SourceSHA256: "sha-2", Sample: "a.go", Mode: "go_full", MedianNS: 100, Parity: paritySummary{Clean: true}},
	}
	sh := scoreRows(rowsHash)[0]
	if sh.fullRatio != 0 || sh.fullMatchedPairs != 0 {
		t.Fatalf("mismatched-hash fullRatio=%v matched=%d, want 0/0 unavailable", sh.fullRatio, sh.fullMatchedPairs)
	}
	// Same hash and run pair normally even when other rows omit the fields.
	rowsSame := []reportRow{
		{Language: "go", Corpus: "go_real", RunID: "r1", SourceSHA256: "sha-1", Sample: "a.go", Mode: "cgo_full", MedianNS: 10, Parity: paritySummary{Clean: true}},
		{Language: "go", Corpus: "go_real", RunID: "r1", SourceSHA256: "sha-1", Sample: "a.go", Mode: "go_full", MedianNS: 100, Parity: paritySummary{Clean: true}},
	}
	ss := scoreRows(rowsSame)[0]
	if !almostEqual(ss.fullRatio, 10.0) || ss.fullMatchedPairs != 1 {
		t.Fatalf("same-hash fullRatio=%v matched=%d, want 10/1", ss.fullRatio, ss.fullMatchedPairs)
	}
}

func TestGapClassificationRequiresDistinctModes(t *testing.T) {
	// Historical unverified go_no_tree rows must not drive a parser-core or
	// materialization classification; only the paired full ratio counts.
	rows := []reportRow{
		{Language: "go", Sample: "a.go", Mode: "cgo_full", MedianNS: 10, Parity: paritySummary{Clean: true}},
		{Language: "go", Sample: "a.go", Mode: "go_no_tree", MedianNS: 30, Parity: paritySummary{Clean: true}},
		{Language: "go", Sample: "a.go", Mode: "go_full", MedianNS: 100, Parity: paritySummary{Clean: true}},
	}
	s := scoreRows(rows)[0]
	if s.bucket == "parser_core_gap" || s.bucket == "parser_core_plus_result_gap" || s.bucket == "result_or_materialization_gap" {
		t.Fatalf("bucket = %q, must not infer no-tree gap from historical rows", s.bucket)
	}
	if s.noTreeRatio != 0 || s.fullOverNoTree != 0 {
		t.Fatalf("noTreeRatio=%v fullOverNoTree=%v, want 0 unavailable", s.noTreeRatio, s.fullOverNoTree)
	}
	// Only valid full rows: classification comes from fullRatio alone.
	rows2 := []reportRow{
		{Language: "go", Sample: "a.go", Mode: "cgo_full", MedianNS: 10, Parity: paritySummary{Clean: true}},
		{Language: "go", Sample: "a.go", Mode: "go_full", MedianNS: 100, Parity: paritySummary{Clean: true}},
	}
	s2 := scoreRows(rows2)[0]
	if s2.bucket != "mixed_gap" {
		t.Fatalf("bucket = %q, want mixed_gap from full ratio alone", s2.bucket)
	}
}

func TestHotMetricFallbackUnits(t *testing.T) {
	capture := func(metric string, rows []hotGLRState) string {
		old := os.Stdout
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout = w
		printHotTable("hot", rows, metric)
		_ = w.Close()
		os.Stdout = old
		out, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	out := capture("action_ns", []hotGLRState{{State: 1, ActionNS: 0, StackInTotal: 5000}})
	if !strings.Contains(out, "5000 stack inputs") {
		t.Fatalf("action_ns fallback output missing '5000 stack inputs':\n%s", out)
	}
	if strings.Contains(out, "5.00us") {
		t.Fatalf("action_ns fallback count formatted as time:\n%s", out)
	}
	out = capture("reduce_chain_ns", []hotGLRState{{State: 1, ReduceChainNS: 0, ReduceChainSteps: 5000}})
	if !strings.Contains(out, "5000 reduce steps") {
		t.Fatalf("reduce_chain_ns fallback output missing '5000 reduce steps':\n%s", out)
	}
	if strings.Contains(out, "5.00us") {
		t.Fatalf("reduce_chain_ns fallback count formatted as time:\n%s", out)
	}
	out = capture("action_ns", []hotGLRState{{State: 2, ActionNS: 1500, StackInTotal: 9}})
	if !strings.Contains(out, "1.50us") {
		t.Fatalf("positive action_ns output missing 1.50us:\n%s", out)
	}
	out = capture("action_ns", []hotGLRState{{State: 3}})
	if !strings.Contains(out, "n/a") {
		t.Fatalf("absent action_ns output missing n/a:\n%s", out)
	}
	// Direct helper checks: score and unit travel together.
	if score, text := hotMetricScoreAndText(hotGLRState{StackInTotal: 5000}, "action_ns"); score != 5000 || text != "5000 stack inputs" {
		t.Fatalf("hotMetricScoreAndText action fallback = %d/%q, want 5000/stack inputs", score, text)
	}
	if score, text := hotMetricScoreAndText(hotGLRState{ReduceChainSteps: 5000}, "reduce_chain_ns"); score != 5000 || text != "5000 reduce steps" {
		t.Fatalf("hotMetricScoreAndText reduce fallback = %d/%q, want 5000/reduce steps", score, text)
	}
	if _, text := hotMetricScoreAndText(hotGLRState{ActionNS: 1500}, "action_ns"); text != "1.50us" {
		t.Fatalf("hotMetricScoreAndText action timing = %q, want 1.50us", text)
	}
	if _, text := hotMetricScoreAndText(hotGLRState{ReduceChainNS: 2000}, "reduce_chain_ns"); text != "2.00us" {
		t.Fatalf("hotMetricScoreAndText reduce timing = %q, want 2.00us", text)
	}
	if score, text := hotMetricScoreAndText(hotGLRState{}, "action_ns"); score != 0 || text != "n/a" {
		t.Fatalf("hotMetricScoreAndText absent = %d/%q, want 0/n/a", score, text)
	}
}
