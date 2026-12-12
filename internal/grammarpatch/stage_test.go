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

func TestStageWritableCopyRebasesInternalAbsoluteSymlink(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	srcSub := filepath.Join(src, "sub")
	if err := os.MkdirAll(srcSub, 0o755); err != nil {
		t.Fatal(err)
	}
	origContent := "original\n"
	srcFile := filepath.Join(src, "target.txt")
	if err := os.WriteFile(srcFile, []byte(origContent), 0o644); err != nil {
		t.Fatal(err)
	}
	stagedLinkRel := filepath.Join("sub", "link.txt")
	if err := os.Symlink(srcFile, filepath.Join(src, stagedLinkRel)); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	// The source uses filepath.Join on an absolute src path under the
	// (possibly symlinked) temp root; the staged link must not spell
	// that absolute path. StageWritableCopy resolves the source root,
	// so rebase against the resolved target.

	dst := filepath.Join(root, "staged")
	if err := StageWritableCopy(src, dst); err != nil {
		t.Fatalf("StageWritableCopy: %v", err)
	}
	stagedLink := filepath.Join(dst, stagedLinkRel)
	linkTarget, err := os.Readlink(stagedLink)
	if err != nil {
		t.Fatalf("readlink staged symlink: %v", err)
	}
	if filepath.IsAbs(linkTarget) {
		t.Fatalf("staged symlink target = %q, want a relative path inside the stage", linkTarget)
	}
	wantTarget := filepath.Join("..", "target.txt")
	if linkTarget != wantTarget {
		t.Fatalf("staged symlink target = %q, want %q", linkTarget, wantTarget)
	}

	patchedContent := "patched\n"
	if err := os.WriteFile(stagedLink, []byte(patchedContent), 0o644); err != nil {
		t.Fatalf("write through staged symlink: %v", err)
	}
	gotStaged, err := os.ReadFile(filepath.Join(dst, "target.txt"))
	if err != nil {
		t.Fatalf("read staged target: %v", err)
	}
	if string(gotStaged) != patchedContent {
		t.Fatalf("staged target = %q, want %q", gotStaged, patchedContent)
	}
	gotSrc, err := os.ReadFile(srcFile)
	if err != nil {
		t.Fatalf("read source target: %v", err)
	}
	if string(gotSrc) != origContent {
		t.Fatalf("source target modified through staged symlink: got %q, want %q", gotSrc, origContent)
	}
}

func TestStageWritableCopyRejectsEscapingSourceLinks(t *testing.T) {
	for _, tc := range []struct {
		name string
		// makeLink creates the offending link(s) in src. root and
		// outside are the temp root and an existing file outside src.
		makeLink func(t *testing.T, root, src, outside string)
	}{
		{
			name: "relative escape",
			makeLink: func(t *testing.T, _, src, _ string) {
				t.Helper()
				sub := filepath.Join(src, "sub")
				if err := os.MkdirAll(sub, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join("..", "..", "outside.txt"), filepath.Join(sub, "link.txt")); err != nil {
					t.Skipf("symlink unsupported: %v", err)
				}
			},
		},
		{
			name: "absolute escape",
			makeLink: func(t *testing.T, _, src, outside string) {
				t.Helper()
				if err := os.Symlink(outside, filepath.Join(src, "link.txt")); err != nil {
					t.Skipf("symlink unsupported: %v", err)
				}
			},
		},
		{
			name: "escape through intermediary symlink",
			makeLink: func(t *testing.T, root, src, _ string) {
				t.Helper()
				outsideDir := filepath.Join(root, "outside-dir")
				if err := os.MkdirAll(outsideDir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(outsideDir, "secret.txt"), []byte("secret\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outsideDir, filepath.Join(src, "mid")); err != nil {
					t.Skipf("symlink unsupported: %v", err)
				}
				if err := os.Symlink(filepath.Join("mid", "secret.txt"), filepath.Join(src, "link.txt")); err != nil {
					t.Skipf("symlink unsupported: %v", err)
				}
			},
		},
		{
			name: "dangling source link",
			makeLink: func(t *testing.T, _, src, _ string) {
				t.Helper()
				if err := os.Symlink("missing.txt", filepath.Join(src, "link.txt")); err != nil {
					t.Skipf("symlink unsupported: %v", err)
				}
			},
		},
		{
			name: "cyclic source links",
			makeLink: func(t *testing.T, _, src, _ string) {
				t.Helper()
				if err := os.Symlink("b.txt", filepath.Join(src, "a.txt")); err != nil {
					t.Skipf("symlink unsupported: %v", err)
				}
				if err := os.Symlink("a.txt", filepath.Join(src, "b.txt")); err != nil {
					t.Skipf("symlink unsupported: %v", err)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			src := filepath.Join(root, "src")
			if err := os.MkdirAll(src, 0o755); err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(root, "outside.txt")
			if err := os.WriteFile(outside, []byte("outside\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			tc.makeLink(t, root, src, outside)

			// A pre-existing stage must survive a rejected source:
			// source links are validated before the destination is
			// destroyed.
			dst := filepath.Join(root, "staged")
			if err := os.MkdirAll(dst, 0o755); err != nil {
				t.Fatal(err)
			}
			dstKeep := filepath.Join(dst, "keep.txt")
			if err := os.WriteFile(dstKeep, []byte("staged keep\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			if err := StageWritableCopy(src, dst); err == nil {
				t.Fatalf("StageWritableCopy(src, %s) returned nil error for escaping source link", dst)
			}
			gotDst, err := os.ReadFile(dstKeep)
			if err != nil {
				t.Fatalf("prior stage destroyed by rejected source links: %v", err)
			}
			if string(gotDst) != "staged keep\n" {
				t.Fatalf("prior stage keep = %q, want %q", gotDst, "staged keep\n")
			}
			gotOutside, err := os.ReadFile(outside)
			if err != nil {
				t.Fatalf("outside file missing after rejected staging: %v", err)
			}
			if string(gotOutside) != "outside\n" {
				t.Fatalf("outside file = %q, want %q", gotOutside, "outside\n")
			}
		})
	}
}
