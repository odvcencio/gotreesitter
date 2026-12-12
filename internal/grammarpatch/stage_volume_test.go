package grammarpatch

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestResolutionTraversesDirInternalLink(t *testing.T) {
	makeTree := func(t *testing.T) (root, resolvedRoot, src string) {
		t.Helper()
		root = t.TempDir()
		src = filepath.Join(root, "src")
		if err := os.MkdirAll(src, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("a\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		resolvedRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			t.Fatal(err)
		}
		return root, resolvedRoot, src
	}

	t.Run("relative internal link", func(t *testing.T) {
		_, resolvedRoot, src := makeTree(t)
		link := filepath.Join(src, "link")
		if err := os.Symlink("a.txt", link); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		resolvedLink := filepath.Join(resolvedRoot, "src", "link")
		traverses, err := resolutionTraversesDir(resolvedLink, filepath.Join(resolvedRoot, "staged"), nil)
		if err != nil {
			t.Fatalf("resolutionTraversesDir(%s) error: %v", resolvedLink, err)
		}
		if traverses {
			t.Fatalf("resolutionTraversesDir(%s) = true, want false for internal link", resolvedLink)
		}
	})

	t.Run("absolute internal link", func(t *testing.T) {
		_, resolvedRoot, src := makeTree(t)
		link := filepath.Join(src, "link")
		target := filepath.Join(resolvedRoot, "src", "a.txt")
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		resolvedLink := filepath.Join(resolvedRoot, "src", "link")
		traverses, err := resolutionTraversesDir(resolvedLink, filepath.Join(resolvedRoot, "staged"), nil)
		if err != nil {
			t.Fatalf("resolutionTraversesDir(%s) error: %v", resolvedLink, err)
		}
		if traverses {
			t.Fatalf("resolutionTraversesDir(%s) = true, want false for absolute internal link", resolvedLink)
		}
	})

	t.Run("absolute link through staged dir", func(t *testing.T) {
		root, resolvedRoot, src := makeTree(t)
		staged := filepath.Join(root, "staged")
		if err := os.MkdirAll(staged, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(staged, "keep.txt"), []byte("keep\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(src, "link")
		target := filepath.Join(resolvedRoot, "staged", "keep.txt")
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		resolvedLink := filepath.Join(resolvedRoot, "src", "link")
		traverses, err := resolutionTraversesDir(resolvedLink, filepath.Join(resolvedRoot, "staged"), nil)
		if err != nil {
			t.Fatalf("resolutionTraversesDir(%s) error: %v", resolvedLink, err)
		}
		if !traverses {
			t.Fatalf("resolutionTraversesDir(%s) = false, want true for link through staged dir", resolvedLink)
		}
	})
}

func TestCheckStageDestinationVolumeWalk(t *testing.T) {
	t.Run("clean destination", func(t *testing.T) {
		root := t.TempDir()
		resolvedRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkStageDestination(filepath.Join(root, "staged"), filepath.Join(resolvedRoot, "staged")); err != nil {
			t.Fatalf("checkStageDestination(clean) = %v, want nil", err)
		}
	})

	t.Run("dangling ancestor", func(t *testing.T) {
		root := t.TempDir()
		missing := filepath.Join(root, "missing")
		dangling := filepath.Join(root, "dangling")
		if err := os.Symlink(missing, dangling); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		dst := filepath.Join(root, "dangling", "staged")
		dstResolved, err := resolveStagePath(dst)
		if err != nil {
			t.Fatalf("resolveStagePath(%s): %v", dst, err)
		}
		err = checkStageDestination(dst, dstResolved)
		if err == nil {
			t.Fatalf("checkStageDestination(%s) = nil, want dangling symlink error", dst)
		}
		if !strings.Contains(err.Error(), "dangling symlink") {
			t.Fatalf("checkStageDestination(%s) error = %v, want it to contain %q", dst, err, "dangling symlink")
		}
	})

	t.Run("final symlink with trailing slash", func(t *testing.T) {
		root := t.TempDir()
		resolvedRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			t.Fatal(err)
		}
		unrelated := filepath.Join(root, "unrelated")
		if err := os.MkdirAll(unrelated, 0o755); err != nil {
			t.Fatal(err)
		}
		stage := filepath.Join(root, "stage")
		if err := os.Symlink(unrelated, stage); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		// "/" is a separator on every supported platform (Windows
		// accepts both '/' and '\'); Lstat follows a Windows link
		// when the name ends in any separator, so the final-component
		// check must trim it before stating.
		dst := stage + "/"
		dstResolved := filepath.Join(resolvedRoot, "stage")
		if err := checkStageDestination(dst, dstResolved); err == nil {
			t.Fatalf("checkStageDestination(%s) = nil, want final-symlink error", dst)
		}
	})
}

// FU-025: a non-absolute resolved destination names a different folder
// than the one RemoveAll deletes, so checkStageDestination must reject it.
func TestCheckStageDestinationRejectsNonAbsoluteResolved(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "stage")
	if err := checkStageDestination(dst, "stage"); err == nil {
		t.Fatalf("checkStageDestination(%s, %q) = nil, want error for non-absolute resolved path", dst, "stage")
	}
}

// FU-025: on Windows a bare volume prefix must resolve to an absolute path.
func TestResolveStagePathBareVolumeIsAbsolute(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("bare-volume resolution is Windows-specific")
	}
	vol := filepath.VolumeName(filepath.Join(os.TempDir(), "x"))
	if vol == "" {
		t.Skip("no volume name on this platform")
	}
	raw := vol + "\\gts-missing-" + strconv.Itoa(os.Getpid()) + "\\stage"
	resolved, err := resolveStagePath(raw)
	if err != nil {
		t.Fatalf("resolveStagePath(%s): %v", raw, err)
	}
	if !filepath.IsAbs(resolved) {
		t.Fatalf("resolveStagePath(%s) = %q, want an absolute path", raw, resolved)
	}
}
