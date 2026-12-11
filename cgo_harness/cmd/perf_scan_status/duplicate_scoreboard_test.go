package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSummarizeScoreboardsDuplicateLanguageAcrossScoreboards(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "first.json")
	second := filepath.Join(dir, "second.json")
	for _, path := range []string{first, second} {
		writeJSON(t, path, map[string]any{
			"schema": scoreboardSchemaV1,
			"languages": []any{
				map[string]any{
					"language": "go", "status": "ok", "files_selected": 1, "files_measured": 1,
					"bytes_measured": 1234, "verdict": "<=2x",
					"axes": map[string]any{},
				},
			},
		})
	}

	_, _, _, _, _, err := summarizeScoreboards([]string{first, second}, nil, nil)
	if err == nil {
		t.Fatalf("summarizeScoreboards with go in both scoreboards returned no error")
	}
	for _, want := range []string{first, second, "go"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want it to contain %q", err, want)
		}
	}
}
