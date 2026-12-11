//go:build cgo && (treesitter_c_parity || treesitter_c_bench)

package cgoharness

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParityRemoveCRefRoot_PathCheck(t *testing.T) {
	// A root inside os.TempDir() is removed.
	inside := t.TempDir()
	if err := os.WriteFile(filepath.Join(inside, "keep.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !parityRemoveCRefRootPath(inside) {
		t.Fatalf("parityRemoveCRefRootPath(%q) = false, want true for a root inside os.TempDir()", inside)
	}
	if _, err := os.Stat(inside); !os.IsNotExist(err) {
		t.Fatalf("root inside os.TempDir() still exists after removal, stat error = %v", err)
	}

	// A missing folder inside os.TempDir() counts as removed (no error).
	missing := filepath.Join(os.TempDir(), "gotreesitter-parity-c-removed-root-test-missing")
	if !parityRemoveCRefRootPath(missing) {
		t.Fatalf("parityRemoveCRefRootPath(%q) = false, want true for a missing root inside os.TempDir()", missing)
	}

	// A root outside os.TempDir() is refused and left in place.
	outside, err := os.MkdirTemp(".", "parity-remove-root-outside-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(outside) })
	if parityRemoveCRefRootPath(outside) {
		t.Fatalf("parityRemoveCRefRootPath(%q) = true, want false for a root outside os.TempDir()", outside)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("root outside os.TempDir() was removed, stat error = %v", err)
	}

	// The wrapper removes parityCRefState.rootDir and clears it.
	root := t.TempDir()
	parityCRefState.mu.Lock()
	orig := parityCRefState.rootDir
	parityCRefState.rootDir = root
	parityCRefState.mu.Unlock()
	t.Cleanup(func() {
		parityCRefState.mu.Lock()
		parityCRefState.rootDir = orig
		parityCRefState.mu.Unlock()
	})
	parityRemoveCRefRoot()
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("parityRemoveCRefRoot left %q in place, stat error = %v", root, err)
	}
	parityCRefState.mu.Lock()
	cleared := parityCRefState.rootDir
	parityCRefState.mu.Unlock()
	if cleared != "" {
		t.Fatalf("parityRemoveCRefRoot left rootDir = %q, want cleared", cleared)
	}
}
