package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const corpusCommandTimeout = 2 * time.Minute

const corpusCommandWaitDelay = 10 * time.Second

func corpusCommand(t *testing.T, timeout time.Duration, name string, args ...string) *exec.Cmd {
	t.Helper()
	cmd, _ := corpusCommandWithWaitDelay(t, timeout, corpusCommandWaitDelay, name, args...)
	return cmd
}

func corpusCommandWithWaitDelay(t *testing.T, timeout, waitDelay time.Duration, name string, args ...string) (*exec.Cmd, context.Context) {
	t.Helper()
	return corpusCommandWithProcessGroupOption(t, timeout, waitDelay, true, name, args...)
}

// corpusCommandWithWaitDelayWithoutProcessGroup leaves the process-group
// kill off, so only WaitDelay bounds the wait for a grandchild that
// holds the output pipe after the direct child is killed.
func corpusCommandWithWaitDelayWithoutProcessGroup(t *testing.T, timeout, waitDelay time.Duration, name string, args ...string) (*exec.Cmd, context.Context) {
	t.Helper()
	return corpusCommandWithProcessGroupOption(t, timeout, waitDelay, false, name, args...)
}

func corpusCommandWithProcessGroupOption(t *testing.T, timeout, waitDelay time.Duration, useProcessGroup bool, name string, args ...string) (*exec.Cmd, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, name, args...)
	if useProcessGroup {
		configureCorpusCommandProcessGroup(cmd)
	}
	cmd.WaitDelay = waitDelay
	return cmd, ctx
}

func buildCorpusBinary(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "build_real_corpus")
	cmd := corpusCommand(t, corpusCommandTimeout, "go", "build", "-buildvcs=false", "-o", out, ".")
	data, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build: %v\n%s", err, data)
	}
	return out
}

func seedFailedDefaultRefresh(t *testing.T) (outDir, lockPath, tmpDir, oldContent, oldHash string) {
	t.Helper()
	dir := t.TempDir()
	outDir = filepath.Join(dir, "out")
	oldContent = "old go content\n"
	mustWriteText(t, filepath.Join(outDir, "go", "old.go"), oldContent)
	sum := sha256.Sum256([]byte(oldContent))
	oldHash = hex.EncodeToString(sum[:])
	manifest := corpusManifest{
		Languages: []string{"go"},
		Entries: []corpusManifestEntry{{
			Language: "go", Bucket: "small", Bytes: int64(len(oldContent)), SHA256: oldHash,
			SourcePath: "old.go", OutputPath: filepath.Join(outDir, "go", "old.go"),
		}},
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	mustWriteText(t, filepath.Join(outDir, "manifest.json"), string(data))
	lockPath = filepath.Join(dir, "languages.lock")
	mustWriteText(t, lockPath, "go "+filepath.Join(dir, "no-such-repo")+" "+strings.Repeat("0", 40)+"\n")
	tmpDir = filepath.Join(dir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return outDir, lockPath, tmpDir, oldContent, oldHash
}

func runCorpusBinaryDefaultRefresh(t *testing.T, bin, outDir, lockPath, tmpDir string) int {
	t.Helper()
	cmd := corpusCommand(t, corpusCommandTimeout, bin, "-lock", lockPath, "-langs", "go", "-out", outDir)
	cmd.Env = append(os.Environ(), "TMPDIR="+tmpDir)
	out, err := cmd.CombinedOutput()
	t.Logf("binary output:\n%s", out)
	if err == nil {
		return 0
	}
	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("run binary: %v", err)
	}
	return exitErr.ExitCode()
}

// Default-mode refresh (no -merge-existing) that fails must preserve the
// previous manifest entries for the failed language.
func TestDefaultRefreshFailurePreservesExistingManifest(t *testing.T) {
	bin := buildCorpusBinary(t)
	outDir, lockPath, tmpDir, oldContent, oldHash := seedFailedDefaultRefresh(t)
	if code := runCorpusBinaryDefaultRefresh(t, bin, outDir, lockPath, tmpDir); code == 0 {
		t.Fatal("default refresh with bogus checkout succeeded")
	}
	data, err := os.ReadFile(filepath.Join(outDir, "go", "old.go"))
	if err != nil || string(data) != oldContent {
		t.Fatalf("previous generation changed: %q %v", data, err)
	}
	manifestData, err := os.ReadFile(filepath.Join(outDir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest corpusManifest
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.Entries) != 1 || manifest.Entries[0].Language != "go" || manifest.Entries[0].SHA256 != oldHash {
		t.Fatalf("failed default refresh discarded previous manifest entries: %#v", manifest.Entries)
	}
}

// A failed refresh must clean up its automatic temporary work directory.
func TestFailedRefreshCleansTemporaryWorkDir(t *testing.T) {
	bin := buildCorpusBinary(t)
	outDir, lockPath, tmpDir, _, _ := seedFailedDefaultRefresh(t)
	if code := runCorpusBinaryDefaultRefresh(t, bin, outDir, lockPath, tmpDir); code == 0 {
		t.Fatal("default refresh with bogus checkout succeeded")
	}
	leftovers, err := filepath.Glob(filepath.Join(tmpDir, "gotreesitter-real-corpus-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("failed refresh leaked temporary work dirs: %v", leftovers)
	}
}

func refreshSource(t *testing.T, lock string) (string, string) {
	src := t.TempDir()
	gitRun(t, src, "init")
	mustWriteSizedText(t, filepath.Join(src, "examples", "new.go"), 900)
	head := commitTestRepo(t, src, "new")
	mustWriteText(t, lock, "go "+src+" "+head+"\n")
	return src, head
}

func readRefreshManifest(t *testing.T, out string) corpusManifest {
	data, err := os.ReadFile(filepath.Join(out, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m corpusManifest
	if err = json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestCorruptRefresh(t *testing.T) {
	bin := buildCorpusBinary(t)
	out, lock, tmp, _, _ := seedFailedDefaultRefresh(t)
	refreshSource(t, lock)
	mustWriteText(t, filepath.Join(out, "manifest.json"), "{")
	t.Setenv("GTS_PARITY_REPO_CACHE", "")
	cmd := corpusCommand(t, corpusCommandTimeout, bin, "-lock", lock, "-langs", "go", "-out", out, "-merge-existing")
	if data, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(data), "load existing manifest") {
		t.Fatalf("merge %s %v", data, err)
	}
	if code := runCorpusBinaryDefaultRefresh(t, bin, out, lock, tmp); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if m := readRefreshManifest(t, out); len(m.Entries) != 1 || m.Entries[0].SourcePath != "examples/new.go" {
		t.Fatalf("entries %+v", m.Entries)
	}
}

func TestMaterializationRefresh(t *testing.T) {
	bin := buildCorpusBinary(t)
	out, lock, work, old, hash := seedFailedDefaultRefresh(t)
	src, head := refreshSource(t, lock)
	repo := filepath.Join(work, "repos", safeName("go-"+shortCommit(head)))
	if err := checkoutRepoAtCommit(src, head, repo); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "update-index", "--skip-worktree", "examples/new.go")
	mustWriteText(t, filepath.Join(repo, "examples", "new.go"), strings.Repeat("changed\n", 100))
	if status := gitOutputTest(t, repo, "status", "--porcelain"); status != "" {
		t.Fatal(status)
	}
	cmd := corpusCommand(t, corpusCommandTimeout, bin, "-lock", lock, "-langs", "go", "-out", out, "-work-dir", work, "-repo-cache", "")
	data, err := cmd.CombinedOutput()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 2 || !strings.Contains(string(data), `materialize "go" failed`) || !strings.Contains(string(data), "examples/new.go") {
		t.Fatalf("%v %s", err, data)
	}
	if got, err := os.ReadFile(filepath.Join(out, "go", "old.go")); err != nil || string(got) != old {
		t.Fatalf("old generation %q %v", got, err)
	}
	if m := readRefreshManifest(t, out); len(m.Entries) != 1 || m.Entries[0].SHA256 != hash || m.Entries[0].SourcePath != "old.go" {
		t.Fatalf("entries %+v", m.Entries)
	}
}

func requireDeadlineKilledSleeper(t *testing.T, err error, ctx context.Context) {
	t.Helper()
	if err == nil {
		t.Fatal("hung sleeper exited successfully; deadline did not kill it")
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("sleeper did not start: %v (context: %v)", err, ctx.Err())
	}
	if ctxErr := ctx.Err(); !errors.Is(ctxErr, context.DeadlineExceeded) {
		t.Fatalf("sleeper did not start or deadline did not act: context error = %v, want %v: %v", ctxErr, context.DeadlineExceeded, err)
	}
	ws, ok := exitErr.Sys().(syscall.WaitStatus)
	if !ok || !ws.Signaled() {
		t.Fatalf("sleeper did not start or was not killed by a signal: err=%v sys=%#v", err, exitErr.Sys())
	}
}

func TestCorpusCommandDeadlineKillsHungProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sleeper is a shell script")
	}
	sleeper := filepath.Join(t.TempDir(), "sleeper.sh")
	if err := os.WriteFile(sleeper, []byte("#!/bin/sh\nexec sleep 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	cmd, ctx := corpusCommandWithWaitDelay(t, 500*time.Millisecond, corpusCommandWaitDelay, sleeper)
	_, err := cmd.CombinedOutput()
	requireDeadlineKilledSleeper(t, err, ctx)
	if elapsed := time.Since(start); elapsed >= 2*time.Second {
		t.Fatalf("hung sleeper ran for %v; deadline did not kill it promptly: %v", elapsed, err)
	}
}

func TestCorpusCommandDeadlineStopsWaitingForGrandchild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sleeper is a shell script")
	}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")
	sleeper := filepath.Join(dir, "sleeper.sh")
	// Sleep runs in the background, so it is a grandchild that inherits
	// the output pipe and records its pid for cleanup. The process-group
	// kill is left off here, so the grandchild survives the direct child
	// being killed and only WaitDelay ends the wait.
	script := "#!/bin/sh\nsleep 5 &\necho $! > \"$1\"\nwait\n"
	if err := os.WriteFile(sleeper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	cmd, ctx := corpusCommandWithWaitDelayWithoutProcessGroup(t, 500*time.Millisecond, 200*time.Millisecond, sleeper, pidFile)
	_, err := cmd.CombinedOutput()
	requireDeadlineKilledSleeper(t, err, ctx)
	if elapsed := time.Since(start); elapsed >= 2*time.Second {
		t.Fatalf("command waited %v for grandchild holding output pipe; WaitDelay did not stop waiting: %v", elapsed, err)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("grandchild pid file: %v (test did not prove the grandchild started)", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 1 {
		t.Fatalf("bad grandchild pid %q: %v", data, err)
	}
	t.Cleanup(func() {
		if corpusProcessAlive(pid) {
			corpusKillProcess(pid)
		}
	})
	if !corpusProcessAlive(pid) {
		t.Fatalf("grandchild %d did not survive the direct child kill; WaitDelay was not what ended the wait", pid)
	}
}

func TestCorpusCommandDeadlineKillsGrandchildProcessGroup(t *testing.T) {
	if !corpusProcessGroupsSupported {
		t.Skip("process groups are not supported on this platform; sleeper is a shell script")
	}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")
	sleeper := filepath.Join(dir, "sleeper.sh")
	script := "#!/bin/sh\nsleep 30 &\necho $! > \"$1\"\nwait\n"
	if err := os.WriteFile(sleeper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd, ctx := corpusCommandWithWaitDelay(t, 500*time.Millisecond, 200*time.Millisecond, sleeper, pidFile)
	_, err := cmd.CombinedOutput()
	requireDeadlineKilledSleeper(t, err, ctx)
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("grandchild pid file: %v (test did not prove the grandchild started)", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 1 {
		t.Fatalf("bad grandchild pid %q: %v", data, err)
	}
	t.Cleanup(func() {
		if corpusProcessAlive(pid) {
			corpusKillProcess(pid)
		}
	})
	deadline := time.Now().Add(2 * time.Second)
	for corpusProcessAlive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("grandchild %d still alive after deadline; process group was not killed", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
