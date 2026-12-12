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

func TestCandidateRegularFileContainment(t *testing.T) {
	tmp := t.TempDir()
	mustWriteSizedText(t, filepath.Join(tmp, "src", "keep.txt"), 900)
	outside := t.TempDir()
	mustWriteSizedText(t, filepath.Join(outside, "external.txt"), 900)
	mustWriteSizedText(t, filepath.Join(outside, "oversized.txt"), defaultMaxBytes+1024)
	mustWriteSizedText(t, filepath.Join(outside, "secret.txt"), 900)
	links := map[string]string{
		"src/link.txt":      filepath.Join(tmp, "src", "keep.txt"),
		"src/external.txt":  filepath.Join(outside, "external.txt"),
		"src/oversized.txt": filepath.Join(outside, "oversized.txt"),
		"src/dangling.txt":  filepath.Join(tmp, "gone.txt"),
	}
	for rel, target := range links {
		if err := os.Symlink(target, filepath.Join(tmp, filepath.FromSlash(rel))); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(tmp, "linkdir")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	candidates, err := collectCandidatesWithMatchers(tmp, []string{".txt"}, nil, nil, defaultMaxBytes, false)
	if err != nil {
		t.Fatalf("collect with links present: %v", err)
	}
	seen := map[string]bool{}
	for _, c := range candidates {
		seen[filepath.ToSlash(c.RelPath)] = true
	}
	if !seen["src/keep.txt"] {
		t.Fatalf("regular candidate missing: %#v", candidates)
	}
	for _, rel := range []string{"src/link.txt", "src/external.txt", "src/oversized.txt", "src/dangling.txt", "linkdir/secret.txt", "linkdir/external.txt"} {
		if seen[rel] {
			t.Fatalf("linked candidate %q must be excluded: %#v", rel, candidates)
		}
	}

	// Final materialization through the bounded reader also rejects links.
	sf := corpusFile{AbsPath: filepath.Join(tmp, "src", "external.txt"), RelPath: "src/external.txt", Size: 900, SourceRoot: tmp}
	if _, err := readSelectedCorpusContent(sf, filepath.Join(t.TempDir(), "primary"), lockEntry{}, defaultMaxBytes); err == nil {
		t.Fatal("materialization must reject symlinked source")
	}

	// Escaping profile subdirectory must not scan outside the checkout.
	srcRepo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(srcRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, srcRepo, "https://example.invalid/repo")
	mustWriteSizedText(t, filepath.Join(srcRepo, "pkg", "keep.txt"), 900)
	commit := commitTestRepo(t, srcRepo, "seed")
	cacheRoot := t.TempDir()
	mustWriteSizedText(t, filepath.Join(cacheRoot, "evil", "evil.txt"), 900)
	candidates, err = collectCandidatesFromProfileSources([]profileSource{{
		Language: "txt",
		RepoURL:  srcRepo,
		Commit:   commit,
		Subdir:   "../evil",
	}}, cacheRoot, []string{".txt"}, nil, nil, defaultMaxBytes, defaultSmallMin, false)
	if err == nil {
		t.Fatalf("escaping subdir must be rejected, candidates=%#v", candidates)
	}
	for _, c := range candidates {
		if filepath.Base(c.RelPath) == "evil.txt" {
			t.Fatalf("escaping subdir leaked candidate: %#v", candidates)
		}
	}
}
