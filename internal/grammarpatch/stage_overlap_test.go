package grammarpatch

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStageWritableCopyRejectsOverlappingDirs(t *testing.T) {
	for _, tc := range []struct {
		name string
		dst  func(root, src string) string
	}{
		{"dst equals src", func(root, src string) string { return src }},
		{"dst inside src", func(root, src string) string { return filepath.Join(src, "staged") }},
		{"src inside dst", func(root, src string) string { return root }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			src := filepath.Join(root, "src")
			if err := os.MkdirAll(src, 0o755); err != nil {
				t.Fatal(err)
			}
			keep := filepath.Join(src, "keep.txt")
			if err := os.WriteFile(keep, []byte("keep\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := StageWritableCopy(src, tc.dst(root, src)); err == nil {
				t.Fatalf("StageWritableCopy(src, %s) returned nil error", tc.dst(root, src))
			}
			got, err := os.ReadFile(keep)
			if err != nil {
				t.Fatalf("source file missing after rejected staging: %v", err)
			}
			if string(got) != "keep\n" {
				t.Fatalf("source file = %q, want %q", got, "keep\n")
			}
		})
	}
}

func TestStageWritableCopyRejectsSymlinkDotDotOverlap(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(src, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(root, "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(other, "link")
	if err := os.Symlink(src, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	// Lexically this is root/other/src; in filesystem order it is root/src.
	dst := link + string(filepath.Separator) + ".." + string(filepath.Separator) + filepath.Base(src)
	if err := StageWritableCopy(src, dst); err == nil {
		t.Fatalf("StageWritableCopy(src, %s) returned nil error", dst)
	}
	got, err := os.ReadFile(keep)
	if err != nil {
		t.Fatalf("source file missing after rejected staging: %v", err)
	}
	if string(got) != "keep\n" {
		t.Fatalf("source file = %q, want %q", got, "keep\n")
	}
}

func TestStageWritableCopyRejectsUnrelatedDestinationSymlink(t *testing.T) {
	for _, tc := range []struct {
		name string
		// makeDst builds the destination under root. It returns the
		// destination path to pass to StageWritableCopy, the symlink
		// path whose target must survive (or ""), and the expected
		// symlink target text.
		makeDst func(t *testing.T, root, unrelated string) (dst, linkPath, linkTarget string)
	}{
		{
			name: "symlink to unrelated dir",
			makeDst: func(t *testing.T, root, unrelated string) (string, string, string) {
				t.Helper()
				stage := filepath.Join(root, "stage")
				if err := os.Symlink(unrelated, stage); err != nil {
					t.Skipf("symlink unsupported: %v", err)
				}
				return stage, stage, unrelated
			},
		},
		{
			name: "trailing separator",
			makeDst: func(t *testing.T, root, unrelated string) (string, string, string) {
				t.Helper()
				stage := filepath.Join(root, "stage")
				if err := os.Symlink(unrelated, stage); err != nil {
					t.Skipf("symlink unsupported: %v", err)
				}
				return stage + string(filepath.Separator), stage, unrelated
			},
		},
		{
			name: "dangling symlink",
			makeDst: func(t *testing.T, root, _ string) (string, string, string) {
				t.Helper()
				stage := filepath.Join(root, "stage")
				missing := filepath.Join(root, "missing")
				if err := os.Symlink(missing, stage); err != nil {
					t.Skipf("symlink unsupported: %v", err)
				}
				return stage, stage, missing
			},
		},
		{
			name: "dot final component",
			makeDst: func(t *testing.T, _ string, unrelated string) (string, string, string) {
				t.Helper()
				return unrelated + string(filepath.Separator) + ".", "", ""
			},
		},
		{
			name: "dotdot final component",
			makeDst: func(t *testing.T, _ string, unrelated string) (string, string, string) {
				t.Helper()
				sub := filepath.Join(unrelated, "sub")
				if err := os.MkdirAll(sub, 0o755); err != nil {
					t.Fatal(err)
				}
				return sub + string(filepath.Separator) + "..", "", ""
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			src := filepath.Join(root, "src")
			if err := os.MkdirAll(src, 0o755); err != nil {
				t.Fatal(err)
			}
			srcKeep := filepath.Join(src, "keep.txt")
			if err := os.WriteFile(srcKeep, []byte("src keep\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			unrelated := filepath.Join(root, "unrelated")
			if err := os.MkdirAll(unrelated, 0o755); err != nil {
				t.Fatal(err)
			}
			sentinel := filepath.Join(unrelated, "keep.txt")
			if err := os.WriteFile(sentinel, []byte("keep\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			dst, linkPath, linkTarget := tc.makeDst(t, root, unrelated)
			if err := StageWritableCopy(src, dst); err == nil {
				t.Fatalf("StageWritableCopy(src, %s) returned nil error", dst)
			}
			got, err := os.ReadFile(sentinel)
			if err != nil {
				t.Fatalf("unrelated sentinel missing after rejected staging: %v", err)
			}
			if string(got) != "keep\n" {
				t.Fatalf("unrelated sentinel = %q, want %q", got, "keep\n")
			}
			if linkPath != "" {
				gotTarget, err := os.Readlink(linkPath)
				if err != nil {
					t.Fatalf("destination symlink missing after rejected staging: %v", err)
				}
				if gotTarget != linkTarget {
					t.Fatalf("destination symlink target = %q, want %q", gotTarget, linkTarget)
				}
			}
			gotSrc, err := os.ReadFile(srcKeep)
			if err != nil {
				t.Fatalf("source file missing after rejected staging: %v", err)
			}
			if string(gotSrc) != "src keep\n" {
				t.Fatalf("source file = %q, want %q", gotSrc, "src keep\n")
			}
		})
	}
}
