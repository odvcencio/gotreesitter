package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCollectCandidatesFailsWhenWalkRootIsUnreadable(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-such-checkout")
	if _, err := collectCandidatesWithMatchers(missing, []string{".txt"}, nil, nil, defaultMaxBytes, false); err == nil {
		t.Fatal("expected an error for a walk root that cannot be read")
	}
}

func TestCollectCandidatesToleratesBrokenSymlink(t *testing.T) {
	tmp := t.TempDir()
	mustWriteSizedText(t, filepath.Join(tmp, "src", "keep.txt"), 900)
	if err := os.Symlink(filepath.Join(tmp, "gone"), filepath.Join(tmp, "src", "dangling.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	candidates, err := collectCandidatesWithMatchers(tmp, []string{".txt"}, nil, nil, defaultMaxBytes, false)
	if err != nil {
		t.Fatalf("a broken symlink must not fail the walk: %v", err)
	}
	found := false
	for _, c := range candidates {
		if filepath.Base(c.RelPath) == "keep.txt" {
			found = true
		}
	}
	if !found {
		t.Fatalf("keep.txt missing from %#v", candidates)
	}
}

// Selection must not depend on where the checkout lives: with equal sizes the
// tie-break uses RelPath, even when AbsPath sorts the other way.
func TestSelectFilesByBucketTieBreakUsesRelPath(t *testing.T) {
	for _, size := range []int64{300, 3000, 20000} { // small, medium, large
		candidates := []corpusFile{
			{RelPath: "b.txt", AbsPath: "/a/b.txt", Size: size},
			{RelPath: "a.txt", AbsPath: "/z/a.txt", Size: size},
		}
		selected := selectFilesByBucket(candidates, 1, 256, 2000, 16000)
		if len(selected) == 0 || selected[0].RelPath != "a.txt" {
			t.Fatalf("size %d: first selection = %#v, want a.txt", size, selected)
		}
	}
}
