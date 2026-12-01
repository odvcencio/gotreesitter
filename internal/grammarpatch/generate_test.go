package grammarpatch

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRegeneratePinnedGenerator(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX shell")
	}
	for _, version := range []string{"0.24.7", "0.26.5"} {
		t.Run(version, func(t *testing.T) {
			dir := t.TempDir()
			grammarDir := filepath.Join(dir, "grammar")
			if err := os.Mkdir(grammarDir, 0755); err != nil {
				t.Fatal(err)
			}
			script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo tree-sitter " + version + "; exit; fi\n[ \"$1\" = generate ] || exit 1\nprintf generated > parser.marker\n"
			if err := os.WriteFile(filepath.Join(dir, "tree-sitter"), []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir)
			err := Regenerate(dir, "grammar/src", Spec{GeneratorVersion: "0.24.7"})
			if version != "0.24.7" {
				if err == nil || !strings.Contains(err.Error(), "0.24.7 required") {
					t.Fatalf("wrong-version error = %v", err)
				}
				if _, err := os.Stat(filepath.Join(grammarDir, "parser.marker")); !os.IsNotExist(err) {
					t.Fatal("wrong generator was executed")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(grammarDir, "parser.marker")); err != nil {
				t.Fatal("generator did not run in grammar directory:", err)
			}
		})
	}
}

func TestRegeneratePinnedCLIJSONMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX shell")
	}
	cliRoot := t.TempDir()
	binDir := filepath.Join(cliRoot, "0.27.1", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = --version ]; then echo tree-sitter 0.27.1; exit 0; fi\n" +
		"[ \"$1\" = generate ] && [ \"$2\" = --abi ] && [ \"$3\" = 15 ] && [ \"$4\" = -o ] || exit 1\n" +
		"printf '%s\\n' \"$6\" > \"$5/parser.marker\"\n"
	if err := os.WriteFile(filepath.Join(binDir, "tree-sitter"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	prevRoot := pinnedGeneratorRoot
	pinnedGeneratorRoot = cliRoot
	t.Cleanup(func() { pinnedGeneratorRoot = prevRoot })

	repoDir := t.TempDir()
	srcDir := filepath.Join(repoDir, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "grammar.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Regenerate(repoDir, "src", Spec{
		RegenerateParser: true,
		GeneratorVersion: "0.27.1",
		GenerateFromJSON: true,
	}); err != nil {
		t.Fatalf("Regenerate JSON mode failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(srcDir, "parser.marker"))
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(srcDir, "grammar.json"); strings.TrimSpace(string(got)) != want {
		t.Fatalf("grammar.json arg = %q, want %q", strings.TrimSpace(string(got)), want)
	}
}

func TestRegenerateGrammarOwnedGenerator(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX shell")
	}
	dir := t.TempDir()
	generatorDir := filepath.Join(dir, "node_modules", ".bin")
	if err := os.MkdirAll(generatorDir, 0755); err != nil {
		t.Fatal(err)
	}
	grammarDir := filepath.Join(dir, "typescript")
	if err := os.Mkdir(grammarDir, 0755); err != nil {
		t.Fatal(err)
	}
	scripts := map[string]string{
		filepath.Join(dir, "npm"):                  "#!/bin/sh\n[ \"$1\" = ci ] || exit 1\nprintf installed > install.marker\n",
		filepath.Join(generatorDir, "tree-sitter"): "#!/bin/sh\n[ \"$1\" = generate ] || exit 1\n[ -f ../install.marker ] || exit 1\nprintf generated > parser.marker\n",
	}
	for path, script := range scripts {
		if err := os.WriteFile(path, []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	if err := Regenerate(dir, "typescript/src", Spec{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(grammarDir, "parser.marker")); err != nil {
		t.Fatal("grammar-owned generator did not run:", err)
	}
}

func TestRegenerateNPMCITransientRetry(t *testing.T) {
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
		generatorDir := filepath.Join(dir, "node_modules", ".bin")
		if err := os.MkdirAll(generatorDir, 0o755); err != nil {
			t.Fatal(err)
		}
		grammarDir := filepath.Join(dir, "typescript")
		if err := os.Mkdir(grammarDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for path, body := range map[string]string{
			filepath.Join(dir, "npm"):                  npmBody,
			filepath.Join(generatorDir, "tree-sitter"): "#!/bin/sh\n[ \"$1\" = generate ] || exit 1\nprintf generated > parser.marker\n",
		} {
			if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("PATH", dir)
		var sleeps []time.Duration
		prevSleep := npmCIRetrySleep
		npmCIRetrySleep = func(d time.Duration) { sleeps = append(sleeps, d) }
		t.Cleanup(func() { npmCIRetrySleep = prevSleep })
		return dir, grammarDir, &sleeps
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
		dir, grammarDir, sleeps := setup(t, npmScript)
		if err := Regenerate(dir, "typescript/src", Spec{}); err != nil {
			t.Fatalf("Regenerate failed despite attempt 3 succeeding: %v", err)
		}
		gotAttempts, err := os.ReadFile(filepath.Join(dir, "attempts"))
		if err != nil || strings.TrimSpace(string(gotAttempts)) != "3" {
			t.Fatalf("attempts = %q (%v), want 3", gotAttempts, err)
		}
		wantSleeps := []time.Duration{2 * time.Second, 4 * time.Second}
		if !reflect.DeepEqual(*sleeps, wantSleeps) {
			t.Fatalf("sleeps = %v, want %v", *sleeps, wantSleeps)
		}
		if _, err := os.Stat(filepath.Join(grammarDir, "parser.marker")); err != nil {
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
		dir, grammarDir, sleeps := setup(t, npmScript)
		err := Regenerate(dir, "typescript/src", Spec{})
		if err == nil || !strings.Contains(err.Error(), "after 4 attempts") || !strings.Contains(err.Error(), "status: 618") {
			t.Fatalf("Regenerate err = %v, want exhausted error mentioning 4 attempts and status 618", err)
		}
		gotAttempts, rerr := os.ReadFile(filepath.Join(dir, "attempts"))
		if rerr != nil || strings.TrimSpace(string(gotAttempts)) != "4" {
			t.Fatalf("attempts = %q (%v), want 4", gotAttempts, rerr)
		}
		wantSleeps := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second}
		if !reflect.DeepEqual(*sleeps, wantSleeps) {
			t.Fatalf("sleeps = %v, want %v", *sleeps, wantSleeps)
		}
		if _, serr := os.Stat(filepath.Join(grammarDir, "parser.marker")); !os.IsNotExist(serr) {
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
		err := Regenerate(dir, "typescript/src", Spec{})
		if err == nil || !strings.Contains(err.Error(), "EUSAGE") {
			t.Fatalf("Regenerate err = %v, want EUSAGE error", err)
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

func TestRegeneratePinnedGeneratorFromRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX shell")
	}
	dir := t.TempDir()
	grammarDir := filepath.Join(dir, "grammar")
	if err := os.Mkdir(grammarDir, 0755); err != nil {
		t.Fatal(err)
	}
	// Put a wrong version on PATH so Regenerate must resolve the pinned CLI under PARITY_TREE_SITTER_ROOT.
	wrongScript := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo tree-sitter 0.24.7; exit; fi\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "tree-sitter"), []byte(wrongScript), 0755); err != nil {
		t.Fatal(err)
	}
	cliRoot := filepath.Join(dir, "cli-root")
	pinnedDir := filepath.Join(cliRoot, "0.27.1", "bin")
	if err := os.MkdirAll(pinnedDir, 0755); err != nil {
		t.Fatal(err)
	}
	pinnedScript := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo tree-sitter 0.27.1; exit; fi\n[ \"$1\" = generate ] || exit 1\nprintf pinned > parser.marker\n"
	if err := os.WriteFile(filepath.Join(pinnedDir, "tree-sitter"), []byte(pinnedScript), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	prevRoot := pinnedGeneratorRoot
	pinnedGeneratorRoot = cliRoot
	t.Cleanup(func() { pinnedGeneratorRoot = prevRoot })
	if err := Regenerate(dir, "grammar/src", Spec{GeneratorVersion: "0.27.1"}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(grammarDir, "parser.marker"))
	if err != nil || string(got) != "pinned" {
		t.Fatalf("marker = %q (%v), want pinned", got, err)
	}
}

func TestRegeneratePinnedCLIWithInstallDependencies(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX shell")
	}
	dir := t.TempDir()
	grammarDir := filepath.Join(dir, "typescript")
	if err := os.Mkdir(grammarDir, 0o755); err != nil {
		t.Fatal(err)
	}
	npmScript := "#!/bin/sh\n" +
		"[ \"$1\" = ci ] && [ \"$2\" = --ignore-scripts ] || exit 1\n" +
		"printf installed > install.marker\n"
	if err := os.WriteFile(filepath.Join(dir, "npm"), []byte(npmScript), 0o755); err != nil {
		t.Fatal(err)
	}
	cliRoot := filepath.Join(dir, "cli-root")
	pinnedDir := filepath.Join(cliRoot, "0.27.1", "bin")
	if err := os.MkdirAll(pinnedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pinnedScript := "#!/bin/sh\n" +
		"if [ \"$1\" = --version ]; then echo tree-sitter 0.27.1; exit 0; fi\n" +
		"[ \"$1\" = generate ] || exit 1\n" +
		"[ -f ../install.marker ] || exit 1\n" +
		"printf pinned-with-deps > parser.marker\n"
	if err := os.WriteFile(filepath.Join(pinnedDir, "tree-sitter"), []byte(pinnedScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	prevRoot := pinnedGeneratorRoot
	pinnedGeneratorRoot = cliRoot
	t.Cleanup(func() { pinnedGeneratorRoot = prevRoot })

	if err := Regenerate(dir, "typescript/src", Spec{
		RegenerateParser:    true,
		GeneratorVersion:    "0.27.1",
		InstallDependencies: true,
	}); err != nil {
		t.Fatalf("Regenerate with InstallDependencies failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(grammarDir, "parser.marker"))
	if err != nil || string(got) != "pinned-with-deps" {
		t.Fatalf("marker = %q (%v), want pinned-with-deps", got, err)
	}
}
