//go:build docker_parity

package cgoharness

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestDockerParityNoRepositoryWideOwnershipRepair guards the removal of the
// old find/chown repair pipeline: the primary container runs as the host
// identity and its only writable mounts are the checkout itself and the
// exclusively scoped cache home, so no recursive ownership pass over the
// repository is needed or generated.
func TestDockerParityNoRepositoryWideOwnershipRepair(t *testing.T) {
	opts := containerOpts{
		RepoRoot:  "/repo",
		RunRegex:  "^TestParityFreshParse$",
		CacheHome: "/host-cache",
	}
	args := buildDockerRunArgs("parity-test-1", "img", opts, 1000, 1001, nil)
	joined := strings.Join(args, " ")
	for _, notWant := range []string{"chown", "find /workspace", "GTS_HOST_UID", "GTS_HOST_GID", "/root/.cache"} {
		if strings.Contains(joined, notWant) {
			t.Errorf("docker run args contain %q: %s", notWant, joined)
		}
	}
	if got := strings.Count(joined, ":/workspace"); got != 1 {
		t.Errorf("docker run args mount repo %d times, want 1: %s", got, joined)
	}

	cacheHome, err := prepareDockerCacheHome(os.Getuid())
	if err != nil {
		t.Fatal(err)
	}
	checkCacheDir := func(path string) {
		t.Helper()
		info, err := os.Lstat(path)
		if err != nil {
			t.Errorf("cache dir %q: %v", path, err)
			return
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			t.Errorf("cache dir %q is not a real directory: mode=%v", path, info.Mode())
			return
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			t.Errorf("cache dir %q: cannot determine owner", path)
			return
		}
		if int(st.Uid) != os.Getuid() {
			t.Errorf("cache dir %q owned by uid %d, want %d", path, st.Uid, os.Getuid())
		}
		if info.Mode().Perm()&0o022 != 0 {
			t.Errorf("cache dir %q has group/world-writable mode %v", path, info.Mode().Perm())
		}
	}
	checkCacheDir(cacheHome)
	for _, sub := range []string{".cache/go-build", "go/pkg/mod", "tmp"} {
		checkCacheDir(filepath.Join(cacheHome, sub))
	}
}

// TestDockerParityCacheHomeRejectsUntrustedRoot verifies that a pre-created
// cache home root is not trusted blindly: a group/world-writable root and
// symlinked roots/subdirectories must be rejected instead of reused.
func TestDockerParityCacheHomeRejectsUntrustedRoot(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, root string) string
	}{
		{"group/world-writable root", func(t *testing.T, root string) string {
			t.Helper()
			if err := os.Mkdir(root, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(root, 0777); err != nil {
				t.Fatal(err)
			}
			return ""
		}},
		{"symlinked root", func(t *testing.T, root string) string {
			t.Helper()
			target := filepath.Join(filepath.Dir(root), "elsewhere")
			if err := os.MkdirAll(target, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, root); err != nil {
				t.Fatal(err)
			}
			return target
		}},
		{"symlinked tmp subdir", func(t *testing.T, root string) string {
			t.Helper()
			if err := os.Mkdir(root, 0700); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(filepath.Dir(root), "elsewhere")
			if err := os.MkdirAll(target, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(root, "tmp")); err != nil {
				t.Fatal(err)
			}
			return target
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TMPDIR", t.TempDir())
			root := filepath.Join(os.TempDir(), fmt.Sprintf("gotreesitter-docker-home-%d", os.Getuid()))
			target := tc.setup(t, root)
			got, err := prepareDockerCacheHome(os.Getuid())
			if err == nil {
				t.Fatalf("prepareDockerCacheHome(%q) = %q, nil; want error rejecting untrusted cache home", root, got)
			}
			if target != "" {
				if _, statErr := os.Stat(filepath.Join(target, "tmp")); !os.IsNotExist(statErr) {
					t.Errorf("prepareDockerCacheHome created tmp under symlink target %q (stat err=%v)", target, statErr)
				}
			}
		})
	}
}

// TestDockerParityRunTestSingleContainerNoOwnershipRepair exercises runTest
// itself (not just buildDockerRunArgs) through a recording command runner:
// exactly one `docker run` may be started, it must carry --user, and no
// invocation may contain a chown / find /workspace ownership repair. A
// second repair container re-added to runTest would fail this test.
func TestDockerParityRunTestSingleContainerNoOwnershipRepair(t *testing.T) {
	var invocations [][]string
	runner := &dockerParityRunner{
		execDocker: func(args ...string) (string, string, error) {
			invocations = append(invocations, append([]string(nil), args...))
			if len(args) > 0 && args[0] == "inspect" {
				return "false\n", "", nil
			}
			return "", "", nil
		},
	}
	result := runner.runTest(t, containerOpts{
		RepoRoot:  "/repo",
		RunRegex:  "^TestParityFreshParse$",
		CacheHome: t.TempDir(),
		Timeout:   10 * time.Second,
	})
	if result == nil {
		t.Fatal("runTest returned nil result")
	}
	var runArgs [][]string
	for _, args := range invocations {
		if len(args) == 0 {
			continue
		}
		switch args[0] {
		case "run":
			runArgs = append(runArgs, args)
		case "exec", "create", "start":
			t.Errorf("unexpected docker %q invocation: %v", args[0], args)
		}
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "chown") || strings.Contains(joined, "find /workspace") {
			t.Errorf("docker invocation contains ownership repair: %s", joined)
		}
	}
	if len(runArgs) != 1 {
		t.Fatalf("runTest recorded %d docker run invocations, want exactly 1: %v", len(runArgs), invocations)
	}
	joinedRun := strings.Join(runArgs[0], " ")
	if !strings.Contains(joinedRun, "--user") {
		t.Errorf("docker run invocation lacks --user: %s", joinedRun)
	}
	if wantUser := fmt.Sprintf("--user %d:%d", os.Getuid(), os.Getgid()); !strings.Contains(joinedRun, wantUser) {
		t.Errorf("docker run invocation lacks %q: %s", wantUser, joinedRun)
	}
}
