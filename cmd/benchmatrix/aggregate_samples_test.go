package main

import "testing"

func TestAggregateBenchSamplesZeroValuesCountedPerMetric_Scenario(t *testing.T) {
	got := aggregateBenchSamples(map[string][]benchSample{
		"BenchmarkX": {
			{NsPerOp: 10, BytesPerOp: 100, AllocsPerOp: 2, MBPerSec: 5},
			{NsPerOp: 20, BytesPerOp: 0, AllocsPerOp: 0, MBPerSec: 5},
			{NsPerOp: 30, BytesPerOp: 200, AllocsPerOp: 4, MBPerSec: 5},
		},
	})["BenchmarkX"]
	if got.Samples != 3 {
		t.Errorf("Samples = %d, want 3 runs", got.Samples)
	}
	if got.AllocsPerOpSamples != 2 {
		t.Errorf("AllocsPerOpSamples = %d, want 2 (one run had allocs/op 0)", got.AllocsPerOpSamples)
	}
	if got.MeanAllocsPerOp != 3 {
		t.Errorf("MeanAllocsPerOp = %v, want mean of 2 and 4 = 3", got.MeanAllocsPerOp)
	}
	if got.BytesPerOpSamples != 2 || got.MeanBytesPerOp != 150 {
		t.Errorf("bytes: samples=%d mean=%v, want 2 and 150", got.BytesPerOpSamples, got.MeanBytesPerOp)
	}
	if got.NsPerOpSamples != 3 || got.MeanNsPerOp != 20 {
		t.Errorf("ns: samples=%d mean=%v, want 3 and 20", got.NsPerOpSamples, got.MeanNsPerOp)
	}
}
