//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

func TestMakeFunctionVariablesCOracle(t *testing.T) {
	data, err := os.ReadFile("../grammars/testdata/make_function_variables.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Source string
		Error        bool
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	cLanguage, err := ParityCLanguage("make")
	if err != nil {
		t.Fatalf("C make oracle unavailable: %v", err)
	}
	goLanguage := grammars.MakeLanguage()
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			source := []byte(tc.Source)
			cTree := compactT3ParseC(t, cLanguage, source)
			defer cTree.Close()
			goTree, err := gotreesitter.NewParser(goLanguage).Parse(source)
			if err != nil {
				t.Fatal(err)
			}
			defer goTree.Release()
			cRoot, goRoot := cTree.RootNode(), goTree.RootNode()
			if cRoot == nil || goRoot == nil {
				t.Fatal("missing root")
			}
			if cRoot.HasError() != tc.Error || goRoot.HasError() != tc.Error {
				t.Fatalf("expected HasError=%v; C: %s; Go: %s", tc.Error, cRoot.ToSexp(), goRoot.SExpr(goLanguage))
			}
			if cRoot.EndByte() != uint(len(source)) || goRoot.EndByte() != uint32(len(source)) {
				t.Fatal("root does not cover source")
			}
			var errs []string
			compareNodes(goRoot, goLanguage, cRoot, "root", &errs)
			if len(errs) != 0 {
				t.Fatalf("Go/C trees diverged: %s", joinTopErrors(errs))
			}
		})
	}
}

// The oracle harness is shared across baseline and candidate root modules.
type parityLegacyGeneratorSpec struct{}
type parityGeneratorProbe struct{ called *bool }

func (p parityGeneratorProbe) RegenerateForHarness(repoDir, subdir string) error {
	*p.called = true
	return nil
}

func TestParityRegenerateMixedRevisionSpec(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX shell")
	}
	t.Run("legacy", func(t *testing.T) {
		dir := t.TempDir()
		grammar := filepath.Join(dir, "grammar")
		if err := os.MkdirAll(filepath.Join(dir, "node_modules", ".bin"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(grammar, 0755); err != nil {
			t.Fatal(err)
		}
		for path, body := range map[string]string{
			filepath.Join(dir, "npm"):                                 "#!/bin/sh\n[ \"$1\" = ci ] || exit 1\n",
			filepath.Join(dir, "node_modules", ".bin", "tree-sitter"): "#!/bin/sh\n[ \"$1\" = generate ] || exit 1\nprintf yes > generated\n",
		} {
			if err := os.WriteFile(path, []byte(body), 0755); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("PATH", dir)
		if err := regenerateParityGrammar(dir, "grammar/src", parityLegacyGeneratorSpec{}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(grammar, "generated")); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("capability", func(t *testing.T) {
		called := false
		if err := regenerateParityGrammar("repo", "grammar/src", parityGeneratorProbe{&called}); err != nil || !called {
			t.Fatalf("dispatch: called=%v err=%v", called, err)
		}
	})
}

func TestParityRegenerateNPMCITransientRetry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX shell")
	}
	const varnish618 = "npm error command sh -c node install.js\n" +
		"npm error Downloading https://github.com/tree-sitter/tree-sitter/releases/download/v0.24.4/tree-sitter-linux-x64.gz\n" +
		"npm error Download failed\n" +
		"npm error status: 618\n"
	setup := func(t *testing.T, npmBody string) (string, string, *[]time.Duration) {
		t.Helper()
		dir := t.TempDir()
		grammar := filepath.Join(dir, "grammar")
		if err := os.MkdirAll(filepath.Join(dir, "node_modules", ".bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(grammar, 0o755); err != nil {
			t.Fatal(err)
		}
		for path, body := range map[string]string{
			filepath.Join(dir, "npm"):                                 npmBody,
			filepath.Join(dir, "node_modules", ".bin", "tree-sitter"): "#!/bin/sh\n[ \"$1\" = generate ] || exit 1\nprintf yes > generated\n",
		} {
			if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("PATH", dir)
		var sleeps []time.Duration
		prevSleep := parityNPMCIRetrySleep
		parityNPMCIRetrySleep = func(d time.Duration) { sleeps = append(sleeps, d) }
		t.Cleanup(func() { parityNPMCIRetrySleep = prevSleep })
		return dir, grammar, &sleeps
	}

	t.Run("retry_then_succeed", func(t *testing.T) {
		npmScript := "#!/bin/sh\n" +
			"count=0\n" +
			"[ -f attempts ] && read -r count < attempts\n" +
			"count=$((count + 1))\n" +
			"printf '%d\\n' \"$count\" > attempts\n" +
			"if [ \"$count\" -lt 3 ]; then\n" +
			"  printf '%s' '" + varnish618 + "' >&2\n" +
			"  exit 1\n" +
			"fi\n"
		dir, grammar, sleeps := setup(t, npmScript)
		if err := regenerateParityGrammar(dir, "grammar/src", parityLegacyGeneratorSpec{}); err != nil {
			t.Fatalf("regenerateParityGrammar failed despite attempt 3 succeeding: %v", err)
		}
		gotAttempts, err := os.ReadFile(filepath.Join(dir, "attempts"))
		if err != nil || strings.TrimSpace(string(gotAttempts)) != "3" {
			t.Fatalf("attempts = %q (%v), want 3", gotAttempts, err)
		}
		wantSleeps := []time.Duration{2 * time.Second, 4 * time.Second}
		if !reflect.DeepEqual(*sleeps, wantSleeps) {
			t.Fatalf("sleeps = %v, want %v", *sleeps, wantSleeps)
		}
		if _, err := os.Stat(filepath.Join(grammar, "generated")); err != nil {
			t.Fatalf("generator did not run after npm ci retry succeeded: %v", err)
		}
	})

	t.Run("retry_exhausted", func(t *testing.T) {
		npmScript := "#!/bin/sh\n" +
			"count=0\n" +
			"[ -f attempts ] && read -r count < attempts\n" +
			"count=$((count + 1))\n" +
			"printf '%d\\n' \"$count\" > attempts\n" +
			"printf '%s' '" + varnish618 + "' >&2\n" +
			"exit 1\n"
		dir, grammar, sleeps := setup(t, npmScript)
		err := regenerateParityGrammar(dir, "grammar/src", parityLegacyGeneratorSpec{})
		if err == nil || !strings.Contains(err.Error(), "after 4 attempts") || !strings.Contains(err.Error(), "status: 618") {
			t.Fatalf("regenerateParityGrammar err = %v, want exhausted error mentioning 4 attempts and status 618", err)
		}
		gotAttempts, rerr := os.ReadFile(filepath.Join(dir, "attempts"))
		if rerr != nil || strings.TrimSpace(string(gotAttempts)) != "4" {
			t.Fatalf("attempts = %q (%v), want 4", gotAttempts, rerr)
		}
		wantSleeps := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second}
		if !reflect.DeepEqual(*sleeps, wantSleeps) {
			t.Fatalf("sleeps = %v, want %v", *sleeps, wantSleeps)
		}
		if _, serr := os.Stat(filepath.Join(grammar, "generated")); !os.IsNotExist(serr) {
			t.Fatalf("generator ran after npm ci failed: stat=%v", serr)
		}
	})

	t.Run("non_transient_no_retry", func(t *testing.T) {
		npmScript := "#!/bin/sh\n" +
			"count=0\n" +
			"[ -f attempts ] && read -r count < attempts\n" +
			"count=$((count + 1))\n" +
			"printf '%d\\n' \"$count\" > attempts\n" +
			"printf '%s\\n' 'npm error code EUSAGE: package-lock.json missing' >&2\n" +
			"exit 1\n"
		dir, _, sleeps := setup(t, npmScript)
		err := regenerateParityGrammar(dir, "grammar/src", parityLegacyGeneratorSpec{})
		if err == nil || !strings.Contains(err.Error(), "EUSAGE") {
			t.Fatalf("regenerateParityGrammar err = %v, want EUSAGE error", err)
		}
		gotAttempts, rerr := os.ReadFile(filepath.Join(dir, "attempts"))
		if rerr != nil || strings.TrimSpace(string(gotAttempts)) != "1" {
			t.Fatalf("attempts = %q (%v), want 1 (no retry on non-transient error)", gotAttempts, rerr)
		}
		if len(*sleeps) != 0 {
			t.Fatalf("sleeps = %v, want none", *sleeps)
		}
	})
}
