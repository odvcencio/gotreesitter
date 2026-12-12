//go:build cgo && (treesitter_c_parity || treesitter_c_bench)

package cgoharness

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/internal/grammarpatch"
)

// The recorded compile flags of a grammar oracle must be the flags it is compiled with,
// and they must turn strict aliasing off and make char signed.
func TestCOracleGrammarCompileFlagsMatchRecordedFlags(t *testing.T) {
	if !strings.Contains(COracleGrammarCFlags, "-fno-strict-aliasing") {
		t.Fatalf("recorded flags %q lack -fno-strict-aliasing", COracleGrammarCFlags)
	}
	if !strings.Contains(COracleGrammarCFlags, "-fsigned-char") {
		t.Fatalf("recorded flags %q lack -fsigned-char", COracleGrammarCFlags)
	}
	c := parityGrammarCCompileArgs("scanner.c", "scanner.o")
	if got := strings.Join(c[:7], " "); got != COracleGrammarCFlags {
		t.Fatalf("C compile flags %q differ from the recorded flags %q", got, COracleGrammarCFlags)
	}
	cxx := parityGrammarCXXCompileArgs("scanner.cc", "scanner.o")
	for _, flag := range []string{"-fno-strict-aliasing", "-fsigned-char"} {
		if !strings.Contains(strings.Join(cxx, " "), flag) {
			t.Fatalf("C++ compile flags %q lack %s", cxx, flag)
		}
	}
	if c[7] != "-c" || c[8] != "scanner.c" || c[9] != "-o" || c[10] != "scanner.o" {
		t.Fatalf("unexpected tail of the C compile arguments: %q", c)
	}
}

// A10-07: the pinned generator version check must be an exact token
// comparison, so "tree-sitter 0.27.10" does not satisfy a request for 0.27.1.
func TestParityPinnedGeneratorVersionExact(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as the fake generator")
	}
	root := t.TempDir()
	binDir := filepath.Join(root, "0.27.1", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then printf '%s\\n' \"$FAKE_TS_VERSION_OUT\"; exit 0; fi\n" +
		"exit 0\n"
	if err := os.WriteFile(filepath.Join(binDir, "tree-sitter"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PARITY_TREE_SITTER_ROOT", root)
	repoDir := t.TempDir()
	srcDir := filepath.Join(repoDir, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "grammar.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		out     string
		wantErr bool
	}{
		{name: "exact", out: "tree-sitter 0.27.1", wantErr: false},
		{name: "prefix of longer version", out: "tree-sitter 0.27.10", wantErr: true},
		{name: "trailing build description", out: "tree-sitter 0.27.1 (deadbeef)", wantErr: false},
		{name: "missing version", out: "tree-sitter", wantErr: true},
		{name: "malformed", out: "not-a-generator 0.27.1", wantErr: true},
		{name: "empty", out: "", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FAKE_TS_VERSION_OUT", tc.out)
			err := generateParserWithPinnedCLI(repoDir, srcDir, "0.27.1")
			if tc.wantErr && err == nil {
				t.Fatalf("generator output %q accepted for version 0.27.1, want rejection", tc.out)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("generator output %q rejected for version 0.27.1: %v", tc.out, err)
			}
		})
	}
}

// A10-07: an unreadable grammar patch must not produce an "unavailable-"
// placeholder cache identity that lets a stale artifact be reused.
func TestParityCacheKeyIncludesGenerationRecipe(t *testing.T) {
	cacheDir := t.TempDir()
	entry := parityLockEntry{
		Name:    "yaml",
		RepoURL: "https://github.com/tree-sitter-grammars/tree-sitter-yaml",
		Commit:  "a1c4812a73ec5e089de8e441fdea3a921e8d5079",
		Subdir:  "src",
	}
	base := parityCachedSOPath(cacheDir, entry)
	if base == "" {
		t.Fatal("cache path for yaml with readable patch is empty")
	}
	other := entry
	other.Commit = "b1c4812a73ec5e089de8e441fdea3a921e8d5079"
	if got := parityCachedSOPath(cacheDir, other); got == "" || got == base {
		t.Fatalf("cache path for different pinned commit = %q, base %q; want different non-empty path", got, base)
	}
	// The complete preparation recipe (serialized Spec + ordered patch
	// digests) must be part of cache identity: mutating any effective
	// field changes the cache path, and the identity reported for yaml
	// (cOraclePatchIdentity, used by COracleIdentity) matches the one
	// the cache key uses.
	baseSpec := grammarpatch.Spec{File: "tree-sitter-yaml-multiline-quoted-scalars.patch"}
	baseIdentity, err := parityPreparationIdentityForSpec(baseSpec)
	if err != nil {
		t.Fatalf("yaml preparation identity: %v", err)
	}
	if got := parityCacheSOPathForIdentity(cacheDir, entry, baseIdentity); got != base {
		t.Fatalf("cache path from reported preparation identity = %q, want %q", got, base)
	}
	if again, err := parityPreparationIdentityForSpec(baseSpec); err != nil || again != baseIdentity {
		t.Fatalf("equivalent spec identity = %q (%v), want %q", again, err, baseIdentity)
	}
	mutations := map[string]func(*grammarpatch.Spec){
		"RegenerateParser":    func(spec *grammarpatch.Spec) { spec.RegenerateParser = true },
		"GeneratorVersion":    func(spec *grammarpatch.Spec) { spec.GeneratorVersion = "0.27.1" },
		"GenerateFromJSON":    func(spec *grammarpatch.Spec) { spec.GenerateFromJSON = true },
		"InstallDependencies": func(spec *grammarpatch.Spec) { spec.InstallDependencies = true },
		"ExtraFile":           func(spec *grammarpatch.Spec) { spec.ExtraFile = spec.File },
		"File":                func(spec *grammarpatch.Spec) { spec.File = "tree-sitter-earthfile-scanner-fixes.patch" },
	}
	for name, mutate := range mutations {
		spec := baseSpec
		mutate(&spec)
		identity, err := parityPreparationIdentityForSpec(spec)
		if err != nil {
			t.Fatalf("%s mutation preparation identity: %v", name, err)
		}
		if identity == baseIdentity {
			t.Fatalf("%s mutation did not change preparation identity", name)
		}
		if got := parityCacheSOPathForIdentity(cacheDir, entry, identity); got == "" || got == base {
			t.Fatalf("%s mutation cache path = %q, base %q; want different non-empty path", name, got, base)
		}
	}
	if _, err := parityPreparationIdentityForSpec(grammarpatch.Spec{File: "tree-sitter-missing-a10l5.patch"}); err == nil {
		t.Fatal("preparation identity for unreadable patch succeeded, want error")
	}
	// With no patch file reachable, no cache path may be generated.
	orig, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(orig) })
	if got := parityCachedSOPath(cacheDir, entry); got != "" {
		t.Fatalf("cache path with unreadable patch = %q, want empty (no placeholder identity)", got)
	}
}
