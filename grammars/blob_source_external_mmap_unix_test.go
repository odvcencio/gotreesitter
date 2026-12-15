//go:build grammar_blobs_external && (linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package grammars

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadGrammarBlobFromPathReportsBothErrors(t *testing.T) {
	t.Setenv("GOTREESITTER_GRAMMAR_BLOB_MMAP", "")
	// A directory opens and has a positive size, mmap fails on it, and
	// ReadFile fails too. Both failures must reach the caller.
	_, err := readGrammarBlobFromPath(t.TempDir())
	if err == nil {
		t.Fatal("expected an error for a directory")
	}
	if !strings.Contains(err.Error(), "mmap") || !strings.Contains(err.Error(), "is a directory") {
		t.Fatalf("error %q should name both the mmap and the read failure", err)
	}
}

func TestReadGrammarBlobFromPathEmptyFile(t *testing.T) {
	t.Setenv("GOTREESITTER_GRAMMAR_BLOB_MMAP", "")
	path := filepath.Join(t.TempDir(), "empty.bin")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	blob, err := readGrammarBlobFromPath(path)
	defer blob.close()
	if err == nil {
		t.Fatal("expected an error for an empty grammar blob file")
	}
	if !strings.Contains(err.Error(), "empty") {
		t.Fatalf("error %q should report the blob is empty", err)
	}
	if blob.data != nil {
		t.Fatalf("blob data = %v, want nil for an empty file", blob.data)
	}
}
