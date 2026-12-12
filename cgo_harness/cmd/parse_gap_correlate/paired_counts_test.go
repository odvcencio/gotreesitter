package main

import (
	"io"
	"os"
	"strings"
	"testing"
)

func TestRenderIncludesPairedSampleCounts(t *testing.T) {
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
	if scores[0].fullMatchedPairs != 1 || scores[0].fullMissingPairs != 1 {
		t.Fatalf("matched/missing = %d/%d, want 1/1", scores[0].fullMatchedPairs, scores[0].fullMissingPairs)
	}

	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	render(scores)
	_ = w.Close()
	os.Stdout = old
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	if !strings.Contains(text, "matched=1") {
		t.Fatalf("render output missing matched=1:\n%s", text)
	}
	if !strings.Contains(text, "missing=1") {
		t.Fatalf("render output missing missing=1:\n%s", text)
	}
}
