package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInventoryAcceptsGitCheckoutConversion(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_ATTR_NOSYSTEM", "1")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	setupConverted := func(t *testing.T, checkout string) {
		t.Helper()
		runGitTest(t, checkout, "config", "core.autocrlf", "false")
		runGitTest(t, checkout, "config", "core.safecrlf", "false")
		mustWrite(t, filepath.Join(checkout, ".gitattributes"), "*.go text eol=crlf\n")
		mustWrite(t, filepath.Join(checkout, "main.go"), "package main\n\nfunc main() {}\n")
		runGitTest(t, checkout, "add", ".gitattributes", "main.go")
		runGitTest(t, checkout, "-c", "user.name=gotreesitter-test", "-c", "user.email=test@example.invalid", "commit", "-m", "crlf go source")
		if err := os.Remove(filepath.Join(checkout, "main.go")); err != nil {
			t.Fatal(err)
		}
		runGitTest(t, checkout, "checkout", "--", "main.go")
		data, err := os.ReadFile(filepath.Join(checkout, "main.go"))
		if err != nil {
			t.Fatal(err)
		}
		if want := "package main\r\n\r\nfunc main() {}\r\n"; string(data) != want {
			t.Fatalf("setup: worktree main.go = %q, want %q", data, want)
		}
	}

	t.Run("converted checkout counts", func(t *testing.T) {
		inv, _ := inventoryGoSource(t, func(checkout string) {
			setupConverted(t, checkout)
		})
		source := languageStatusesByName(inv.Languages)["go"].Corpus.Source
		if !source.Pinned || !source.Verified || source.MatchingFiles != 1 || source.InvalidContent {
			t.Fatalf("converted checkout should count and verify: %+v", source)
		}
		if err := validateRequiredCorpusSources(inv); err != nil {
			t.Fatalf("validate converted checkout: %v", err)
		}
	})

	t.Run("hidden modification is invalid", func(t *testing.T) {
		inv, _ := inventoryGoSource(t, func(checkout string) {
			setupConverted(t, checkout)
			runGitTest(t, checkout, "update-index", "--skip-worktree", "main.go")
			mustWrite(t, filepath.Join(checkout, "main.go"), "package main\r\n\r\nfunc changed() {}\r\n")
		})
		source := languageStatusesByName(inv.Languages)["go"].Corpus.Source
		if !source.InvalidContent || source.MatchingFiles != 0 {
			t.Fatalf("hidden modification should be invalid: %+v", source)
		}
		err := validateRequiredCorpusSources(inv)
		if err == nil || !strings.Contains(err.Error(), "invalid content") || !strings.Contains(err.Error(), "go") {
			t.Fatalf("validate hidden modification error = %v, want invalid content for go", err)
		}
	})
}
