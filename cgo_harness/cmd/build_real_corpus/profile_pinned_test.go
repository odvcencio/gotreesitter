package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Candidates from a pinned profile checkout must come from its committed
// tree: an untracked matching file in a reused checkout must never be
// selected (and therefore never published under the pinned commit).
func TestProfileSourceCandidatesExcludeUntrackedFiles(t *testing.T) {
	src, c1, _ := makeCheckoutSource(t)
	srcProfile := profileSource{Language: "go", RepoURL: src, Commit: c1}
	checkoutRoot := t.TempDir()
	repoDir := filepath.Join(checkoutRoot, safeName(profileSourceCheckoutKey(srcProfile)))
	if err := checkoutRepoAtCommit(src, c1, repoDir); err != nil {
		t.Fatalf("checkout profile source: %v", err)
	}
	// file.txt is committed at c1; untracked.txt exists only in the worktree.
	mustWriteSizedText(t, filepath.Join(repoDir, "untracked.txt"), 600)

	candidates, err := collectCandidatesFromProfileSources(
		[]profileSource{srcProfile}, checkoutRoot, []string{".txt"}, nil, nil,
		defaultMaxBytes, defaultSmallMin, false)
	if err != nil {
		t.Fatalf("collectCandidatesFromProfileSources: %v", err)
	}
	seen := map[string]bool{}
	for _, c := range candidates {
		seen[filepath.ToSlash(c.RelPath)] = true
		if filepath.ToSlash(c.RelPath) == "file.txt" && c.PinnedCommit != c1 {
			t.Fatalf("committed profile candidate lost its pinned commit: %#v", c)
		}
	}
	if !seen["file.txt"] {
		t.Fatalf("committed profile file not selected: %#v", candidates)
	}
	if seen["untracked.txt"] {
		t.Fatalf("untracked profile file selected: %#v", candidates)
	}
}

// Materialization of a pinned profile candidate must verify committed
// membership and bytes: untracked or modified worktree files are rejected,
// committed files publish their pinned bytes.
func TestPinnedProfileMaterializationRequiresCommittedBytes(t *testing.T) {
	src, c1, _ := makeCheckoutSource(t)
	dst := filepath.Join(t.TempDir(), "dst")
	if err := checkoutRepoAtCommit(src, c1, dst); err != nil {
		t.Fatalf("checkout: %v", err)
	}
	committed, err := os.ReadFile(filepath.Join(dst, "file.txt"))
	if err != nil {
		t.Fatal(err)
	}
	primary := filepath.Join(t.TempDir(), "primary")

	cf := corpusFile{AbsPath: filepath.Join(dst, "file.txt"), RelPath: "file.txt", Size: int64(len(committed)), SourceRoot: dst, PinnedCommit: c1, PinnedRepoURL: src}
	got, err := readSelectedCorpusContent(cf, primary, lockEntry{}, defaultMaxBytes)
	if err != nil {
		t.Fatalf("read committed pinned profile file: %v", err)
	}
	if string(got) != string(committed) {
		t.Fatalf("pinned profile bytes = %q, want committed %q", got, committed)
	}
	if url := sourceRepoURL(cf, primary, lockEntry{}, map[string]repoMetadata{}); url != src {
		t.Fatalf("pinned profile source repo = %q, want %q", url, src)
	}
	if commit := sourceRepoCommit(cf, primary, lockEntry{}, map[string]repoMetadata{}); commit != c1 {
		t.Fatalf("pinned profile source commit = %q, want %q", commit, c1)
	}

	mustWriteSizedText(t, filepath.Join(dst, "untracked.txt"), 600)
	untracked := corpusFile{AbsPath: filepath.Join(dst, "untracked.txt"), RelPath: "untracked.txt", Size: 600, SourceRoot: dst, PinnedCommit: c1, PinnedRepoURL: src}
	if _, err := readSelectedCorpusContent(untracked, primary, lockEntry{}, defaultMaxBytes); err == nil {
		t.Fatal("untracked pinned profile file must not materialize")
	}

	if err := os.WriteFile(filepath.Join(dst, "file.txt"), []byte("modified worktree bytes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readSelectedCorpusContent(cf, primary, lockEntry{}, defaultMaxBytes); err == nil {
		t.Fatal("modified pinned profile file must not materialize as pinned content")
	}
}
