package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSymlinkEscapingCheckoutIsRefused(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "checkout")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{root, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(outside, "secret.h")
	if err := os.WriteFile(secret, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "inside.h"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "link.h")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink("inside.h", filepath.Join(root, "inlink.h")); err != nil {
		t.Fatal(err)
	}

	_, exists, err := hashFileIfExists(root, "link.h")
	if !errors.Is(err, errSymlinkEscape) || exists {
		t.Fatalf("hashFileIfExists(escaping link) = exists %v, err %v; want errSymlinkEscape", exists, err)
	}
	if sum, exists, err := hashFileIfExists(root, "inlink.h"); err != nil || !exists || sum == "" {
		t.Fatalf("hashFileIfExists(inside link) = %q, %v, %v", sum, exists, err)
	}
	if _, exists, err := hashFileIfExists(root, "missing.h"); err != nil || exists {
		t.Fatalf("hashFileIfExists(missing) = %v, %v", exists, err)
	}

	if err := os.WriteFile(filepath.Join(root, "scanner.c"), []byte("#include \"link.h\"\n#include \"inside.h\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := resolveIncludedFiles(root, "scanner.c")
	for _, rel := range got {
		if rel == "link.h" {
			// The path is listed but its content must never be read.
			if _, err := readFileWithinRoot(root, rel); !errors.Is(err, errSymlinkEscape) {
				t.Fatalf("readFileWithinRoot(link.h) err = %v", err)
			}
		}
	}
}
