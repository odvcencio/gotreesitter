package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func TestGenerateAllDeterministicAndCleanOnRepo(t *testing.T) {
	root := repoRoot(t)
	first, err := generateAll(root)
	if err != nil {
		t.Fatalf("first generateAll: %v", err)
	}
	second, err := generateAll(root)
	if err != nil {
		t.Fatalf("second generateAll: %v", err)
	}
	if len(first) != len(fileOrder) {
		t.Fatalf("generated %d files, want %d", len(first), len(fileOrder))
	}
	for _, name := range fileOrder {
		if !bytes.Equal(first[name], second[name]) {
			t.Fatalf("%s is non-deterministic across runs", name)
		}
		if !bytes.HasPrefix(first[name], []byte(generatedHeader)) {
			t.Errorf("%s missing generated header", name)
		}
	}
	if err := run(root, false); err != nil {
		t.Fatalf("repo root facade out of sync with facadegen: %v", err)
	}
}

func TestFacadegenIndependentOfRootAndDetectsDrift(t *testing.T) {
	srcRoot := repoRoot(t)
	tmp := t.TempDir()

	// Copy only go.mod, go.sum, and internal/ (zero root .go files!) to prove
	// facadegen never depends on compiling the root package it generates.
	for _, name := range []string{"go.mod", "go.sum"} {
		data, err := os.ReadFile(filepath.Join(srcRoot, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(tmp, name), data, 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := os.Symlink(filepath.Join(srcRoot, "internal"), filepath.Join(tmp, "internal")); err != nil {
		t.Fatalf("symlink internal: %v", err)
	}

	// Write fresh root facade files into empty root directory.
	if err := run(tmp, true); err != nil {
		t.Fatalf("facadegen -write on rootless tree failed: %v", err)
	}
	// Check must pass immediately.
	if err := run(tmp, false); err != nil {
		t.Fatalf("facadegen -check after -write failed: %v", err)
	}

	// Verify key contracts in generated output.
	parserCfg, err := os.ReadFile(filepath.Join(tmp, "parser_config.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"GOT_PARSE_MEMORY_BUDGET_MB", "GOT_PARSE_MEMORY_HARD_CEILING_MB", "RegisterMemoryEnvProviders"} {
		if !strings.Contains(string(parserCfg), want) {
			t.Errorf("parser_config.go missing %q", want)
		}
	}
	extGo, err := os.ReadFile(filepath.Join(tmp, "external.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(extGo), "unsafe.Offsetof(ExternalLexer{}.raw)") {
		t.Errorf("external.go missing compile-time offset-0 assertion for ExternalLexer")
	}

	// Introduce drift and verify -check fails naming the modified file.
	treePath := filepath.Join(tmp, "tree.go")
	orig, err := os.ReadFile(treePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(treePath, append(orig, []byte("\n// drift\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	err = run(tmp, false)
	if err == nil || !strings.Contains(err.Error(), "tree.go") {
		t.Fatalf("expected drift failure naming tree.go, got: %v", err)
	}
}
