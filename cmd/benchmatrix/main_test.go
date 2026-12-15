package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestParseBenchOutputKeepsFamilySubBenchmarkNames(t *testing.T) {
	out := []byte(`BenchmarkFamilyParseFullDFA/systems/go-8          1000  12345 ns/op  123.4 MB/s  64 B/op  2 allocs/op
BenchmarkFamilyParseFullDFA/web/typescript-8       1000  23456 ns/op   98.7 MB/s  96 B/op  3 allocs/op
`)
	got, err := parseBenchOutput(out)
	if err != nil {
		t.Fatalf("parseBenchOutput failed: %v", err)
	}
	for _, name := range []string{
		"BenchmarkFamilyParseFullDFA/systems/go",
		"BenchmarkFamilyParseFullDFA/web/typescript",
	} {
		if len(got[name]) != 1 {
			t.Fatalf("expected one sample for %s, got %#v", name, got[name])
		}
	}
	if got["BenchmarkFamilyParseFullDFA/systems/go"][0].MBPerSec != 123.4 {
		t.Fatalf("unexpected MB/s for systems/go: %#v", got["BenchmarkFamilyParseFullDFA/systems/go"][0])
	}
}

func TestParseBenchOutputZeroValuesCountedInAggregation(t *testing.T) {
	out := []byte("BenchmarkZero-8 100 10 ns/op 0 B/op 0 allocs/op 0 MB/s\n" +
		"BenchmarkZero-8 100 20 ns/op 100 B/op 2 allocs/op 10 MB/s\n")
	parsed, err := parseBenchOutput(out)
	if err != nil {
		t.Fatalf("parseBenchOutput failed: %v", err)
	}
	samples := parsed["BenchmarkZero"]
	if len(samples) != 2 {
		t.Fatalf("expected 2 samples, got %#v", samples)
	}
	if !samples[0].HasBytes || !samples[0].HasAllocs || !samples[0].HasNs || !samples[0].HasMBPerSec {
		t.Fatalf("parsed zero values must set Has* flags, got %#v", samples[0])
	}
	got := aggregateBenchSamples(parsed)["BenchmarkZero"]
	if got.Samples != 2 {
		t.Errorf("Samples = %d, want 2", got.Samples)
	}
	if got.BytesPerOpSamples != 2 || got.MeanBytesPerOp != 50 {
		t.Errorf("bytes: samples=%d mean=%v, want 2 and 50", got.BytesPerOpSamples, got.MeanBytesPerOp)
	}
	if got.AllocsPerOpSamples != 2 || got.MeanAllocsPerOp != 1 {
		t.Errorf("allocs: samples=%d mean=%v, want 2 and 1", got.AllocsPerOpSamples, got.MeanAllocsPerOp)
	}
	if got.NsPerOpSamples != 2 || got.MeanNsPerOp != 15 {
		t.Errorf("ns: samples=%d mean=%v, want 2 and 15", got.NsPerOpSamples, got.MeanNsPerOp)
	}
	if got.MBPerSecSamples != 2 || got.MeanMBPerSec != 5 {
		t.Errorf("MB/s: samples=%d mean=%v, want 2 and 5", got.MBPerSecSamples, got.MeanMBPerSec)
	}
}

func TestWriteJSONWritesAtomically(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "matrix.json")
	value := map[string]any{"name": "bench", "count": 2}
	if err := writeJSON(path, value); err != nil {
		t.Fatalf("writeJSON failed: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat written file: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o644 {
		t.Errorf("perm = %o, want 0644", perm)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read written file: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("written file is not valid JSON: %v", err)
	}
	if got["name"] != "bench" || got["count"] != float64(2) {
		t.Errorf("unexpected JSON content: %v", got)
	}
	// Overwrite via the atomic path and ensure no temp files remain.
	if err := writeJSON(path, map[string]any{"name": "bench2"}); err != nil {
		t.Fatalf("second writeJSON failed: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	for _, entry := range entries {
		if entry.Name() != "matrix.json" {
			t.Errorf("unexpected leftover file %q", entry.Name())
		}
	}
}

func TestWriteJSONErrorLeavesExistingFileAndNoTemp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "matrix.json")
	if err := os.WriteFile(path, []byte("original\n"), 0o644); err != nil {
		t.Fatalf("seed file: %v", err)
	}
	if err := writeJSON(path, make(chan int)); err == nil {
		t.Fatal("writeJSON with unencodable value succeeded, want error")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read file after failed write: %v", err)
	}
	if string(data) != "original\n" {
		t.Errorf("existing file changed after failed write: %q", data)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	for _, entry := range entries {
		if entry.Name() != "matrix.json" {
			t.Errorf("unexpected leftover temp file %q", entry.Name())
		}
	}
	if err := writeJSON(filepath.Join(dir, "missing", "matrix.json"), map[string]int{"a": 1}); err == nil {
		t.Fatal("writeJSON into missing directory succeeded, want error")
	}
}
