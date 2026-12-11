package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWriteLockFile_Scenario(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "languages.lock")
	if err := os.WriteFile(path, []byte("old\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	lf := &lockFile{lines: []lockLine{
		{raw: "# header"},
		{isEntry: true, entry: lockEntry{Name: "go", RepoURL: "https://example.com/go", Commit: "aaaaaaaa", Subdir: "src", Extensions: []string{".go"}}},
	}}
	if err := writeLockFile(path, lf); err != nil {
		t.Fatalf("writeLockFile: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := "# header\ngo https://example.com/go aaaaaaaa src .go"; string(data) != want {
		t.Fatalf("content = %q, want %q", data, want)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %v, want preserved 0640", info.Mode().Perm())
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".lock-") {
			t.Fatalf("temporary file %q left behind", e.Name())
		}
	}
}

func TestWriteLockFileTempFailureLeavesOldFile_Scenario(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("read-only directories are writable by root")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "languages.lock")
	if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	lf := &lockFile{lines: []lockLine{{raw: "new"}}}
	if err := writeLockFile(path, lf); err == nil {
		t.Fatal("writeLockFile into a read-only directory succeeded, want error")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "old\n" {
		t.Fatalf("content = %q, want unchanged %q", data, "old\n")
	}
}

func TestGitCombinedOutputTimeout_Scenario(t *testing.T) {
	old := gitNetworkTimeout
	gitNetworkTimeout = time.Millisecond
	defer func() { gitNetworkTimeout = old }()
	_, err := gitCombinedOutput("ls-remote", "--quiet", "https://example.invalid/repo.git", "HEAD")
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err = %v, want a timeout error", err)
	}
}
