//go:build docker_parity

package cgoharness

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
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
	for _, sub := range []string{".cache/go-build", "go/pkg/mod"} {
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
		{"symlinked go-build subdir", func(t *testing.T, root string) string {
			t.Helper()
			if err := os.Mkdir(root, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(root, ".cache"), 0755); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(filepath.Dir(root), "elsewhere")
			if err := os.MkdirAll(target, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(root, ".cache", "go-build")); err != nil {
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
				for _, created := range []string{".cache", "go-build"} {
					if _, statErr := os.Stat(filepath.Join(target, created)); !os.IsNotExist(statErr) {
						t.Errorf("prepareDockerCacheHome created %s under symlink target %q (stat err=%v)", created, target, statErr)
					}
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
	var result *parityResult
	// Run in a subtest so runTest's t.Cleanup (docker rm -f) runs when the
	// subtest ends, before t.Run returns; the inspection below then sees
	// cleanup-time invocations as well as build/run/inspect.
	if !t.Run("runTest", func(t *testing.T) {
		result = runner.runTest(t, containerOpts{
			RepoRoot:  "/repo",
			RunRegex:  "^TestParityFreshParse$",
			CacheHome: t.TempDir(),
			Timeout:   10 * time.Second,
		})
	}) {
		return // subtest already failed, e.g. t.Fatalf inside runTest
	}
	if result == nil {
		t.Fatal("runTest returned nil result")
	}
	var runArgs [][]string
	var rmArgs [][]string
	for _, args := range invocations {
		if len(args) == 0 {
			continue
		}
		switch args[0] {
		case "run":
			runArgs = append(runArgs, args)
		case "rm":
			rmArgs = append(rmArgs, args)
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
	if len(rmArgs) != 1 {
		t.Fatalf("runTest recorded %d docker rm invocations, want exactly 1 from t.Cleanup before inspection: %v", len(rmArgs), invocations)
	}
	joinedRun := strings.Join(runArgs[0], " ")
	if !strings.Contains(joinedRun, "--user") {
		t.Errorf("docker run invocation lacks --user: %s", joinedRun)
	}
	if wantUser := fmt.Sprintf("--user %d:%d", os.Getuid(), os.Getgid()); !strings.Contains(joinedRun, wantUser) {
		t.Errorf("docker run invocation lacks %q: %s", wantUser, joinedRun)
	}
}

// TestPrepareDockerCacheHomeNoFollowCreation verifies that creating cache
// subdirectories never traverses a symlinked component: neither an
// intermediate symlink (.cache -> target) nor a final-component symlink
// (.cache/go-build -> target) may cause a directory to be created under
// the symlink target. The old whole-path creation followed the
// intermediate symlink and created target/go-build before the post-check
// rejected the path.
func TestPrepareDockerCacheHomeNoFollowCreation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, root, target string)
	}{
		{"intermediate .cache symlink", func(t *testing.T, root, target string) {
			t.Helper()
			if err := os.Mkdir(root, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(root, ".cache")); err != nil {
				t.Fatal(err)
			}
		}},
		{"final go-build symlink", func(t *testing.T, root, target string) {
			t.Helper()
			if err := os.MkdirAll(filepath.Join(root, ".cache"), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(root, ".cache", "go-build")); err != nil {
				t.Fatal(err)
			}
		}},
		{"intermediate tmp symlink", func(t *testing.T, root, target string) {
			t.Helper()
			if err := os.Mkdir(root, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(root, "tmp")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			root := filepath.Join(parent, "root")
			target := filepath.Join(parent, "target")
			if err := os.Mkdir(target, 0755); err != nil {
				t.Fatal(err)
			}
			tc.setup(t, root, target)
			sub := ".cache/go-build"
			if tc.name == "intermediate tmp symlink" {
				sub = "tmp/inside"
			}
			if err := mkdirAllDockerCacheHomeNoFollow(root, os.Getuid(), []string{sub}); err == nil {
				t.Fatalf("mkdirAllDockerCacheHomeNoFollow(%q, %q) succeeded, want error rejecting symlinked component", root, sub)
			}
			entries, err := os.ReadDir(target)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Errorf("creation under symlink target %q: %v, want empty target", target, entries)
			}
		})
	}
}

// TestDockerParityCacheHomeCreatesOnlyUsedSubdirs verifies
// prepareDockerCacheHome creates the Go cache subdirectories actually
// mounted into the container and no unused tmp subfolder.
func TestDockerParityCacheHomeCreatesOnlyUsedSubdirs(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	root, err := prepareDockerCacheHome(os.Getuid())
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{".cache/go-build", "go/pkg/mod"} {
		info, err := os.Lstat(filepath.Join(root, sub))
		if err != nil {
			t.Errorf("cache subdir %q: %v", sub, err)
			continue
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			t.Errorf("cache subdir %q is not a real directory: mode=%v", sub, info.Mode())
		}
	}
	if _, err := os.Lstat(filepath.Join(root, "tmp")); !os.IsNotExist(err) {
		t.Errorf("cache home has unused tmp subdir (stat err=%v), want IsNotExist", err)
	}
}

// TestDockerParityOrchestratorSourceContracts guards the recorder and
// cache-home creation contracts: every docker invocation except
// runDockerCmd itself must go through the recording runner, and
// cache-home creation (prepareDockerCacheHome in
// docker_orchestrator_test.go delegating to
// mkdirAllDockerCacheHomeNoFollow) must be fd-relative with O_NOFOLLOW
// on Linux (portable os.Lstat version elsewhere) rather than a
// whole-path MkdirAll that follows symlinks.
func TestDockerParityOrchestratorSourceContracts(t *testing.T) {
	raw, err := os.ReadFile("docker_orchestrator_test.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	dockerCallSites, err := countExecDockerCalls("docker_orchestrator_test.go", raw)
	if err != nil {
		t.Fatalf("count exec docker calls in docker_orchestrator_test.go: %v", err)
	}
	if dockerCallSites != 1 {
		t.Errorf("docker_orchestrator_test.go contains %d exec.Command(\"docker\"...)/exec.CommandContext(..., \"docker\"...) call sites, want exactly 1 (inside runDockerCmd)", dockerCallSites)
	}
	start := strings.Index(src, "func prepareDockerCacheHome")
	end := strings.Index(src, "func checkDockerCacheDir")
	if start < 0 || end < 0 || end <= start {
		t.Fatalf("cannot locate prepareDockerCacheHome..checkDockerCacheDir section (start=%d end=%d)", start, end)
	}
	section := src[start:end]
	if !strings.Contains(section, "mkdirAllDockerCacheHomeNoFollow(") {
		t.Errorf("prepareDockerCacheHome does not call mkdirAllDockerCacheHomeNoFollow:\n%s", section)
	}
	if strings.Contains(section, "os.MkdirAll(") {
		t.Errorf("cache-home creation still uses os.MkdirAll( which follows symlinks:\n%s", section)
	}

	linuxRaw, err := os.ReadFile("docker_cache_home_nofollow_linux_test.go")
	if err != nil {
		t.Fatal(err)
	}
	linuxDockerCallSites, err := countExecDockerCalls("docker_cache_home_nofollow_linux_test.go", linuxRaw)
	if err != nil {
		t.Fatalf("count exec docker calls in docker_cache_home_nofollow_linux_test.go: %v", err)
	}
	if linuxDockerCallSites != 0 {
		t.Errorf("docker_cache_home_nofollow_linux_test.go contains %d exec.Command(\"docker\"...)/exec.CommandContext(..., \"docker\"...) call sites, want 0", linuxDockerCallSites)
	}
	linuxSrc := string(linuxRaw)
	if !strings.Contains(linuxSrc, "docker_parity && linux") {
		t.Errorf("docker_cache_home_nofollow_linux_test.go lacks build constraint docker_parity && linux")
	}
	linuxStart := strings.Index(linuxSrc, "func mkdirAllDockerCacheHomeNoFollow")
	if linuxStart < 0 {
		t.Fatalf("cannot locate mkdirAllDockerCacheHomeNoFollow in docker_cache_home_nofollow_linux_test.go")
	}
	linuxSection := linuxSrc[linuxStart:]
	for _, want := range []string{"syscall.Mkdirat", "syscall.Openat", "syscall.O_NOFOLLOW"} {
		if !strings.Contains(linuxSection, want) {
			t.Errorf("linux mkdirAllDockerCacheHomeNoFollow lacks %q:\n%s", want, linuxSection)
		}
	}

	otherRaw, err := os.ReadFile("docker_cache_home_nofollow_other_test.go")
	if err != nil {
		t.Fatal(err)
	}
	otherDockerCallSites, err := countExecDockerCalls("docker_cache_home_nofollow_other_test.go", otherRaw)
	if err != nil {
		t.Fatalf("count exec docker calls in docker_cache_home_nofollow_other_test.go: %v", err)
	}
	if otherDockerCallSites != 0 {
		t.Errorf("docker_cache_home_nofollow_other_test.go contains %d exec.Command(\"docker\"...)/exec.CommandContext(..., \"docker\"...) call sites, want 0", otherDockerCallSites)
	}
	otherSrc := string(otherRaw)
	if !strings.Contains(otherSrc, "docker_parity && !linux") {
		t.Errorf("docker_cache_home_nofollow_other_test.go lacks build constraint docker_parity && !linux")
	}
	otherStart := strings.Index(otherSrc, "func mkdirAllDockerCacheHomeNoFollow")
	if otherStart < 0 {
		t.Fatalf("cannot locate mkdirAllDockerCacheHomeNoFollow in docker_cache_home_nofollow_other_test.go")
	}
	otherSection := otherSrc[otherStart:]
	if !strings.Contains(otherSection, "os.Lstat") {
		t.Errorf("portable mkdirAllDockerCacheHomeNoFollow lacks os.Lstat:\n%s", otherSection)
	}
	if strings.Contains(otherSection, "os.MkdirAll(") {
		t.Errorf("portable mkdirAllDockerCacheHomeNoFollow still uses os.MkdirAll( which follows symlinks:\n%s", otherSection)
	}
}

// countExecDockerCalls counts calls to exec.Command and
// exec.CommandContext whose program argument is the string literal
// "docker". The context argument of CommandContext is not inspected,
// so any context expression counts. Aliased imports, dot imports, a
// stored exec.Command value, and a non-literal program name are not
// counted.
func countExecDockerCalls(filename string, src []byte) (int, error) {
	file, err := parser.ParseFile(token.NewFileSet(), filename, src, 0)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", filename, err)
	}
	count := 0
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		ident, ok := sel.X.(*ast.Ident)
		if !ok || ident.Name != "exec" {
			return true
		}
		var argIndex int
		switch sel.Sel.Name {
		case "Command":
			argIndex = 0
		case "CommandContext":
			argIndex = 1
		default:
			return true
		}
		if len(call.Args) <= argIndex {
			return true
		}
		lit, ok := call.Args[argIndex].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		program, unquoteErr := strconv.Unquote(lit.Value)
		if unquoteErr != nil || program != "docker" {
			return true
		}
		count++
		return true
	})
	return count, nil
}

// TestExecDockerCallCountCheckerSelfTest proves countExecDockerCalls
// counts a call whose program is the literal "docker" for both exec
// builders, whatever context expression or formatting is used, and
// ignores other programs, non-literal program names, calls with too
// few arguments, and text that appears only in a comment.
func TestExecDockerCallCountCheckerSelfTest(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  string
		want int
	}{
		{"Command docker", "package p\nfunc f() { _ = exec.Command(\"docker\", args...) }\n", 1},
		{"CommandContext plain context", "package p\nfunc f() { _ = exec.CommandContext(ctx, \"docker\") }\n", 1},
		{"CommandContext Background call", "package p\nfunc f() { _ = exec.CommandContext(context.Background(), \"docker\") }\n", 1},
		{"CommandContext selector context", "package p\nfunc f() { _ = exec.CommandContext(r.ctx, \"docker\") }\n", 1},
		{"CommandContext renamed context odd spacing", "package p\nfunc f() { _ = exec.CommandContext(\n\t\tmyCtx,\n\t\t\"docker\",\n\t) }\n", 1},
		{"Command other program", "package p\nfunc f() { _ = exec.Command(\"git\", \"status\") }\n", 0},
		{"CommandContext other program", "package p\nfunc f() { _ = exec.CommandContext(ctx, \"podman\") }\n", 0},
		{"CommandContext non-literal program", "package p\nfunc f() { _ = exec.CommandContext(ctx, prog) }\n", 0},
		{"Command concatenated program", "package p\nfunc f() { _ = exec.Command(\"doc\"+\"ker\") }\n", 0},
		{"Command no program argument", "package p\nfunc f() { _ = exec.Command(); _ = exec.CommandContext(ctx) }\n", 0},
		{"pattern only in comment", "package p\n// exec.Command(\"docker\")\nfunc f() {}\n", 0},
		{"combined docker calls", "package p\nfunc f() { _ = exec.Command(\"docker\", args...); _ = exec.CommandContext(ctx, \"docker\"); _ = exec.CommandContext(context.Background(), \"docker\"); _ = exec.CommandContext(r.ctx, \"docker\"); _ = exec.Command(\"git\", \"status\") }\n", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := countExecDockerCalls(tc.name+".go", []byte(tc.src))
			if err != nil {
				t.Fatalf("countExecDockerCalls(%q) error: %v", tc.name, err)
			}
			if got != tc.want {
				t.Errorf("countExecDockerCalls(%q) = %d, want %d", tc.name, got, tc.want)
			}
		})
	}
	if _, err := countExecDockerCalls("bad.go", []byte("package p\nfunc f( {\n")); err == nil {
		t.Fatal("countExecDockerCalls(malformed source) succeeded, want parse error")
	}
}
