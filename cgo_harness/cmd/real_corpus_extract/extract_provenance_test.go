package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func extractProvenanceGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func extractProvenanceRepo(t *testing.T, withUntracked bool) string {
	t.Helper()
	root := t.TempDir()
	repo := filepath.Join(root, "comment")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	extractProvenanceGit(t, repo, "init")
	extractProvenanceGit(t, repo, "config", "user.email", "test@example.invalid")
	extractProvenanceGit(t, repo, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "tracked.c"), []byte("/* tracked comment text */\nint tracked;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	extractProvenanceGit(t, repo, "add", "tracked.c")
	extractProvenanceGit(t, repo, "commit", "-m", "tracked")
	if withUntracked {
		if err := os.WriteFile(filepath.Join(repo, "untracked.c"), []byte("/* untracked comment text */\nint untracked;\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// Extraction is bound to committed inputs: a worktree containing an
// untracked source must not produce an extraction manifest.
func TestExtractLanguageRejectsUntrackedSource(t *testing.T) {
	t.Run("committed only succeeds", func(t *testing.T) {
		root := extractProvenanceRepo(t, false)
		summary, err := extractLanguage(root, "comment")
		if err != nil {
			t.Fatalf("extractLanguage committed-only: %v", err)
		}
		if summary.ExtractedFiles == 0 {
			t.Fatalf("expected snippets from committed source: %+v", summary)
		}
	})

	t.Run("untracked source rejected", func(t *testing.T) {
		root := extractProvenanceRepo(t, true)
		if _, err := extractLanguage(root, "comment"); err == nil {
			t.Fatal("extractLanguage accepted untracked source")
		}
		repo := filepath.Join(root, "comment")
		if _, err := os.Stat(filepath.Join(repo, ".gts-extracted", "comment", "manifest.json")); !os.IsNotExist(err) {
			t.Fatalf("extraction published a manifest despite untracked source: stat err=%v", err)
		}
	})
}
