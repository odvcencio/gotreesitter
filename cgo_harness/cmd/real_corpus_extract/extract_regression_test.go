package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGitOutput_NotARepoReturnsError(t *testing.T) {
	repo := t.TempDir()
	got, err := gitOutput(repo, "rev-parse", "HEAD")
	if err == nil {
		t.Fatalf("gitOutput(%s, rev-parse HEAD) = %q, nil error; want error for a non-repository directory", repo, got)
	}
	if got != "" {
		t.Fatalf("gitOutput on error = %q, want empty string", got)
	}
}

func TestExtractLanguage_FailedRunLeavesExistingOutputUnchanged(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "comment")
	outDir := filepath.Join(repo, ".gts-extracted", "comment")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	keepPath := filepath.Join(outDir, "keep.txt")
	if err := os.WriteFile(keepPath, []byte("keep me\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// The repo has no source files, so extraction fails part-way with
	// "no snippets extracted" after the recipe runs.
	if _, err := extractLanguage(root, "comment"); err == nil {
		t.Fatalf("extractLanguage on empty repo returned no error")
	}

	data, err := os.ReadFile(keepPath)
	if err != nil {
		t.Fatalf("existing output was removed by failed run: %v", err)
	}
	if string(data) != "keep me\n" {
		t.Fatalf("existing output changed: got %q, want %q", data, "keep me\n")
	}
	leftovers, err := filepath.Glob(filepath.Join(filepath.Dir(outDir), ".extract-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("temporary extraction directories left behind: %v", leftovers)
	}
}
