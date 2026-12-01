package grammarpatch

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStageWritableCopyFromReadOnlyDir(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "readonly-repo")
	srcSub := filepath.Join(src, "src")
	if err := os.MkdirAll(srcSub, 0o755); err != nil {
		t.Fatalf("mkdir src: %v", err)
	}
	origContent := "int original_scanner(void) { return 0; }\n"
	scannerPath := filepath.Join(srcSub, "scanner.c")
	if err := os.WriteFile(scannerPath, []byte(origContent), 0o444); err != nil {
		t.Fatalf("write scanner.c: %v", err)
	}
	if err := os.Symlink("scanner.c", filepath.Join(srcSub, "scanner_link.c")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	// Lock the source tree read-only (0555 dirs, 0444 file) to mirror a
	// read-only CI bind mount.
	if err := os.Chmod(srcSub, 0o555); err != nil {
		t.Fatalf("chmod srcSub: %v", err)
	}
	if err := os.Chmod(src, 0o555); err != nil {
		t.Fatalf("chmod src: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(src, 0o755)
		_ = os.Chmod(srcSub, 0o755)
		_ = os.Chmod(scannerPath, 0o644)
	})

	dst := filepath.Join(root, "staged-repo")
	if err := StageWritableCopy(src, dst); err != nil {
		t.Fatalf("StageWritableCopy: %v", err)
	}

	dstScanner := filepath.Join(dst, "src", "scanner.c")
	patchedContent := "int patched_scanner(void) { return 1; }\n"
	if err := os.WriteFile(dstScanner, []byte(patchedContent), 0o644); err != nil {
		t.Fatalf("write staged scanner.c: %v", err)
	}

	gotDst, err := os.ReadFile(dstScanner)
	if err != nil {
		t.Fatalf("read staged scanner.c: %v", err)
	}
	if string(gotDst) != patchedContent {
		t.Fatalf("staged scanner.c = %q, want %q", gotDst, patchedContent)
	}

	gotSrc, err := os.ReadFile(scannerPath)
	if err != nil {
		t.Fatalf("read source scanner.c: %v", err)
	}
	if string(gotSrc) != origContent {
		t.Fatalf("read-only source modified: got %q, want %q", gotSrc, origContent)
	}

	linkTarget, err := os.Readlink(filepath.Join(dst, "src", "scanner_link.c"))
	if err != nil {
		t.Fatalf("readlink staged symlink: %v", err)
	}
	if linkTarget != "scanner.c" {
		t.Fatalf("staged symlink target = %q, want %q", linkTarget, "scanner.c")
	}

	if err := os.RemoveAll(dst); err != nil {
		t.Fatalf("RemoveAll staged dir: %v", err)
	}
}
