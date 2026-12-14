package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/odvcencio/gotreesitter/cgo_harness/internal/realcorpus"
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

func TestExtractLanguageCRLFJsdocThresholdUsesCommittedBlob(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_ATTR_NOSYSTEM", "1")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	root := t.TempDir()
	repo := filepath.Join(root, "jsdoc")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	extractProvenanceGit(t, repo, "init")
	extractProvenanceGit(t, repo, "config", "user.email", "test@example.invalid")
	extractProvenanceGit(t, repo, "config", "user.name", "Test")
	extractProvenanceGit(t, repo, "config", "core.autocrlf", "false")
	extractProvenanceGit(t, repo, "config", "core.safecrlf", "false")
	if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.js text eol=crlf\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// First comment: trimmed length 11 in the blob, 12 in the CRLF
	// worktree. Second: 16 in both.
	if err := os.WriteFile(filepath.Join(repo, "tracked.js"), []byte("/**\nabcde*/\n/**\nabcdefghij*/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	extractProvenanceGit(t, repo, "add", ".gitattributes", "tracked.js")
	extractProvenanceGit(t, repo, "commit", "-m", "tracked")
	if err := os.Remove(filepath.Join(repo, "tracked.js")); err != nil {
		t.Fatal(err)
	}
	extractProvenanceGit(t, repo, "checkout", "--", "tracked.js")
	data, err := os.ReadFile(filepath.Join(repo, "tracked.js"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "/**\r\nabcde*/\r\n/**\r\nabcdefghij*/\r\n"; string(data) != want {
		t.Fatalf("setup: worktree tracked.js = %q, want %q", data, want)
	}
	commit := extractProvenanceGit(t, repo, "rev-parse", "HEAD")

	summary, err := extractLanguage(root, "jsdoc")
	if err != nil {
		t.Fatalf("extractLanguage: %v", err)
	}
	if summary.ExtractedFiles != 1 {
		t.Fatalf("ExtractedFiles = %d, want 1 (only the comment over threshold in the committed blob): %+v", summary.ExtractedFiles, summary)
	}
	count, _, invalid := realcorpus.ValidateExtractedWitnesses(repo, "jsdoc", commit, commit, nil)
	if count != 1 || invalid {
		t.Fatalf("ValidateExtractedWitnesses count=%d invalid=%v, want 1/false", count, invalid)
	}
}
