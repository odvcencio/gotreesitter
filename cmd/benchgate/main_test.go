package main

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

type thresholdArg = struct {
	name  string
	value float64
}

func TestValidateThresholdsRejectsInvalid(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		values []thresholdArg
	}{
		{
			name:   "NaN",
			values: []thresholdArg{{name: "max-ns-regression", value: math.NaN()}},
		},
		{
			name:   "positive infinity",
			values: []thresholdArg{{name: "max-bytes-regression", value: math.Inf(1)}},
		},
		{
			name:   "negative infinity",
			values: []thresholdArg{{name: "max-allocs-regression", value: math.Inf(-1)}},
		},
		{
			name:   "negative ratio",
			values: []thresholdArg{{name: "max-rss-regression", value: -0.01}},
		},
		{
			name:   "negative definitive win",
			values: []thresholdArg{{name: "definitive-win-ns", value: -1}},
		},
		{
			name: "one invalid among valid",
			values: []thresholdArg{
				{name: "max-ns-regression", value: 0.08},
				{name: "definitive-win-bytes-regression", value: math.NaN()},
				{name: "definitive-win-allocs-regression", value: 0},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := validateThresholds(tc.values...); err == nil {
				t.Fatalf("validateThresholds(%v) = nil, want error", tc.values)
			}
		})
	}
}

func TestValidateThresholdsAcceptsValid(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		values []thresholdArg
	}{
		{name: "no thresholds"},
		{
			name: "zero values",
			values: []thresholdArg{
				{name: "max-ns-regression", value: 0},
				{name: "definitive-win-bytes-regression", value: 0},
			},
		},
		{
			name: "all thresholds valid",
			values: []thresholdArg{
				{name: "max-ns-regression", value: 0.08},
				{name: "max-bytes-regression", value: 0.05},
				{name: "max-allocs-regression", value: 0.05},
				{name: "max-rss-regression", value: 0.10},
				{name: "definitive-win-ns", value: 0.03},
				{name: "definitive-win-bytes-regression", value: 0},
				{name: "definitive-win-allocs-regression", value: 0},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := validateThresholds(tc.values...); err != nil {
				t.Fatalf("validateThresholds(%v) = %v, want nil", tc.values, err)
			}
		})
	}
}

func TestParseBenchFileAggregateZeroBytesAllocs(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "bench.txt")
	content := "goos: linux\n" +
		"BenchmarkZero-8\t10000\t100 ns/op\t0 B/op\t0 allocs/op\n" +
		"BenchmarkZero-8\t10000\t110 ns/op\t0 B/op\t0 allocs/op\n" +
		"BenchmarkZero-8\t10000\t120 ns/op\t512 B/op\t2 allocs/op\n" +
		"BenchmarkPartial-8\t10000\t100 ns/op\t0 B/op\t0 allocs/op\n" +
		"BenchmarkPartial-8\t10000\t100 ns/op\t100 B/op\t4 allocs/op\n" +
		"BenchmarkPartial-8\t10000\t100 ns/op\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write bench file: %v", err)
	}

	raw, err := parseBenchFile(path)
	if err != nil {
		t.Fatalf("parseBenchFile: %v", err)
	}

	zeroSamples := raw["BenchmarkZero"]
	if len(zeroSamples) != 3 {
		t.Fatalf("BenchmarkZero samples = %d, want 3 (raw=%v)", len(zeroSamples), raw)
	}
	for i, s := range zeroSamples[:2] {
		if !s.HasNs || !s.HasBytes || !s.HasAllocs {
			t.Errorf("sample %d Has flags = (%v, %v, %v), want all true", i, s.HasNs, s.HasBytes, s.HasAllocs)
		}
		if s.BytesPerOp != 0 || s.AllocsPerOp != 0 {
			t.Errorf("sample %d = %v B/op, %v allocs/op, want 0, 0", i, s.BytesPerOp, s.AllocsPerOp)
		}
	}

	stats := aggregate(raw)

	zero, ok := stats["BenchmarkZero"]
	if !ok {
		t.Fatalf("aggregate missing BenchmarkZero (stats=%v)", stats)
	}
	if zero.Samples != 3 {
		t.Errorf("BenchmarkZero Samples = %d, want 3", zero.Samples)
	}
	if zero.MedianNs != 110 {
		t.Errorf("BenchmarkZero MedianNs = %v, want 110", zero.MedianNs)
	}
	// Medians of [0, 0, 512] and [0, 0, 2]. Without Has* tracking the
	// parsed zeros would be dropped and these medians would be 512 and 2.
	if zero.MedianBytes != 0 {
		t.Errorf("BenchmarkZero MedianBytes = %v, want 0", zero.MedianBytes)
	}
	if zero.MedianAllocs != 0 {
		t.Errorf("BenchmarkZero MedianAllocs = %v, want 0", zero.MedianAllocs)
	}

	// A sample missing B/op entirely must not contribute a phantom 0:
	// BytesPerOp values are [0, 100], so the median is 50, and
	// AllocsPerOp values are [0, 4], so the median is 2.
	partial, ok := stats["BenchmarkPartial"]
	if !ok {
		t.Fatalf("aggregate missing BenchmarkPartial (stats=%v)", stats)
	}
	if partial.MedianBytes != 50 {
		t.Errorf("BenchmarkPartial MedianBytes = %v, want 50", partial.MedianBytes)
	}
	if partial.MedianAllocs != 2 {
		t.Errorf("BenchmarkPartial MedianAllocs = %v, want 2", partial.MedianAllocs)
	}
}

func TestEvaluateMetricZeroZeroPass(t *testing.T) {
	t.Parallel()

	for _, metric := range []string{"ns/op", "B/op", "allocs/op", "max_rss_kb"} {
		ev := evaluateMetric("BenchmarkFoo", metric, 0, 0, 0.05)
		if ev.Failed || ev.Missing {
			t.Errorf("%s 0->0: Failed=%v Missing=%v, want pass (false, false)", metric, ev.Failed, ev.Missing)
		}
	}
}

func TestEvaluateMetricZeroToPositiveRegressionFlagged(t *testing.T) {
	t.Parallel()

	cases := []struct {
		metric string
		head   float64
	}{
		{metric: "ns/op", head: 10},
		{metric: "B/op", head: 512},
		{metric: "allocs/op", head: 1},
		{metric: "max_rss_kb", head: 1024},
	}

	for _, tc := range cases {
		ev := evaluateMetric("BenchmarkFoo", tc.metric, 0, tc.head, 0.05)
		if !ev.Failed {
			t.Errorf("%s 0->%v: Failed=false, want regression flagged (ev=%+v)", tc.metric, tc.head, ev)
		}
	}
}

func TestEvaluatePresentMetricZeroWinAndMissing(t *testing.T) {
	t.Parallel()

	win := evaluatePresentMetric("BenchmarkFoo", "B/op", 512, 0, true, true, 0.05)
	if win.Failed || win.Missing || win.Delta != -1.0 {
		t.Errorf("B/op 512->0: got %+v, want pass with Delta=-1.0", win)
	}

	missing := evaluatePresentMetric("BenchmarkFoo", "B/op", 0, 0, false, false, 0.05)
	if !missing.Failed || !missing.Missing {
		t.Errorf("absent B/op: got %+v, want Missing=true Failed=true", missing)
	}
}
