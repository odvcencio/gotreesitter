package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// A pinned checkout whose tracked tree was modified outside the language
// matcher fails VerifyCheckout; required-source admission must reject it
// even though a clean matching file still counts.
func TestInventoryRejectsUnverifiedPinnedCheckout(t *testing.T) {
	inv, _ := inventoryGoSource(t, func(checkout string) {
		commitGoFile(t, checkout, "package main\n")
		// sample.txt is tracked (seeded by initGitRepo) but does not match
		// the Go matcher; tampering with it breaks verification only.
		mustWrite(t, filepath.Join(checkout, "sample.txt"), "tampered tracked file\n")
	})
	source := languageStatusesByName(inv.Languages)["go"].Corpus.Source
	if !source.Pinned || source.Verified {
		t.Fatalf("setup expected pinned but unverified source: %+v", source)
	}
	if source.MatchingFiles != 1 || source.InvalidContent {
		t.Fatalf("setup expected one clean matching file: %+v", source)
	}
	err := validateRequiredCorpusSources(inv)
	if err == nil || !strings.Contains(err.Error(), "go") || !strings.Contains(err.Error(), "not verified") {
		t.Fatalf("validateRequiredCorpusSources = %v, want unverified go failure", err)
	}
}

// Files under directories the benchmark walker excludes (build/) must not
// count as inventory matching files.
func TestInventoryExcludesBenchmarkExcludedDirs(t *testing.T) {
	t.Run("excluded only does not count", func(t *testing.T) {
		inv, _ := inventoryGoSource(t, func(checkout string) {
			mustMkdir(t, filepath.Join(checkout, "build"))
			mustWrite(t, filepath.Join(checkout, "build", "main.go"), "package main\n")
			runGitTest(t, checkout, "add", "build/main.go")
			runGitTest(t, checkout, "-c", "user.name=gotreesitter-test", "-c", "user.email=test@example.invalid", "commit", "-m", "build only")
		})
		source := languageStatusesByName(inv.Languages)["go"].Corpus.Source
		if source.MatchingFiles != 0 {
			t.Fatalf("build/main.go counted as matching: %+v", source)
		}
		if err := validateRequiredCorpusSources(inv); err == nil || !strings.Contains(err.Error(), "go") {
			t.Fatalf("validate excluded-only = %v, want go failure", err)
		}
	})

	t.Run("ordinary tracked file still counts", func(t *testing.T) {
		inv, _ := inventoryGoSource(t, func(checkout string) {
			commitGoFile(t, checkout, "package main\n")
		})
		source := languageStatusesByName(inv.Languages)["go"].Corpus.Source
		if source.MatchingFiles != 1 {
			t.Fatalf("ordinary tracked file not counted: %+v", source)
		}
		if err := validateRequiredCorpusSources(inv); err != nil {
			t.Fatalf("validate ordinary tracked: %v", err)
		}
	})
}

// An extracted witness whose source file is untracked must not satisfy
// admission; the same witness backed by a committed source must pass.
func TestInventoryExtractedWitnessRequiresCommittedSource(t *testing.T) {
	build := func(t *testing.T, commitSource bool) inventory {
		t.Helper()
		dir := t.TempDir()
		grammarDir := filepath.Join(dir, "grammar_blobs")
		mustMkdir(t, grammarDir)
		mustWrite(t, filepath.Join(grammarDir, "comment.bin"), "comment")
		root := filepath.Join(dir, "corpus_sources")
		checkout := filepath.Join(root, "comment")
		commit := initGitRepo(t, checkout, "https://example.invalid/comment-corpus")
		content := "extracted comment text\n"
		mustWrite(t, filepath.Join(checkout, "a.c"), "/* extracted comment text */\n")
		if commitSource {
			runGitTest(t, checkout, "add", "a.c")
			runGitTest(t, checkout, "-c", "user.name=gotreesitter-test", "-c", "user.email=test@example.invalid", "commit", "-m", "add a.c")
			commit = strings.TrimSpace(runGitTest(t, checkout, "rev-parse", "HEAD"))
		}
		extDir := filepath.Join(checkout, ".gts-extracted", "comment")
		mustMkdir(t, extDir)
		mustWrite(t, filepath.Join(extDir, "00001-x.comment"), content)
		sum := sha256.Sum256([]byte(content))
		manifest := map[string]any{
			"language": "comment", "recipe": "comment", "commit": commit,
			"extracted_files": 1, "extracted_bytes": len(content),
			"snippets": []map[string]any{{
				"source_path": "a.c",
				"output_path": ".gts-extracted/comment/00001-x.comment",
				"sha256":      hex.EncodeToString(sum[:]),
				"bytes":       len(content),
			}},
		}
		data, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		mustWrite(t, filepath.Join(extDir, "manifest.json"), string(data))
		lockPath := filepath.Join(dir, "languages.lock")
		mustWrite(t, lockPath, "comment https://example.invalid/comment-corpus "+commit+" . .comment\n")
		inv, err := buildInventoryWithOptions(grammarDir, lockPath, nil, "", inventoryOptions{CorpusSourceRoot: root})
		if err != nil {
			t.Fatalf("buildInventoryWithOptions: %v", err)
		}
		return inv
	}

	inv := build(t, true)
	source := languageStatusesByName(inv.Languages)["comment"].Corpus.Source
	if source.MatchingFiles != 1 || source.ExtractedFiles != 1 {
		t.Fatalf("committed-source extracted witness should count: %+v", source)
	}
	if err := validateRequiredCorpusSources(inv); err != nil {
		t.Fatalf("validate committed-source witness: %v", err)
	}

	inv = build(t, false)
	source = languageStatusesByName(inv.Languages)["comment"].Corpus.Source
	if source.MatchingFiles != 0 || source.ExtractedFiles != 0 {
		t.Fatalf("untracked-source extracted witness must not count: %+v", source)
	}
	if err := validateRequiredCorpusSources(inv); err == nil || !strings.Contains(err.Error(), "comment") {
		t.Fatalf("validate untracked-source witness = %v, want comment failure", err)
	}
}
