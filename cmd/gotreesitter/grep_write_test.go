package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGrepWriteSkipsFileWithoutEdits(t *testing.T) {
	f := writeFile(t, "a.go", goSrc)
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(f, old, old); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runCLI(t, "", "grep", "-w", "-r", "sum($A)", "nomatch($A, $B, $C)", f)
	if code != 0 {
		t.Fatalf("grep -w = %d, stderr %q", code, errOut)
	}
	if out != "" {
		t.Errorf("stdout = %q, want no report for an untouched file", out)
	}
	info, err := os.Stat(f)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(old) {
		t.Errorf("file was rewritten without edits: mtime %v, want %v", info.ModTime(), old)
	}
}

func TestGrepWriteRejectsStdin(t *testing.T) {
	dir := t.TempDir()
	cwd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(cwd)
	code, _, errOut := runCLI(t, goSrc, "grep", "-l", "go", "-w", "-r", "sum($A, $B)", "add($A, $B)", "-")
	if code != 2 || errOut == "" {
		t.Fatalf("grep -w - = exit %d, stderr %q; want exit 2 with a message", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(dir, "-")); err == nil {
		t.Fatal("a file named - was created")
	}
}
