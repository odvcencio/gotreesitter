package main

import (
	"errors"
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

func TestPublishDir_FailedRenameKeepsPreviousOutput(t *testing.T) {
	parent := t.TempDir()
	outDir := filepath.Join(parent, "comment")
	staged := filepath.Join(parent, ".extract-staged")
	for _, dir := range []string{outDir, staged} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	keepPath := filepath.Join(outDir, "keep.txt")
	if err := os.WriteFile(keepPath, []byte("keep me\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	injected := errors.New("injected rename failure")
	orig := renameDir
	t.Cleanup(func() { renameDir = orig })
	renameDir = func(from, to string) error {
		if from == staged && to == outDir {
			return injected
		}
		return orig(from, to)
	}

	if err := publishDir(staged, outDir); !errors.Is(err, injected) {
		t.Fatalf("publishDir error = %v, want %v", err, injected)
	}
	data, err := os.ReadFile(keepPath)
	if err != nil {
		t.Fatalf("previous output lost after failed publish: %v", err)
	}
	if string(data) != "keep me\n" {
		t.Fatalf("previous output changed: got %q, want %q", data, "keep me\n")
	}
	backups, err := filepath.Glob(outDir + ".prev-*")
	if err != nil {
		t.Fatal(err)
	}
	if len(backups) != 0 {
		t.Fatalf("backup directories left behind: %v", backups)
	}
}
