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
			name: "link to a directory outside src",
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
			name: "escape through in-source intermediary symlink",
			makeLink: func(t *testing.T, _, src, _ string) {
				t.Helper()
				if err := os.Symlink(".", filepath.Join(src, "mid")); err != nil {
					t.Skipf("symlink unsupported: %v", err)
				}
				if err := os.Symlink("mid"+string(filepath.Separator)+".."+string(filepath.Separator)+"outside.txt", filepath.Join(src, "link.txt")); err != nil {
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

func TestStageWritableCopyRejectsLinkThroughPriorStage(t *testing.T) {
	makeSrc := func(t *testing.T, root, linkTarget string) (src string, srcFile string) {
		t.Helper()
		src = filepath.Join(root, "src")
		realDir := filepath.Join(src, "realdir")
		if err := os.MkdirAll(realDir, 0o755); err != nil {
			t.Fatal(err)
		}
		srcFile = filepath.Join(realDir, "file.txt")
		if err := os.WriteFile(srcFile, []byte("original\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(linkTarget, filepath.Join(src, "link.txt")); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		return src, srcFile
	}
	makePriorStage := func(t *testing.T, root, src string) (dst string, dstKeep string) {
		t.Helper()
		dst = filepath.Join(root, "staged")
		if err := os.MkdirAll(dst, 0o755); err != nil {
			t.Fatal(err)
		}
		dstKeep = filepath.Join(dst, "keep.txt")
		if err := os.WriteFile(dstKeep, []byte("staged keep\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Intermediary link in the prior stage: staged/mid resolves
		// back into the source tree.
		if err := os.Symlink(filepath.Join("..", "src", "realdir"), filepath.Join(dst, "mid")); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		return dst, dstKeep
	}

	t.Run("link through prior stage intermediary is rejected and prior stage preserved", func(t *testing.T) {
		root := t.TempDir()
		// src/link.txt reaches its target only through the prior
		// stage: ../staged/mid -> ../src/realdir. Its final target
		// lies inside src, so final-target validation passes, but
		// staging must reject it before the prior stage is removed.
		src, srcFile := makeSrc(t, root, filepath.Join("..", "staged", "mid", "file.txt"))
		dst, dstKeep := makePriorStage(t, root, src)

		if err := StageWritableCopy(src, dst); err == nil {
			t.Fatalf("StageWritableCopy(src, %s) returned nil error for link through prior stage", dst)
		}
		gotKeep, err := os.ReadFile(dstKeep)
		if err != nil {
			t.Fatalf("prior stage destroyed by rejected staging: %v", err)
		}
		if string(gotKeep) != "staged keep\n" {
			t.Fatalf("prior stage keep = %q, want %q", gotKeep, "staged keep\n")
		}
		midTarget, err := os.Readlink(filepath.Join(dst, "mid"))
		if err != nil {
			t.Fatalf("prior stage intermediary missing after rejected staging: %v", err)
		}
		if wantMid := filepath.Join("..", "src", "realdir"); midTarget != wantMid {
			t.Fatalf("prior stage intermediary target = %q, want %q", midTarget, wantMid)
		}
		gotSrc, err := os.ReadFile(srcFile)
		if err != nil {
			t.Fatalf("source file missing after rejected staging: %v", err)
		}
		if string(gotSrc) != "original\n" {
			t.Fatalf("source file = %q, want %q", gotSrc, "original\n")
		}
	})

	for _, tc := range []struct {
		name   string
		target func(root string) string
	}{
		{"case-variant link through prior stage is rejected and prior stage preserved", func(root string) string {
			return filepath.Join("..", "STAGED", "mid", "file.txt")
		}},
		{"absolute unresolved link through prior stage is rejected and prior stage preserved", func(root string) string {
			return filepath.Join(root, "staged", "mid", "file.txt")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			src, srcFile := makeSrc(t, root, tc.target(root))
			dst, dstKeep := makePriorStage(t, root, src)
			if err := StageWritableCopy(src, dst); err == nil {
				t.Fatalf("StageWritableCopy(src, %s) returned nil error for link through prior stage", dst)
			}
			gotKeep, err := os.ReadFile(dstKeep)
			if err != nil {
				t.Fatalf("prior stage destroyed by rejected staging: %v", err)
			}
			if string(gotKeep) != "staged keep\n" {
				t.Fatalf("prior stage keep = %q, want %q", gotKeep, "staged keep\n")
			}
			midTarget, err := os.Readlink(filepath.Join(dst, "mid"))
			if err != nil {
				t.Fatalf("prior stage intermediary missing after rejected staging: %v", err)
			}
			if wantMid := filepath.Join("..", "src", "realdir"); midTarget != wantMid {
				t.Fatalf("prior stage intermediary target = %q, want %q", midTarget, wantMid)
			}
			gotSrc, err := os.ReadFile(srcFile)
			if err != nil {
				t.Fatalf("source file missing after rejected staging: %v", err)
			}
			if string(gotSrc) != "original\n" {
				t.Fatalf("source file = %q, want %q", gotSrc, "original\n")
			}
		})
	}

	t.Run("internal link with prior stage present still stages", func(t *testing.T) {
		root := t.TempDir()
		src, srcFile := makeSrc(t, root, filepath.Join("realdir", "file.txt"))
		dst, _ := makePriorStage(t, root, src)

		if err := StageWritableCopy(src, dst); err != nil {
			t.Fatalf("StageWritableCopy: %v", err)
		}
		linkTarget, err := os.Readlink(filepath.Join(dst, "link.txt"))
		if err != nil {
			t.Fatalf("readlink staged symlink: %v", err)
		}
		if want := filepath.Join("realdir", "file.txt"); linkTarget != want {
			t.Fatalf("staged symlink target = %q, want %q", linkTarget, want)
		}
		gotStaged, err := os.ReadFile(filepath.Join(dst, "realdir", "file.txt"))
		if err != nil {
			t.Fatalf("read staged target: %v", err)
		}
		if string(gotStaged) != "original\n" {
			t.Fatalf("staged target = %q, want %q", gotStaged, "original\n")
		}
		gotSrc, err := os.ReadFile(srcFile)
		if err != nil {
			t.Fatalf("read source target: %v", err)
		}
		if string(gotSrc) != "original\n" {
			t.Fatalf("source target = %q, want %q", gotSrc, "original\n")
		}
	})
}

// FU-027 passing control: an in-source intermediary link that stays
// inside src stages successfully and is rebased to the real directory.
func TestStageWritableCopyInternalIntermediarySymlink(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	realDir := filepath.Join(src, "realdir")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realDir, "file.txt"), []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("realdir", filepath.Join(src, "mid")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if err := os.Symlink(filepath.Join("mid", "file.txt"), filepath.Join(src, "link.txt")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	dst := filepath.Join(root, "staged")
	if err := StageWritableCopy(src, dst); err != nil {
		t.Fatalf("StageWritableCopy: %v", err)
	}
	linkTarget, err := os.Readlink(filepath.Join(dst, "link.txt"))
	if err != nil {
		t.Fatalf("readlink staged symlink: %v", err)
	}
	if want := filepath.Join("realdir", "file.txt"); linkTarget != want {
		t.Fatalf("staged symlink target = %q, want %q", linkTarget, want)
	}
	got, err := os.ReadFile(filepath.Join(dst, "link.txt"))
	if err != nil {
		t.Fatalf("read through staged intermediary symlink: %v", err)
	}
	if string(got) != "original\n" {
		t.Fatalf("staged target = %q, want %q", got, "original\n")
	}
}

// FU-028: a link to a directory that sorts after the link must still
// be created as a directory symlink (its target exists by then).
func TestStageWritableCopySymlinkToDirNotYetCopied(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	zDir := filepath.Join(src, "z_dir")
	if err := os.MkdirAll(zDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(zDir, "f.txt"), []byte("content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(zDir, filepath.Join(src, "a_link")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	dst := filepath.Join(root, "staged")
	if err := StageWritableCopy(src, dst); err != nil {
		t.Fatalf("StageWritableCopy: %v", err)
	}
	linkTarget, err := os.Readlink(filepath.Join(dst, "a_link"))
	if err != nil {
		t.Fatalf("readlink staged symlink: %v", err)
	}
	if linkTarget != "z_dir" {
		t.Fatalf("staged symlink target = %q, want %q", linkTarget, "z_dir")
	}
	got, err := os.ReadFile(filepath.Join(dst, "a_link", "f.txt"))
	if err != nil {
		t.Fatalf("read through staged directory symlink: %v", err)
	}
	if string(got) != "content\n" {
		t.Fatalf("staged target = %q, want %q", got, "content\n")
	}
}
