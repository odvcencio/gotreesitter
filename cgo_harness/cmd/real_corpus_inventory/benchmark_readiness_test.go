package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInventoryExcludesAbortedBenchmarks(t *testing.T) {
	dir := t.TempDir()
	grammarDir := filepath.Join(dir, "grammar_blobs")
	if err := os.MkdirAll(grammarDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"go.bin", "python.bin"} {
		if err := os.WriteFile(filepath.Join(grammarDir, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	benchPath := filepath.Join(dir, "bench.json")
	reportJSON := `{
  "generated_at": "2026-06-01T00:00:00Z",
  "inputs": [
    "/runs/20260601T000000Z-real-corpus-bench-go/container.log",
    "/runs/20260601T000000Z-real-corpus-bench-go/metadata.txt",
    "/runs/20260601T000000Z-real-corpus-bench-python/container.log",
    "/runs/20260601T000000Z-real-corpus-bench-python/metadata.txt"
  ],
  "samples": 12,
  "runs": [
    {
      "source_dir": "/runs/20260601T000000Z-real-corpus-bench-go",
      "language": "go",
      "max_rss_kb": 123456,
      "oom_killed": true,
      "exit_code": 137
    },
    {
      "source_dir": "/runs/20260601T000000Z-real-corpus-bench-python",
      "language": "python",
      "max_rss_kb": 123456,
      "oom_killed": false,
      "exit_code": 0
    }
  ],
  "failures": [
    {
      "language": "go",
      "kind": "benchmark-run-aborted",
      "detail": "benchmark container exited with code 137 (oom_killed=true)",
      "source": "/runs/20260601T000000Z-real-corpus-bench-go/metadata.txt"
    }
  ],
  "benchmarks": [
    {
      "suite": "Full",
      "language": "go",
      "backend": "gotreesitter",
      "iterations": {"samples": 1, "median": 1, "mean": 1, "min": 1, "max": 1},
      "metrics": {"ns/op": {"samples": 1, "median": 50, "mean": 50, "min": 50, "max": 50}}
    }
  ],
  "languages": [
    {
      "language": "go",
      "readiness": "benchmark-run-aborted",
      "expectation": "The benchmark run ended before the full measurement set completed; treat any partial metrics as diagnostic only.",
      "failure": "benchmark container exited with code 137 (oom_killed=true)",
      "failure_source": "/runs/20260601T000000Z-real-corpus-bench-go/metadata.txt",
      "full_ratio": 0.5,
      "edit_ratio": 0.5,
      "noedit_ratio": 0.5,
      "worst_ratio": 0.5,
      "full_go_ns": 50,
      "full_c_ns": 100,
      "edit_go_ns": 50,
      "edit_c_ns": 100,
      "noedit_go_ns": 50,
      "noedit_c_ns": 100
    },
    {
      "language": "python",
      "readiness": "meets-current-targets",
      "expectation": "Full parse is at or faster than C and both incremental lanes are at or faster than C on this real-corpus run.",
      "full_ratio": 0.5,
      "edit_ratio": 0.5,
      "noedit_ratio": 0.5,
      "worst_ratio": 0.5,
      "full_go_ns": 50,
      "full_c_ns": 100,
      "edit_go_ns": 50,
      "edit_c_ns": 100,
      "noedit_go_ns": 50,
      "noedit_c_ns": 100
    }
  ]
}
`
	if err := os.WriteFile(benchPath, []byte(reportJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	inv, err := buildInventory(grammarDir, "", nil, benchPath)
	if err != nil {
		t.Fatalf("buildInventory: %v", err)
	}
	if got := inv.Summary.MeetsCurrentTargets; got != 1 {
		t.Fatalf("meets-current-targets count=%d, want 1 (only the completed python run)", got)
	}
	if got := inv.Summary.ReadinessCounts["meets-current-targets"]; got != 1 {
		t.Fatalf("readiness_counts[meets-current-targets]=%d, want 1", got)
	}
	if got := inv.Summary.ReadinessCounts["benchmark-run-aborted"]; got != 1 {
		t.Fatalf("readiness_counts[benchmark-run-aborted]=%d, want 1", got)
	}

	statuses := map[string]languageStatus{}
	for _, status := range inv.Languages {
		statuses[status.Language] = status
	}
	if got := statuses["go"].Benchmark.Readiness; got != "benchmark-run-aborted" {
		t.Fatalf("go readiness=%q, want benchmark-run-aborted", got)
	}
	if got := statuses["python"].Benchmark.Readiness; got != "meets-current-targets" {
		t.Fatalf("python readiness=%q, want meets-current-targets", got)
	}
}
