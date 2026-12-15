package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildLookupIndexDeterministic(t *testing.T) {
	langData := map[string]linguistEntry{
		"Beta":  {Aliases: []string{"shared"}},
		"Alpha": {Aliases: []string{"shared"}},
		"FOO":   {},
		"Foo":   {},
	}
	// Sorted canonical order is Alpha, Beta, FOO, Foo, so the last
	// claimant wins: Beta for the shared alias, Foo for "foo".
	// Repeating guards against Go map iteration randomness.
	for i := 0; i < 50; i++ {
		byNormalized, byAlias := buildLookupIndex(langData)
		if got := byAlias["shared"]; got != "Beta" {
			t.Fatalf("iteration %d: byAlias[shared] = %q, want %q", i, got, "Beta")
		}
		if got := byNormalized["foo"]; got != "Foo" {
			t.Fatalf("iteration %d: byNormalized[foo] = %q, want %q", i, got, "Foo")
		}
		if got := byNormalized["alpha"]; got != "Alpha" {
			t.Fatalf("iteration %d: byNormalized[alpha] = %q, want %q", i, got, "Alpha")
		}
	}
}

func setupRunFiles(t *testing.T) (manifestPath, langYMLPath, outPath string) {
	t.Helper()
	dir := t.TempDir()
	manifestPath = filepath.Join(dir, "languages.manifest")
	langYMLPath = filepath.Join(dir, "languages.yml")
	outPath = filepath.Join(dir, "linguist_gen.go")

	if err := os.WriteFile(manifestPath, []byte("go\npython\n"), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	yml := "Go:\n  aliases:\n    - golang\n  extensions:\n    - .go\nPython:\n  aliases:\n    - python3\n  extensions:\n    - .py\n"
	if err := os.WriteFile(langYMLPath, []byte(yml), 0o644); err != nil {
		t.Fatalf("write languages.yml: %v", err)
	}
	return manifestPath, langYMLPath, outPath
}

func TestRunWriteAndCheck(t *testing.T) {
	manifestPath, langYMLPath, outPath := setupRunFiles(t)

	if err := run(manifestPath, langYMLPath, outPath, false); err != nil {
		t.Fatalf("run write: %v", err)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read out: %v", err)
	}
	if !strings.Contains(string(data), `"golang": "go"`) {
		t.Fatalf("unexpected generated output:\n%s", data)
	}
	info, err := os.Stat(outPath)
	if err != nil {
		t.Fatalf("stat out: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o644 {
		t.Fatalf("out perm = %04o, want 0644", perm)
	}

	if err := run(manifestPath, langYMLPath, outPath, true); err != nil {
		t.Fatalf("run -check on up-to-date out: %v", err)
	}
}

func TestRunCheckMismatch(t *testing.T) {
	manifestPath, langYMLPath, outPath := setupRunFiles(t)

	if err := run(manifestPath, langYMLPath, outPath, false); err != nil {
		t.Fatalf("run write: %v", err)
	}
	if err := os.WriteFile(outPath, []byte("stale\n"), 0o644); err != nil {
		t.Fatalf("corrupt out: %v", err)
	}
	if err := run(manifestPath, langYMLPath, outPath, true); err == nil {
		t.Fatal("run -check on stale out: got nil error, want mismatch error")
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read out: %v", err)
	}
	if string(data) != "stale\n" {
		t.Fatalf("-check modified out: got %q, want %q", data, "stale\n")
	}
}
