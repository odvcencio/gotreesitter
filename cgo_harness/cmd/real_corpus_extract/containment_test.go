package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExtractionParentSymlink(t *testing.T) {
	root := extractProvenanceRepo(t, false)
	outside := t.TempDir()
	dir := filepath.Join(outside, "comment")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(dir, "sentinel")
	if err := os.WriteFile(sentinel, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "comment", ".gts-extracted")); err != nil {
		t.Fatal(err)
	}
	if _, err := extractLanguage(root, "comment"); err == nil {
		t.Error("accepted symlink")
	}
	if b, err := os.ReadFile(sentinel); err != nil || string(b) != "keep" {
		t.Fatalf("sentinel %q %v", b, err)
	}
}
