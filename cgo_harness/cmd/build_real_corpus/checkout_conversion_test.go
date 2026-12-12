package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMaterializedCorpusAcceptsGitCheckoutConversion(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_ATTR_NOSYSTEM", "1")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	repo := t.TempDir()
	initGitRepo(t, repo, "https://example.invalid/crlf-corpus.git")
	gitRun(t, repo, "config", "core.autocrlf", "false")
	gitRun(t, repo, "config", "core.safecrlf", "false")
	mustWriteText(t, filepath.Join(repo, ".gitattributes"), "*.txt text eol=crlf\n")
	mustWriteText(t, filepath.Join(repo, "file.txt"), "one\ntwo\n")
	commit := commitTestRepo(t, repo, "crlf")
	if err := os.Remove(filepath.Join(repo, "file.txt")); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "checkout", "--", "file.txt")
	data, err := os.ReadFile(filepath.Join(repo, "file.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "one\r\ntwo\r\n"; string(data) != want {
		t.Fatalf("setup: worktree file.txt = %q, want %q", data, want)
	}
	cf := corpusFile{AbsPath: filepath.Join(repo, "file.txt"), RelPath: "file.txt", Size: 10, SourceRoot: repo}
	entry := lockEntry{RepoURL: "https://example.invalid/crlf-corpus.git", Commit: commit}
	got, err := readSelectedCorpusContent(cf, repo, entry, defaultMaxBytes)
	if err != nil {
		t.Fatalf("readSelectedCorpusContent converted: %v", err)
	}
	if want := "one\ntwo\n"; string(got) != want {
		t.Fatalf("published bytes = %q, want pinned blob %q", got, want)
	}
	mustWriteText(t, filepath.Join(repo, "file.txt"), "one\r\nTWO\r\n")
	if _, err := readSelectedCorpusContent(cf, repo, entry, defaultMaxBytes); err == nil {
		t.Fatal("readSelectedCorpusContent accepted bytes matching neither blob nor checkout output")
	}
}
