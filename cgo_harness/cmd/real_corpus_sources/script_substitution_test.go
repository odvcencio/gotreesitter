package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A script generated for a genuine checkout must reject the destination if
// it is replaced by a symlink to another repository between generation and
// execution, and must leave that other repository unchanged.
func TestGeneratedScriptRejectsSymlinkSubstitution(t *testing.T) {
	setup := func(t *testing.T) (root, checkout, upstream, branch, head2 string) {
		t.Helper()
		upstream = filepath.Join(t.TempDir(), "upstream")
		initTestRepo(t, upstream)
		writeTestFile(t, filepath.Join(upstream, "file.txt"), "one\n")
		head1 := commitTestRepo(t, upstream, "one")
		writeTestFile(t, filepath.Join(upstream, "file.txt"), "two\n")
		head2 = commitTestRepo(t, upstream, "two")
		branch = gitRun(t, upstream, "symbolic-ref", "--short", "HEAD")

		root = filepath.Join(t.TempDir(), "corpus_sources")
		checkout = filepath.Join(root, "go")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		gitRun(t, "", "clone", upstream, checkout)
		gitRun(t, checkout, "checkout", "--detach", head1)
		return root, checkout, upstream, branch, head2
	}
	planScript := func(t *testing.T, root, upstream, branch string) string {
		t.Helper()
		entries := map[string]lockEntry{
			"go": {Name: "go", RepoURL: upstream, Commit: branch},
		}
		plan := buildPlan("languages.lock", root, entries, []string{"go"}, true, false)
		status := plan.Languages[0]
		if status.Error != "" || !status.NeedsFetch {
			t.Fatalf("expected fetchable genuine checkout: %+v", status)
		}
		if !strings.Contains(status.Command, "fetch --depth=1 origin") {
			t.Fatalf("expected fetch command: %s", status.Command)
		}
		scriptPath := filepath.Join(t.TempDir(), "apply.sh")
		if err := writeScript(scriptPath, plan.Languages); err != nil {
			t.Fatal(err)
		}
		return scriptPath
	}
	runScript := func(t *testing.T, scriptPath string) error {
		t.Helper()
		cmd := exec.Command("bash", scriptPath)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Logf("script output: %s", out)
		}
		return err
	}

	t.Run("genuine checkout still fetches", func(t *testing.T) {
		root, checkout, upstream, branch, head2 := setup(t)
		scriptPath := planScript(t, root, upstream, branch)
		if err := runScript(t, scriptPath); err != nil {
			t.Fatalf("generated script failed for genuine checkout: %v", err)
		}
		if got := gitRun(t, checkout, "rev-parse", "HEAD"); got != head2 {
			t.Fatalf("genuine checkout HEAD = %s, want %s", got, head2)
		}
	})

	t.Run("symlink substitution rejected and outside repo unchanged", func(t *testing.T) {
		root, checkout, upstream, branch, _ := setup(t)
		scriptPath := planScript(t, root, upstream, branch)

		outside := filepath.Join(t.TempDir(), "outside")
		initTestRepo(t, outside)
		writeTestFile(t, filepath.Join(outside, "file.txt"), "outside\n")
		commitTestRepo(t, outside, "outside")
		gitRun(t, outside, "remote", "add", "origin", upstream)
		headBefore := gitRun(t, outside, "rev-parse", "HEAD")
		originBefore := gitRun(t, outside, "remote", "get-url", "origin")

		if err := os.RemoveAll(checkout); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, checkout); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		if err := runScript(t, scriptPath); err == nil {
			t.Fatal("generated script succeeded after symlink substitution")
		}
		if got := gitRun(t, outside, "rev-parse", "HEAD"); got != headBefore {
			t.Fatalf("outside repo HEAD mutated: %s -> %s", headBefore, got)
		}
		if got := gitRun(t, outside, "remote", "get-url", "origin"); got != originBefore {
			t.Fatalf("outside repo origin mutated: %s -> %s", originBefore, got)
		}
		if _, err := os.Stat(filepath.Join(outside, ".git", "FETCH_HEAD")); !os.IsNotExist(err) {
			t.Fatalf("outside repo received fetch side effects (FETCH_HEAD stat err=%v)", err)
		}
	})
}
