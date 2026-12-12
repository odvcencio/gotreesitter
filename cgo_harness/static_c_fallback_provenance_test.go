//go:build cgo && treesitter_c_parity && treesitter_c_perfscan

package cgoharness

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestStaticCResolveGrammarSourcesFallbackProvenance covers FINDING-002:
// resolveParserSourceWithCapture sets its regenerated flag when generation
// is merely attempted (parity_c_loader_cgo.go, missing-parser branch), and
// ignores the regeneration error before falling back to findParserC. The
// static-C resolver must therefore not label a committed fallback parser
// selected after a failed generation as generated_from_locked_grammar. A
// verified, unchanged fallback keeps locked provenance; a fallback dirtied
// by the failed attempt is ambiguous and must be rejected.
func TestStaticCResolveGrammarSourcesFallbackProvenance(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses shell scripts as the controlled failing generators")
	}
	root := t.TempDir()
	pinnedDir := filepath.Join(root, "pinned-go")
	initPinnedTestRepo(t, pinnedDir)
	writeFixtureFile := func(rel, contents string) {
		t.Helper()
		path := filepath.Join(pinnedDir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const fallbackParser = "#define LANGUAGE_VERSION 14\n/* committed fallback parser */\n"
	writeFixtureFile("grammar.js", "// fixture grammar\n")
	writeFixtureFile("src/grammar.json", "{}\n")
	writeFixtureFile("tree_sitter/parser.h", "/* header */\n")
	writeFixtureFile("src/../legacy/parser.c", fallbackParser)
	runPinnedTestGit(t, pinnedDir, "add", "-A")
	runPinnedTestGit(t, pinnedDir, "commit", "-m", "pinned fallback fixture")
	head := strings.TrimSpace(runPinnedTestGit(t, pinnedDir, "rev-parse", "HEAD"))
	// Deliberately no src/parser.c: the expected parser is missing, so
	// resolution attempts regeneration and then falls back to legacy/.
	entry := parityLockEntry{Name: "go", RepoURL: "https://example.invalid/tree-sitter-go", Commit: head, Subdir: "src"}
	cacheRoot := filepath.Join(root, "cache")

	installFakeGenerators := func(t *testing.T, treeSitterScript string) {
		t.Helper()
		binDir := t.TempDir()
		scripts := map[string]string{
			"tree-sitter": treeSitterScript,
			"npx":         "#!/bin/sh\necho \"fake npx refusing to generate\" >&2\nexit 1\n",
		}
		for name, script := range scripts {
			if err := os.WriteFile(filepath.Join(binDir, name), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	assertPinnedUntouched := func(t *testing.T) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(pinnedDir, "legacy", "parser.c"))
		if err != nil || string(data) != fallbackParser {
			t.Fatalf("original pinned fallback parser changed: err=%v contents=%q", err, data)
		}
		if _, err := os.Stat(filepath.Join(pinnedDir, "src", "parser.c")); !os.IsNotExist(err) {
			t.Fatalf("original pinned checkout gained src/parser.c: %v", err)
		}
		if status := runPinnedTestGit(t, pinnedDir, "status", "--porcelain=v1"); strings.TrimSpace(status) != "" {
			t.Fatalf("original pinned checkout is dirty after resolution:\n%s", status)
		}
	}

	t.Run("failed_generation_leaves_verified_committed_fallback_locked", func(t *testing.T) {
		installFakeGenerators(t, "#!/bin/sh\necho \"fake tree-sitter failed\" >&2\nexit 1\n")
		grammarDir, _, parserPath, sourceMode, cleanup, err := staticCResolveGrammarSources(entry, pinnedDir, cacheRoot)
		if err != nil {
			t.Fatalf("resolve committed fallback after failed generation: %v", err)
		}
		defer cleanup()
		if grammarDir == pinnedDir {
			t.Fatalf("fallback resolved in the original pinned checkout")
		}
		if sourceMode != staticCSourceLocked {
			t.Fatalf("sourceMode=%q, want %q for a committed fallback parser selected after failed generation", sourceMode, staticCSourceLocked)
		}
		wantParser := filepath.Join(grammarDir, "legacy", "parser.c")
		if parserPath != wantParser {
			t.Fatalf("parserPath=%q, want committed fallback %q", parserPath, wantParser)
		}
		data, err := os.ReadFile(parserPath)
		if err != nil || string(data) != fallbackParser {
			t.Fatalf("selected fallback parser = %q err=%v, want committed contents", err, data)
		}
		if err := verifyPinnedRepo(grammarDir, head); err != nil {
			t.Fatalf("prepared copy does not verify as unchanged: %v", err)
		}
		assertPinnedUntouched(t)
	})

	t.Run("failed_generation_that_dirties_fallback_is_rejected", func(t *testing.T) {
		dirty := "#!/bin/sh\n" +
			"printf '%s\\n' '#define LANGUAGE_VERSION 14' '/* dirty generated fallback */' > legacy/parser.c\n" +
			"echo \"fake tree-sitter failed after writing\" >&2\nexit 1\n"
		installFakeGenerators(t, dirty)
		_, _, _, _, _, err := staticCResolveGrammarSources(entry, pinnedDir, cacheRoot)
		if err == nil {
			t.Fatalf("ambiguous fallback after failed generation that dirtied the prepared copy was unexpectedly accepted")
		}
		if !strings.Contains(err.Error(), "fallback") {
			t.Fatalf("ambiguous fallback error = %v, want it to name the fallback", err)
		}
		assertPinnedUntouched(t)
	})
}
