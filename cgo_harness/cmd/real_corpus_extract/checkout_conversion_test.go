package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExtractLanguageAcceptsGitCheckoutConversion(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_ATTR_NOSYSTEM", "1")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	root := t.TempDir()
	repo := filepath.Join(root, "comment")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	extractProvenanceGit(t, repo, "init")
	extractProvenanceGit(t, repo, "config", "user.email", "test@example.invalid")
	extractProvenanceGit(t, repo, "config", "user.name", "Test")
	extractProvenanceGit(t, repo, "config", "core.autocrlf", "false")
	extractProvenanceGit(t, repo, "config", "core.safecrlf", "false")
	if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.c text eol=crlf\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "tracked.c"), []byte("/* tracked comment text */\nint tracked;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	extractProvenanceGit(t, repo, "add", ".gitattributes", "tracked.c")
	extractProvenanceGit(t, repo, "commit", "-m", "tracked")
	if err := os.Remove(filepath.Join(repo, "tracked.c")); err != nil {
		t.Fatal(err)
	}
	extractProvenanceGit(t, repo, "checkout", "--", "tracked.c")
	data, err := os.ReadFile(filepath.Join(repo, "tracked.c"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "/* tracked comment text */\r\nint tracked;\r\n"; string(data) != want {
		t.Fatalf("setup: worktree tracked.c = %q, want %q", data, want)
	}
	summary, err := extractLanguage(root, "comment")
	if err != nil {
		t.Fatalf("extractLanguage converted: %v", err)
	}
	if summary.ExtractedFiles == 0 {
		t.Fatalf("expected snippets from converted source: %+v", summary)
	}
	extractProvenanceGit(t, repo, "update-index", "--skip-worktree", "tracked.c")
	if err := os.WriteFile(filepath.Join(repo, "tracked.c"), []byte("/* tampered comment text */\r\nint tracked;\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := extractLanguage(root, "comment"); err == nil {
		t.Fatal("extractLanguage accepted tampered skip-worktree source")
	}
}
