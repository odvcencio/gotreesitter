//go:build docker_parity

package cgoharness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter/grammars"
)

// dockerExecFunc runs a docker CLI invocation and returns its captured
// stdout and stderr. Tests may inject a recorder through
// dockerParityRunner.execDocker; nil means run the real docker CLI.
type dockerExecFunc func(args ...string) (stdout string, stderr string, err error)

// dockerParityRunner wraps Docker CLI calls via os/exec for running parity
// tests inside the cgo-harness container. No testcontainers dependency — only
// stdlib os/exec.
type dockerParityRunner struct {
	imageOnce  sync.Once
	imageTag   string
	imageErr   error
	execDocker dockerExecFunc
}

// runDockerCmd routes every runner docker invocation (build, run, inspect,
// rm) through execDocker when set, so tests can record each argv runTest
// would execute without a docker daemon.
func (r *dockerParityRunner) runDockerCmd(args ...string) (string, string, error) {
	if r.execDocker != nil {
		return r.execDocker(args...)
	}
	cmd := exec.Command("docker", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

var defaultRunner = &dockerParityRunner{}

const defaultImageTag = "gotreesitter/cgo-harness:go1.25-local"

// dockerContainerHome is the in-container HOME mounted from a host-owned
// cache directory so the host-uid container can write Go caches.
const dockerContainerHome = "/tmp/gotreesitter-home"

// dockerContainerTmpDir is a container-local temp dir for TMPDIR/GOTMPDIR.
// It is deliberately not under dockerContainerHome: that path is backed by
// a host bind mount, and a noexec host /tmp must not break `go test` inside
// the container.
const dockerContainerTmpDir = "/tmp"

// buildImage runs `docker build` once per test binary invocation and returns
// the image tag. Subsequent calls return the cached result.
func (r *dockerParityRunner) buildImage(t *testing.T) string {
	t.Helper()
	r.imageOnce.Do(func() {
		repoRoot := detectRepoRoot(t)
		dockerfilePath := filepath.Join(repoRoot, "cgo_harness", "docker", "Dockerfile")

		if _, err := os.Stat(dockerfilePath); err != nil {
			r.imageErr = fmt.Errorf("Dockerfile not found at %s: %w", dockerfilePath, err)
			return
		}

		t.Logf("building Docker image %s ...", defaultImageTag)
		stdout, stderr, err := r.runDockerCmd("build",
			"-t", defaultImageTag,
			"-f", dockerfilePath,
			repoRoot,
		)
		if stdout != "" {
			fmt.Fprint(os.Stderr, stdout) // stream build output for visibility
		}
		if err != nil {
			r.imageErr = fmt.Errorf("docker build failed: %w\nstderr: %s", err, stderr)
			return
		}
		r.imageTag = defaultImageTag
	})
	if r.imageErr != nil {
		t.Fatalf("docker image build: %v", r.imageErr)
	}
	return r.imageTag
}

// containerOpts configures a single container run.
type containerOpts struct {
	RepoRoot  string            // default: auto-detect via filepath.Abs("..")
	RunRegex  string            // -run pattern passed to go test
	EnvVars   map[string]string // extra env vars to pass into the container
	Memory    string            // default "8g"
	CPUs      string            // default "4"
	Timeout   time.Duration     // default 600s
	CacheHome string            // host dir mounted at dockerContainerHome; empty = container tmpfs
}

func (o *containerOpts) applyDefaults(t *testing.T) {
	t.Helper()
	if o.RepoRoot == "" {
		o.RepoRoot = detectRepoRoot(t)
	}
	if o.Memory == "" {
		o.Memory = "8g"
	}
	if o.CPUs == "" {
		o.CPUs = "4"
	}
	if o.Timeout == 0 {
		o.Timeout = 600 * time.Second
	}
}

// parityResult captures the outcome of a containerized test run.
type parityResult struct {
	ExitCode  int
	Events    []test2jsonEvent
	ParseErr  error
	OOMKilled bool
	Duration  time.Duration
}

// test2jsonEvent matches the JSON objects emitted by `go test -json`.
type test2jsonEvent struct {
	Time       string  `json:"Time"`
	Action     string  `json:"Action"`
	Package    string  `json:"Package"`
	ImportPath string  `json:"ImportPath"`
	Test       string  `json:"Test"`
	Output     string  `json:"Output"`
	Elapsed    float64 `json:"Elapsed"`
}

// parseTest2JSON parses newline-delimited go test -json output into events.
// It is kept for callers that do not need error reporting; new verdict
// paths use parseTest2JSONStrict.
func parseTest2JSON(output []byte) []test2jsonEvent {
	events, _ := parseTest2JSONStrict(output)
	return events
}

// parseTest2JSONStrict parses newline-delimited go test -json output into
// events. Lines that are not JSON objects are legitimate build output
// (for example compiler or download chatter on stdout) and are skipped.
// A line that looks like a test2json event (starts with '{') must decode
// as an event with an Action and a Package; anything else is malformed
// expected test output and is reported instead of silently dropped.
// Go 1.24+ build events are the exception: they are classified by Action
// first and carry ImportPath instead of Package. build-output text is
// collected for messages, and build-fail is reported as a failed run
// quoting that collected text.
func parseTest2JSONStrict(output []byte) ([]test2jsonEvent, error) {
	var events []test2jsonEvent
	var buildOutput strings.Builder
	buildFailed := false
	var failedImportPath string
	for _, raw := range bytes.Split(output, []byte("\n")) {
		line := bytes.TrimSpace(raw)
		if len(line) == 0 {
			continue
		}
		if line[0] != '{' {
			continue
		}
		var ev test2jsonEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			return events, fmt.Errorf("malformed test2json event %q: %w", line, err)
		}
		switch ev.Action {
		case "build-output":
			buildOutput.WriteString(ev.Output)
			events = append(events, ev)
			continue
		case "build-fail":
			buildFailed = true
			if ev.ImportPath != "" {
				failedImportPath = ev.ImportPath
			}
			buildOutput.WriteString(ev.Output)
			events = append(events, ev)
			continue
		}
		if ev.Action == "" || ev.Package == "" {
			return events, fmt.Errorf("malformed test2json event %q: missing Action or Package", line)
		}
		events = append(events, ev)
	}
	if buildFailed {
		if msg := strings.TrimSpace(buildOutput.String()); msg != "" {
			return events, fmt.Errorf("build failed: %s", msg)
		}
		if failedImportPath != "" {
			return events, fmt.Errorf("build failed: %s", failedImportPath)
		}
		return events, fmt.Errorf("build failed")
	}
	return events, nil
}

// validateRequiredLeafEvidence requires a terminal pass event for every
// required leaf test id (for example "TestParityFreshParse/go"). A parent
// pass, an unrelated leaf pass, a missing terminal event, or a terminal
// skip/fail does not satisfy a required leaf. An empty required set is
// an error: a run with no required leaves proves nothing.
func validateRequiredLeafEvidence(required []string, events []test2jsonEvent) error {
	if len(required) == 0 {
		return fmt.Errorf("no required parity leaves specified")
	}
	terminal := make(map[string]string)
	var buildOutput strings.Builder
	buildFailed := false
	var failedImportPath string
	for _, ev := range events {
		switch ev.Action {
		case "build-output":
			buildOutput.WriteString(ev.Output)
			continue
		case "build-fail":
			buildFailed = true
			if ev.ImportPath != "" {
				failedImportPath = ev.ImportPath
			}
			buildOutput.WriteString(ev.Output)
			continue
		}
		if ev.Test == "" {
			continue
		}
		switch ev.Action {
		case "pass", "fail", "skip":
			if prev, ok := terminal[ev.Test]; ok && prev != "pass" {
				continue
			}
			terminal[ev.Test] = ev.Action
		}
	}
	if buildFailed {
		if msg := strings.TrimSpace(buildOutput.String()); msg != "" {
			return fmt.Errorf("build failed: %s", msg)
		}
		if failedImportPath != "" {
			return fmt.Errorf("build failed: %s", failedImportPath)
		}
		return fmt.Errorf("build failed")
	}
	seen := make(map[string]bool, len(required))
	var missing []string
	var nonPass []string
	for _, leaf := range required {
		if seen[leaf] {
			continue
		}
		seen[leaf] = true
		outcome, ok := terminal[leaf]
		if !ok {
			missing = append(missing, leaf)
			continue
		}
		if outcome != "pass" {
			nonPass = append(nonPass, fmt.Sprintf("%s (%s)", leaf, outcome))
		}
	}
	var problems []string
	if len(missing) > 0 {
		problems = append(problems, fmt.Sprintf("missing terminal pass evidence for required parity leaves: %s", strings.Join(missing, ", ")))
	}
	if len(nonPass) > 0 {
		problems = append(problems, fmt.Sprintf("required parity leaves did not pass: %s", strings.Join(nonPass, ", ")))
	}
	if len(problems) > 0 {
		return fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	return nil
}

// parityRunRegex returns an anchored selector matching only the named
// parent test. The parent name is quoted so regex metacharacters in it
// cannot widen the selection.
func parityRunRegex(parent string) string {
	return "^" + regexp.QuoteMeta(parent) + "$"
}

// parityRunRegexForChild returns a selector anchored at both the parent
// and the child segment. Each segment is quoted and anchored separately,
// so a language name containing regex metacharacters is matched literally.
// Both anchors are needed because go test splits -run at "/" and matches
// each component against its test-name segment: in "^Parent/child$" the
// child component "child$" would also match "objc" for child "c".
func parityRunRegexForChild(parent, child string) string {
	return "^" + regexp.QuoteMeta(parent) + "$/^" + regexp.QuoteMeta(child) + "$"
}

// normalizeParityMode mirrors parityMode in parity_cgo_test.go for the
// mode that will be effective inside the container.
func normalizeParityMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "smoke":
		return "smoke"
	case "top50", "tier1":
		return "top50"
	case "all", "full", "exhaustive":
		return "exhaustive"
	default:
		return "smoke"
	}
}

// parseParityExcluded mirrors parityExcludedLanguages in
// parity_cgo_test.go: a comma-separated list of language names.
func parseParityExcluded(raw string) map[string]bool {
	out := make(map[string]bool)
	for _, part := range strings.Split(raw, ",") {
		name := strings.TrimSpace(part)
		if name != "" {
			out[name] = true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// dockerSmokeParityLanguages mirrors smokeParityLanguages in
// parity_cgo_test.go. Keep the two lists in step: the inner
// TestParityFreshParse only creates leaves for languages this mode
// selects, and the outer Docker verdict requires exactly those leaves.
var dockerSmokeParityLanguages = []string{
	"bash",
	"c",
	"c_sharp",
	"go",
	"html",
	"java",
	"javascript",
	"python",
	"rust",
	"tsx",
	"typescript",
	"yaml",
}

// dockerTop50ParityLanguages mirrors top50ParityLanguages in
// parity_top50_test.go. Keep the two lists in step for the reason
// given on dockerSmokeParityLanguages.
var dockerTop50ParityLanguages = []string{
	"typescript",
	"tsx",
	"javascript",
	"python",
	"java",
	"c_sharp",
	"php",
	"bash",
	"cpp",
	"go",
	"html",
	"css",
	"sql",
	"c",
	"rust",
	"json",
	"ruby",
	"swift",
	"kotlin",
	"dart",
	"lua",
	"yaml",
	"xml",
	"toml",
	"markdown",
	"svelte",
	"scss",
	"powershell",
	"r",
	"scala",
	"hcl",
	"graphql",
	"perl",
	"elixir",
	"haskell",
	"julia",
	"clojure",
	"erlang",
	"ocaml",
	"nix",
	"objc",
	"gomod",
	"json5",
	"ini",
	"zig",
	"make",
	"cmake",
	"d",
	"awk",
	"elm",
}

// curatedParityInventory returns languages the inner structural parity
// test can create leaves for, mirroring curatedStructuralLanguages in
// parity_cgo_test.go: registered languages with a dedicated smoke sample.
func curatedParityInventory() map[string]bool {
	registered := make(map[string]bool)
	for _, entry := range grammars.AllLanguages() {
		registered[entry.Name] = true
	}
	curated := make(map[string]bool)
	for name := range grammars.ParseSmokeSamples {
		if registered[name] {
			curated[name] = true
		}
	}
	return curated
}

// selectableParityInventory returns the languages TestParityFreshParse
// will create leaves for in the given mode, minus excluded languages.
func selectableParityInventory(mode string, excluded map[string]bool) map[string]bool {
	curated := curatedParityInventory()
	var candidates []string
	switch normalizeParityMode(mode) {
	case "top50":
		candidates = dockerTop50ParityLanguages
	case "exhaustive":
		for name := range curated {
			candidates = append(candidates, name)
		}
	default:
		candidates = dockerSmokeParityLanguages
	}
	out := make(map[string]bool, len(candidates))
	for _, name := range candidates {
		if !curated[name] || excluded[name] {
			continue
		}
		out[name] = true
	}
	return out
}

// validateParityLanguage reports whether lang is in inventory. Membership
// is exact: a name with regex metacharacters matches only itself.
func validateParityLanguage(lang string, inventory map[string]bool) error {
	if strings.TrimSpace(lang) == "" {
		return fmt.Errorf("empty parity language name")
	}
	if !inventory[lang] {
		return fmt.Errorf("parity language %q is not in the selectable inventory for this mode", lang)
	}
	return nil
}

// mandatoryStructuralLeaves returns the sorted leaf ids the structural
// Docker run must see pass, for the given mode and exclusions.
func mandatoryStructuralLeaves(mode string, excluded map[string]bool) []string {
	inventory := selectableParityInventory(mode, excluded)
	leaves := make([]string, 0, len(inventory))
	for name := range inventory {
		leaves = append(leaves, "TestParityFreshParse/"+name)
	}
	sort.Strings(leaves)
	return leaves
}

// runTest creates a container, runs the parity test suite inside it, captures
// go test -json output, and returns structured results. The container is
// removed via t.Cleanup.
func (r *dockerParityRunner) runTest(t *testing.T, opts containerOpts) *parityResult {
	t.Helper()
	opts.applyDefaults(t)

	image := r.buildImage(t)

	// Unique container name: test name (sanitized) + timestamp.
	sanitized := strings.NewReplacer("/", "-", " ", "_").Replace(t.Name())
	containerName := fmt.Sprintf("parity-%s-%d", sanitized, time.Now().UnixNano())

	if opts.CacheHome == "" {
		cacheHome, err := prepareDockerCacheHome(os.Getuid())
		if err != nil {
			t.Fatalf("prepare docker cache home: %v", err)
		}
		opts.CacheHome = cacheHome
	}

	// Pass through recognized env vars from host, then overlay opts.EnvVars.
	passthroughEnvs := []string{
		"GOMAXPROCS",
		"GOT_GLR_FOREST",
		"GOT_GLR_MAX_STACKS",
		"GOT_PARSE_NODE_LIMIT_SCALE",
		"GOT_GLR_FORCE_CONFLICT_WIDTH",
		"GTS_PARITY_MODE",
		"GTS_PARITY_SKIP_LANGS",
		"GTS_PARITY_RUN_SKIPPED_BACKLOG",
		"GTS_PARITY_BREAKER",
		"GTS_PARITY_IGNORE_KNOWN_SKIPS",
	}

	// Collect effective env: host passthrough first, opts.EnvVars override.
	effective := make(map[string]string)
	for _, key := range passthroughEnvs {
		if val, ok := os.LookupEnv(key); ok {
			effective[key] = val
		}
	}
	for k, v := range opts.EnvVars {
		effective[k] = v
	}
	args := buildDockerRunArgs(containerName, image, opts, os.Getuid(), os.Getgid(), effective)

	t.Logf("docker run: container=%s run=%q timeout=%s", containerName, opts.RunRegex, opts.Timeout)

	// Register cleanup to forcibly remove the container.
	t.Cleanup(func() {
		_, _, _ = r.runDockerCmd("rm", "-f", containerName)
	})

	start := time.Now()

	stdout, stderr, runErr := r.runDockerCmd(args...)
	elapsed := time.Since(start)

	exitCode := 0
	if runErr != nil {
		if exitErr, ok := runErr.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			t.Fatalf("docker run exec error: %v\nstderr: %s", runErr, stderr)
		}
	}

	// Check for OOM kill.
	oomKilled := false
	if inspectOut, _, err := r.runDockerCmd("inspect", "--format", "{{.State.OOMKilled}}", containerName); err == nil {
		oomKilled = strings.TrimSpace(inspectOut) == "true"
	}

	events, parseErr := parseTest2JSONStrict([]byte(stdout))

	if len(stderr) > 0 {
		t.Logf("container stderr (last 2000 chars):\n%s", truncateTail(stderr, 2000))
	}

	return &parityResult{
		ExitCode:  exitCode,
		Events:    events,
		ParseErr:  parseErr,
		OOMKilled: oomKilled,
		Duration:  elapsed,
	}
}

// prepareDockerCacheHome creates (or reuses) the host-owned directory mounted
// at dockerContainerHome inside the parity container. Because the container
// runs as the host uid/gid, files it writes there are host-owned and need no
// ownership repair. The directory is exclusively scoped to the Go caches
// of this harness; the repository checkout is never scanned.
func prepareDockerCacheHome(uid int) (string, error) {
	root := filepath.Join(os.TempDir(), fmt.Sprintf("gotreesitter-docker-home-%d", uid))
	subs := []string{".cache/go-build", "go/pkg/mod"}
	paths := []string{root}
	seenPath := map[string]bool{root: true}
	for _, sub := range subs {
		cur := root
		for _, part := range strings.Split(sub, "/") {
			cur = filepath.Join(cur, part)
			if !seenPath[cur] {
				seenPath[cur] = true
				paths = append(paths, cur)
			}
		}
	}
	for _, path := range paths {
		if err := checkDockerCacheDir(path, uid, false); err != nil {
			return "", err
		}
	}
	if err := mkdirAllDockerCacheHomeNoFollow(root, uid, subs); err != nil {
		return "", err
	}
	for _, path := range paths {
		if err := checkDockerCacheDir(path, uid, true); err != nil {
			return "", err
		}
	}
	return root, nil
}

// mkdirAllDockerCacheHomeNoFollow creates root and each sub directory
// component by fd-relative Mkdirat/Openat with O_NOFOLLOW, so a symlink
// swapped in after the pre-check is never traversed: Mkdirat on a symlink
// returns EEXIST (tolerated) but the following Openat with O_NOFOLLOW
// fails, so nothing is created under the symlink target. Each opened
// component is Fstat-checked for uid ownership and group/world-writable
// mode, the same policy as checkDockerCacheDir, but on the fd. The parent
// of root (the TempDir ancestor) is opened without O_NOFOLLOW because it
// may legitimately be a symlink on some systems.
func mkdirAllDockerCacheHomeNoFollow(root string, uid int, subs []string) error {
	parent := filepath.Dir(root)
	base := filepath.Base(root)
	for _, sub := range subs {
		curFd, err := syscall.Open(parent, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
		if err != nil {
			return fmt.Errorf("create docker cache home %s: %w", filepath.Join(root, sub), err)
		}
		components := append([]string{base}, strings.Split(sub, "/")...)
		var failErr error
		for _, comp := range components {
			if comp == "" || comp == "." {
				continue
			}
			if err := syscall.Mkdirat(curFd, comp, 0755); err != nil && !errors.Is(err, syscall.EEXIST) {
				failErr = err
				break
			}
			nextFd, err := syscall.Openat(curFd, comp, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
			if err != nil {
				failErr = err
				break
			}
			var st syscall.Stat_t
			if err := syscall.Fstat(nextFd, &st); err != nil {
				_ = syscall.Close(nextFd)
				failErr = err
				break
			}
			if int(st.Uid) != uid {
				_ = syscall.Close(nextFd)
				failErr = fmt.Errorf("component %q owned by uid %d, want %d", comp, st.Uid, uid)
				break
			}
			if st.Mode&0o022 != 0 {
				_ = syscall.Close(nextFd)
				failErr = fmt.Errorf("component %q has group/world-writable mode %o, refusing to use it", comp, st.Mode&0o777)
				break
			}
			_ = syscall.Close(curFd)
			curFd = nextFd
		}
		_ = syscall.Close(curFd)
		if failErr != nil {
			return fmt.Errorf("create docker cache home %s: %w", filepath.Join(root, sub), failErr)
		}
	}
	return nil
}

// checkDockerCacheDir verifies a cache-home directory (or, when
// requireExisting is false, an absent one) is a real directory, not a
// symlink, owned by uid, and has no group/world write bit. A predictable
// temp-dir path must never be reused blindly.
func checkDockerCacheDir(path string, uid int, requireExisting bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		if !requireExisting && os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("docker cache home %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("docker cache home %s is a symlink, refusing to use it", path)
	}
	if !info.IsDir() {
		return fmt.Errorf("docker cache home %s is not a directory", path)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("docker cache home %s: cannot determine owner", path)
	}
	if int(st.Uid) != uid {
		return fmt.Errorf("docker cache home %s is owned by uid %d, want %d", path, st.Uid, uid)
	}
	if info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("docker cache home %s has group/world-writable mode %v, refusing to use it", path, info.Mode().Perm())
	}
	return nil
}

// buildDockerRunArgs constructs the docker run arguments for a parity
// container. The container runs as uid:gid (the host identity) so outputs in
// the bind-mounted checkout are host-owned from the start. HOME and the Go
// caches/temp dirs point at dockerContainerHome, which is either the
// exclusively scoped host cache mount (opts.CacheHome) or a container tmpfs;
// never a root-only path.
func buildDockerRunArgs(containerName, image string, opts containerOpts, uid, gid int, effectiveEnv map[string]string) []string {
	args := []string{
		"run",
		"--name", containerName,
		"--init",
		"--memory", opts.Memory,
		"--cpus", opts.CPUs,
		"--pids-limit", "4096",
		"--user", fmt.Sprintf("%d:%d", uid, gid),
		"-v", opts.RepoRoot + ":/workspace",
	}
	if opts.CacheHome != "" {
		args = append(args, "-v", opts.CacheHome+":"+dockerContainerHome)
	} else {
		args = append(args, "--tmpfs", dockerContainerHome)
	}
	args = append(args, "-w", "/workspace/cgo_harness")

	// Identity-owned directories win over any passthrough/overlay value.
	identityEnv := map[string]string{
		"HOME":       dockerContainerHome,
		"GOCACHE":    dockerContainerHome + "/.cache/go-build",
		"GOMODCACHE": dockerContainerHome + "/go/pkg/mod",
		"GOPATH":     dockerContainerHome + "/go",
		"TMPDIR":     dockerContainerTmpDir,
		"GOTMPDIR":   dockerContainerTmpDir,
	}
	keys := make([]string, 0, len(effectiveEnv))
	for k := range effectiveEnv {
		if _, isIdentity := identityEnv[k]; isIdentity {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "-e", k+"="+effectiveEnv[k])
	}
	identityKeys := make([]string, 0, len(identityEnv))
	for k := range identityEnv {
		identityKeys = append(identityKeys, k)
	}
	sort.Strings(identityKeys)
	for _, k := range identityKeys {
		args = append(args, "-e", k+"="+identityEnv[k])
	}

	args = append(args, image)

	goTestArgs := []string{
		"go", "test", "-json", ".",
		"-tags", "cgo,treesitter_c_parity",
		"-count=1", "-v",
		"-timeout", fmt.Sprintf("%ds", int(opts.Timeout.Seconds())),
	}
	if opts.RunRegex != "" {
		goTestArgs = append(goTestArgs, "-run", opts.RunRegex)
	}
	args = append(args, goTestArgs...)
	return args
}

// TestDockerParityUsesHostIdentity verifies the primary parity container runs
// as the host uid/gid with writable, host-scoped cache and temp directories,
// instead of running as root and repairing ownership afterwards.
func TestDockerParityUsesHostIdentity(t *testing.T) {
	opts := containerOpts{
		RepoRoot:  "/repo",
		RunRegex:  "^TestParityFreshParse$",
		CacheHome: "/host-cache",
	}
	args := buildDockerRunArgs("parity-test-1", "img", opts, 1000, 1001, map[string]string{
		"GTS_PARITY_MODE": "smoke",
	})
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--user 1000:1001",
		"-v /repo:/workspace",
		"/host-cache:/tmp/gotreesitter-home",
		"HOME=/tmp/gotreesitter-home",
		"GOCACHE=/tmp/gotreesitter-home/.cache/go-build",
		"GOMODCACHE=/tmp/gotreesitter-home/go/pkg/mod",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("docker run args lack %q: %s", want, joined)
		}
	}
	// TMPDIR/GOTMPDIR must be checked as exact -e arguments: a substring
	// check for "TMPDIR=/tmp " would also match inside "GOTMPDIR=/tmp ",
	// letting a missing TMPDIR pass unnoticed.
	seenTmp := make(map[string]bool)
	for i := 0; i+1 < len(args); i++ {
		if args[i] != "-e" {
			continue
		}
		key, value, ok := strings.Cut(args[i+1], "=")
		if !ok || (key != "TMPDIR" && key != "GOTMPDIR") {
			continue
		}
		if value != dockerContainerTmpDir {
			t.Errorf("docker run arg %s=%s, want %s=%s", key, value, key, dockerContainerTmpDir)
		}
		seenTmp[key] = true
	}
	for _, key := range []string{"TMPDIR", "GOTMPDIR"} {
		if !seenTmp[key] {
			t.Errorf("docker run args lack exact -e %s=%s: %s", key, dockerContainerTmpDir, joined)
		}
	}
	for _, notWant := range []string{"/root/.cache/go-build", "chown", "-user 0", "GTS_HOST_UID", "GTS_HOST_GID"} {
		if strings.Contains(joined, notWant) {
			t.Errorf("docker run args contain %q: %s", notWant, joined)
		}
	}
}

// TestDockerParityPreservesExistingOwnership runs a container that writes one
// output file inside an isolated temporary fixture. The pre-existing unrelated
// file must remain unchanged and the new output must be writable by the host
// user (i.e. host-owned), without mounting or mutating the real checkout.
func TestDockerParityPreservesExistingOwnership(t *testing.T) {
	// The argument-building half does not need Docker; the integration
	// half below skips when no daemon is reachable.
	opts := containerOpts{RepoRoot: "/repo", CacheHome: "/host-cache"}
	args := buildDockerRunArgs("parity-test-1", "img", opts, os.Getuid(), os.Getgid(), nil)
	if joined := strings.Join(args, " "); !strings.Contains(joined, fmt.Sprintf("--user %d:%d", os.Getuid(), os.Getgid())) {
		t.Fatalf("docker run args lack host identity: %s", joined)
	}

	assertDockerAvailable(t)

	dir := t.TempDir()
	unrelated := filepath.Join(dir, "keep.txt")
	if err := os.WriteFile(unrelated, []byte("keep\n"), 0644); err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(unrelated)
	if err != nil {
		t.Fatal(err)
	}
	beforeContent, err := os.ReadFile(unrelated)
	if err != nil {
		t.Fatal(err)
	}

	image := defaultRunner.buildImage(t)
	stdout, stderr, err := defaultRunner.runDockerCmd("run", "--rm",
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
		"-v", dir+":/fixture",
		image, "sh", "-c", "printf ready > /fixture/output.txt")
	if err != nil {
		t.Fatalf("fixture container failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}

	afterInfo, err := os.Stat(unrelated)
	if err != nil {
		t.Fatal(err)
	}
	afterContent, err := os.ReadFile(unrelated)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterContent) != string(beforeContent) {
		t.Errorf("unrelated file content changed: %q -> %q", beforeContent, afterContent)
	}
	if afterInfo.Mode() != beforeInfo.Mode() {
		t.Errorf("unrelated file mode changed: %v -> %v", beforeInfo.Mode(), afterInfo.Mode())
	}
	if !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
		t.Errorf("unrelated file mtime changed: %v -> %v", beforeInfo.ModTime(), afterInfo.ModTime())
	}

	output := filepath.Join(dir, "output.txt")
	f, err := os.OpenFile(output, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatalf("container output is not writable by host user (not host-owned?): %v", err)
	}
	_ = f.Close()
	got, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "ready" {
		t.Errorf("container output = %q, want %q", got, "ready")
	}
}

// TestDockerParityRequiredLeafEvidence verifies that a Docker parity run
// cannot pass on a parent-only pass, a skipped or missing leaf, or an
// unrelated successful leaf. It also checks the strict test2json parser,
// the anchored/quoted selector construction, and language inventory
// validation.
func TestDockerParityRequiredLeafEvidence(t *testing.T) {
	ev := func(action, test string) test2jsonEvent {
		return test2jsonEvent{Action: action, Package: "github.com/odvcencio/gotreesitter/cgo_harness", Test: test}
	}
	required := []string{"TestParityFreshParse/go", "TestParityFreshParse/rust"}
	complete := []test2jsonEvent{
		ev("run", "TestParityFreshParse"),
		ev("run", "TestParityFreshParse/go"),
		ev("pass", "TestParityFreshParse/go"),
		ev("run", "TestParityFreshParse/rust"),
		ev("pass", "TestParityFreshParse/rust"),
		ev("pass", "TestParityFreshParse"),
		ev("pass", ""),
	}

	for _, tc := range []struct {
		name     string
		required []string
		events   []test2jsonEvent
		wantErr  bool
	}{
		{"complete successful stream", required, complete, false},
		{"parent-only pass", required, []test2jsonEvent{
			ev("run", "TestParityFreshParse"),
			ev("pass", "TestParityFreshParse"),
			ev("pass", ""),
		}, true},
		{"misspelled leaf name", required, []test2jsonEvent{
			ev("pass", "TestParityFreshParse/goo"),
			ev("pass", "TestParityFreshParse/rust"),
			ev("pass", "TestParityFreshParse"),
		}, true},
		{"skipped leaf", required, []test2jsonEvent{
			ev("pass", "TestParityFreshParse/go"),
			ev("skip", "TestParityFreshParse/rust"),
			ev("pass", "TestParityFreshParse"),
		}, true},
		{"failed leaf", required, []test2jsonEvent{
			ev("pass", "TestParityFreshParse/go"),
			ev("fail", "TestParityFreshParse/rust"),
		}, true},
		{"missing terminal event", required, []test2jsonEvent{
			ev("run", "TestParityFreshParse/go"),
			ev("output", "TestParityFreshParse/go"),
			ev("pass", "TestParityFreshParse/rust"),
		}, true},
		{"unrelated successful leaves", required, []test2jsonEvent{
			ev("pass", "TestParityFreshParse/python"),
			ev("pass", "TestParityFreshParse/java"),
			ev("pass", "TestParityFreshParse"),
		}, true},
		{"no events", required, nil, true},
		{"empty required set", nil, complete, true},
		{"pass followed by fail for same leaf", required, []test2jsonEvent{
			ev("pass", "TestParityFreshParse/go"),
			ev("fail", "TestParityFreshParse/go"),
			ev("pass", "TestParityFreshParse/rust"),
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateRequiredLeafEvidence(tc.required, tc.events)
			if tc.wantErr && err == nil {
				t.Fatalf("validateRequiredLeafEvidence(%v) = nil, want error", tc.required)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("validateRequiredLeafEvidence(%v) = %v, want nil", tc.required, err)
			}
		})
	}

	// Non-JSON build output is legitimate and must not be treated as a
	// malformed test event; JSON-looking lines that are not valid
	// test2json events are malformed.
	goodStream := strings.Join([]string{
		"# github.com/odvcencio/gotreesitter/cgo_harness",
		"go: downloading example.com/mod v1.0.0",
		`{"Time":"2026-01-01T00:00:00Z","Action":"run","Package":"github.com/odvcencio/gotreesitter/cgo_harness","Test":"TestParityFreshParse/go"}`,
		`{"Time":"2026-01-01T00:00:00Z","Action":"pass","Package":"github.com/odvcencio/gotreesitter/cgo_harness","Test":"TestParityFreshParse/go"}`,
		`{"Time":"2026-01-01T00:00:00Z","Action":"pass","Package":"github.com/odvcencio/gotreesitter/cgo_harness","Test":"TestParityFreshParse/rust"}`,
	}, "\n")
	goodEvents, err := parseTest2JSONStrict([]byte(goodStream))
	if err != nil {
		t.Fatalf("parseTest2JSONStrict(build output + valid events) = %v, want nil", err)
	}
	if err := validateRequiredLeafEvidence(required, goodEvents); err != nil {
		t.Fatalf("validateRequiredLeafEvidence(strict-parsed stream) = %v, want nil", err)
	}

	// Go 1.24+ go test -json writes build output as
	// {ImportPath, Action: build-output|build-fail} with no Package.
	buildOutputStream := strings.Join([]string{
		`{"ImportPath":"github.com/odvcencio/gotreesitter/cgo_harness","Action":"build-output","Output":"compiler note\n"}`,
		`{"Action":"build-output","Output":"more compiler text\n"}`,
		`{"Time":"2026-01-01T00:00:00Z","Action":"pass","Package":"github.com/odvcencio/gotreesitter/cgo_harness","Test":"TestParityFreshParse/go"}`,
		`{"Time":"2026-01-01T00:00:00Z","Action":"pass","Package":"github.com/odvcencio/gotreesitter/cgo_harness","Test":"TestParityFreshParse/rust"}`,
	}, "\n")
	buildOutputEvents, err := parseTest2JSONStrict([]byte(buildOutputStream))
	if err != nil {
		t.Fatalf("parseTest2JSONStrict(build-output stream) = %v, want nil", err)
	}
	if err := validateRequiredLeafEvidence(required, buildOutputEvents); err != nil {
		t.Fatalf("validateRequiredLeafEvidence(build-output stream) = %v, want nil", err)
	}
	const compilerText = "undefined: frobnicate"
	buildFailStream := strings.Join([]string{
		`{"ImportPath":"github.com/odvcencio/gotreesitter/cgo_harness","Action":"build-output","Output":"` + compilerText + `\n"}`,
		`{"ImportPath":"github.com/odvcencio/gotreesitter/cgo_harness","Action":"build-fail"}`,
	}, "\n")
	buildFailEvents, parseErr := parseTest2JSONStrict([]byte(buildFailStream))
	verdictErr := parseErr
	if verdictErr == nil {
		verdictErr = validateRequiredLeafEvidence(required, buildFailEvents)
	}
	if verdictErr == nil {
		t.Fatalf("build-fail stream produced no failing verdict, want error quoting %q", compilerText)
	}
	if !strings.Contains(verdictErr.Error(), compilerText) {
		t.Fatalf("build-fail verdict %q does not quote compiler text %q", verdictErr.Error(), compilerText)
	}
	if err := validateRequiredLeafEvidence(required, parseTest2JSON([]byte(buildFailStream))); err == nil || !strings.Contains(err.Error(), compilerText) {
		t.Fatalf("validateRequiredLeafEvidence(build-fail events) = %v, want error quoting %q", err, compilerText)
	}

	for _, tc := range []struct{ name, stream string }{
		{"truncated JSON", `{"Action":"pass","Test":"TestParityFreshParse/go"`},
		{"JSON missing action and package", `{"Test":"TestParityFreshParse/go"}`},
		{"JSON missing package", `{"Action":"pass","Test":"TestParityFreshParse/go"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseTest2JSONStrict([]byte(tc.stream)); err == nil {
				t.Fatalf("parseTest2JSONStrict(%q) = nil, want malformed error", tc.stream)
			}
		})
	}

	// Selector construction quotes each segment and anchors parent and
	// child separately, so regex metacharacters in a language name are
	// matched literally and cannot widen the selection. Components are
	// evaluated independently, as go test splits -run at "/".
	if got, want := parityRunRegex("TestParityFreshParse"), "^TestParityFreshParse$"; got != want {
		t.Fatalf("parityRunRegex = %q, want %q", got, want)
	}
	if got, want := parityRunRegexForChild("TestParityFreshParse", "go"), "^TestParityFreshParse$/^go$"; got != want {
		t.Fatalf("parityRunRegexForChild(go) = %q, want %q", got, want)
	}
	meta := "a.b(c)"
	selector := parityRunRegexForChild("TestParityFreshParse", meta)
	if want := "^TestParityFreshParse$/^" + regexp.QuoteMeta(meta) + "$"; selector != want {
		t.Fatalf("parityRunRegexForChild(%q) = %q, want %q", meta, selector, want)
	}
	selectorMatches := func(sel, parent, child string) bool {
		parts := strings.Split(sel, "/")
		if len(parts) != 2 {
			return false
		}
		return regexp.MustCompile(parts[0]).MatchString(parent) && regexp.MustCompile(parts[1]).MatchString(child)
	}
	if !selectorMatches(selector, "TestParityFreshParse", "a.b(c)") {
		t.Errorf("selector %q does not match literal metacharacter child", selector)
	}
	for _, notMatch := range []struct{ parent, child string }{
		{"TestParityFreshParse", "aXb(c)"},
		{"TestParityFreshParse", "a.b(c)/extra"},
		{"xTestParityFreshParse", "a.b(c)"},
		{"TestParityFreshParse", "a.b(c)x"},
	} {
		if selectorMatches(selector, notMatch.parent, notMatch.child) {
			t.Errorf("selector %q unexpectedly matches %q/%q", selector, notMatch.parent, notMatch.child)
		}
	}
	// Selecting "c" must not also select "objc": go test matches the child
	// component alone, so an unanchored start would match both.
	if selC := parityRunRegexForChild("TestParityFreshParse", "c"); !selectorMatches(selC, "TestParityFreshParse", "c") || selectorMatches(selC, "TestParityFreshParse", "objc") {
		t.Errorf("selector %q should match c but not objc", selC)
	}

	// Language names are validated against the selectable inventory for
	// the parity mode that will run inside the container. A misspelled
	// or mode-excluded name must fail here instead of producing a
	// parent-only pass with zero leaves.
	smoke := selectableParityInventory("smoke", nil)
	for _, lang := range []string{"go", "rust", "python"} {
		if err := validateParityLanguage(lang, smoke); err != nil {
			t.Errorf("validateParityLanguage(%q, smoke) = %v, want nil", lang, err)
		}
	}
	for _, lang := range []string{"", "goo", "not-a-language", "TestParityFreshParse/go"} {
		if err := validateParityLanguage(lang, smoke); err == nil {
			t.Errorf("validateParityLanguage(%q, smoke) = nil, want error", lang)
		}
	}
	if normalizeParityMode("") != "smoke" || normalizeParityMode("TOP50") != "top50" || normalizeParityMode("all") != "exhaustive" {
		t.Errorf("normalizeParityMode mismatch: %q %q %q", normalizeParityMode(""), normalizeParityMode("TOP50"), normalizeParityMode("all"))
	}
	excludedSmoke := selectableParityInventory("smoke", parseParityExcluded("go, rust"))
	if excludedSmoke["go"] || excludedSmoke["rust"] || !excludedSmoke["python"] {
		t.Errorf("excluded smoke inventory = %v, want go/rust excluded and python present", excludedSmoke)
	}
	top50 := selectableParityInventory("top50", nil)
	if err := validateParityLanguage("php", top50); err != nil {
		t.Errorf("validateParityLanguage(php, top50) = %v, want nil", err)
	}
	exhaustive := selectableParityInventory("exhaustive", nil)
	if len(exhaustive) <= len(top50) {
		t.Errorf("exhaustive inventory size %d, want greater than top50 size %d", len(exhaustive), len(top50))
	}
	if err := validateParityLanguage("php", smoke); err == nil {
		t.Errorf("validateParityLanguage(php, smoke) = nil, want error (php is not in smoke mode)")
	}

	leaves := mandatoryStructuralLeaves("smoke", nil)
	if len(leaves) == 0 {
		t.Fatalf("mandatoryStructuralLeaves(smoke) is empty, want positive set")
	}
	if len(leaves) != len(smoke) {
		t.Errorf("mandatoryStructuralLeaves(smoke) has %d leaves, smoke inventory has %d languages", len(leaves), len(smoke))
	}
	seenLeaves := make(map[string]bool, len(leaves))
	for _, leaf := range leaves {
		if !strings.HasPrefix(leaf, "TestParityFreshParse/") {
			t.Errorf("mandatory leaf %q lacks parent prefix", leaf)
		}
		if seenLeaves[leaf] {
			t.Errorf("mandatory leaf %q duplicated", leaf)
		}
		seenLeaves[leaf] = true
	}
	if !seenLeaves["TestParityFreshParse/go"] {
		t.Errorf("mandatory leaves %v lack TestParityFreshParse/go", leaves)
	}
	if !sort.IsSorted(sort.StringSlice(leaves)) {
		t.Errorf("mandatory leaves %v are not sorted", leaves)
	}

	// Metacharacter names validate only by exact inventory membership.
	metaInventory := map[string]bool{meta: true}
	if err := validateParityLanguage(meta, metaInventory); err != nil {
		t.Errorf("validateParityLanguage(%q, exact inventory) = %v, want nil", meta, err)
	}
	if err := validateParityLanguage("aXb(c)", metaInventory); err == nil {
		t.Errorf("validateParityLanguage(aXb(c), meta inventory) = nil, want error")
	}
}

// TestParityRunRegexForChildAnchorsEachComponent pins the per-language
// selector: Go splits -run at "/" and matches each component separately,
// so both components must be anchored independently. "^TestParityFreshParse/c$"
// would leave child "c$" matching "objc" as well as "c".
func TestParityRunRegexForChildAnchorsEachComponent(t *testing.T) {
	matches := func(selector, parent, child string) bool {
		parts := strings.Split(selector, "/")
		if len(parts) != 2 {
			t.Fatalf("selector %q splits into %d components, want 2", selector, len(parts))
		}
		return regexp.MustCompile(parts[0]).MatchString(parent) && regexp.MustCompile(parts[1]).MatchString(child)
	}
	if got, want := parityRunRegexForChild("TestParityFreshParse", "c"), "^TestParityFreshParse$/^c$"; got != want {
		t.Errorf("parityRunRegexForChild(c) = %q, want %q", got, want)
	}
	selC := parityRunRegexForChild("TestParityFreshParse", "c")
	if !matches(selC, "TestParityFreshParse", "c") {
		t.Errorf("selector %q does not match c", selC)
	}
	for _, notChild := range []string{"objc", "xc", "cc", "c_sharp", ""} {
		if matches(selC, "TestParityFreshParse", notChild) {
			t.Errorf("selector %q unexpectedly matches child %q", selC, notChild)
		}
	}
	for _, notParent := range []string{"xTestParityFreshParse", "TestParityFreshParseX", ""} {
		if matches(selC, notParent, "c") {
			t.Errorf("selector %q unexpectedly matches parent %q", selC, notParent)
		}
	}
	selGo := parityRunRegexForChild("TestParityFreshParse", "go")
	if !matches(selGo, "TestParityFreshParse", "go") {
		t.Errorf("selector %q does not match go", selGo)
	}
	for _, notChild := range []string{"goo", "xgo", "g", ""} {
		if matches(selGo, "TestParityFreshParse", notChild) {
			t.Errorf("selector %q unexpectedly matches child %q", selGo, notChild)
		}
	}
	meta := "a.b(c)"
	selMeta := parityRunRegexForChild("TestParityFreshParse", meta)
	if want := "^TestParityFreshParse$/^" + regexp.QuoteMeta(meta) + "$"; selMeta != want {
		t.Errorf("parityRunRegexForChild(%q) = %q, want %q", meta, selMeta, want)
	}
	if !matches(selMeta, "TestParityFreshParse", meta) {
		t.Errorf("selector %q does not match literal metacharacter child", selMeta)
	}
	for _, notChild := range []string{"aXb(c)", "a.b(c)x", "xa.b(c)"} {
		if matches(selMeta, "TestParityFreshParse", notChild) {
			t.Errorf("selector %q unexpectedly matches child %q", selMeta, notChild)
		}
	}
}

// detectRepoRoot returns the repository root (parent of cgo_harness).
func detectRepoRoot(t *testing.T) string {
	t.Helper()
	// Try git rev-parse first for accuracy.
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	if out, err := cmd.Output(); err == nil {
		root := strings.TrimSpace(string(out))
		if root != "" {
			return root
		}
	}
	// Fallback: cgo_harness is a direct child of repo root.
	abs, err := filepath.Abs("..")
	if err != nil {
		t.Fatalf("cannot determine repo root: %v", err)
	}
	return abs
}

// truncateTail returns the last n bytes of s, prefixed with "..." if truncated.
func truncateTail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "..." + s[len(s)-n:]
}

// ---------------------------------------------------------------------------
// Result analysis helpers
// ---------------------------------------------------------------------------

// testOutcome extracts pass/fail/skip counts from parsed test2json events.
func testOutcome(events []test2jsonEvent) (passed, failed, skipped int) {
	for _, ev := range events {
		if ev.Test == "" {
			continue
		}
		switch ev.Action {
		case "pass":
			passed++
		case "fail":
			failed++
		case "skip":
			skipped++
		}
	}
	return
}

// failedTests returns the names of tests with Action "fail".
func failedTests(events []test2jsonEvent) []string {
	var names []string
	seen := make(map[string]bool)
	for _, ev := range events {
		if ev.Action == "fail" && ev.Test != "" && !seen[ev.Test] {
			seen[ev.Test] = true
			names = append(names, ev.Test)
		}
	}
	return names
}

// testOutputFor collects all Output lines for a given test name.
func testOutputFor(events []test2jsonEvent, testName string) string {
	var b strings.Builder
	for _, ev := range events {
		if ev.Test == testName && ev.Output != "" {
			b.WriteString(ev.Output)
		}
	}
	return b.String()
}

// ---------------------------------------------------------------------------
// Test functions
// ---------------------------------------------------------------------------

// TestDockerParityStructural runs the full structural parity suite inside a
// Docker container and asserts that all curated languages pass.
func TestDockerParityStructural(t *testing.T) {
	assertDockerAvailable(t)

	result := defaultRunner.runTest(t, containerOpts{
		RunRegex: parityRunRegex("TestParityFreshParse"),
		Timeout:  600 * time.Second,
	})

	t.Logf("structural parity: exit=%d oom=%v duration=%s", result.ExitCode, result.OOMKilled, result.Duration.Round(time.Second))

	if result.OOMKilled {
		t.Fatal("container was OOM-killed")
	}
	if result.ParseErr != nil {
		t.Fatalf("structural parity: malformed test output: %v", result.ParseErr)
	}
	requiredLeaves := mandatoryStructuralLeaves(os.Getenv("GTS_PARITY_MODE"), parseParityExcluded(os.Getenv("GTS_PARITY_SKIP_LANGS")))
	if err := validateRequiredLeafEvidence(requiredLeaves, result.Events); err != nil {
		t.Fatalf("structural parity: %v (mode=%q requiredLeaves=%d)", err, normalizeParityMode(os.Getenv("GTS_PARITY_MODE")), len(requiredLeaves))
	}

	passed, failed, skipped := testOutcome(result.Events)
	t.Logf("results: passed=%d failed=%d skipped=%d", passed, failed, skipped)

	if failed > 0 {
		names := failedTests(result.Events)
		for _, name := range names {
			out := testOutputFor(result.Events, name)
			t.Logf("FAIL %s:\n%s", name, truncateTail(out, 1000))
		}
		t.Fatalf("%d structural parity test(s) failed: %s", failed, strings.Join(names, ", "))
	}

	if result.ExitCode != 0 {
		t.Fatalf("container exited with code %d (no individual test failures parsed)", result.ExitCode)
	}
}

// TestDockerParityBacklog runs the skip backlog diagnostic inside a Docker
// container. This is informational — it runs languages currently in the
// known-degraded and skip lists to track progress.
func TestDockerParityBacklog(t *testing.T) {
	assertDockerAvailable(t)

	result := defaultRunner.runTest(t, containerOpts{
		RunRegex: parityRunRegex("TestParitySkippedBacklogFreshParse"),
		EnvVars: map[string]string{
			"GTS_PARITY_RUN_SKIPPED_BACKLOG": "1",
			"GTS_PARITY_IGNORE_KNOWN_SKIPS":  "1",
		},
		Timeout: 600 * time.Second,
	})

	t.Logf("backlog parity: exit=%d oom=%v duration=%s", result.ExitCode, result.OOMKilled, result.Duration.Round(time.Second))

	if result.OOMKilled {
		t.Fatal("container was OOM-killed during backlog run")
	}
	if result.ParseErr != nil {
		t.Logf("backlog parity: malformed test output (diagnostic only): %v", result.ParseErr)
	}

	passed, failed, skipped := testOutcome(result.Events)
	t.Logf("backlog results: passed=%d failed=%d skipped=%d", passed, failed, skipped)

	// Log failures for visibility but don't fail the test — this is diagnostic.
	if failed > 0 {
		names := failedTests(result.Events)
		t.Logf("backlog failures (%d): %s", failed, strings.Join(names, ", "))
		for _, name := range names {
			out := testOutputFor(result.Events, name)
			t.Logf("BACKLOG FAIL %s:\n%s", name, truncateTail(out, 500))
		}
	}
}

// TestDockerParityPerLanguage runs parity for specific languages in parallel
// containers. Gated on the DOCKER_PARITY_LANGS env var (comma-separated list
// of language names).
//
// Example:
//
//	DOCKER_PARITY_LANGS=go,rust,python go test -tags docker_parity -run TestDockerParityPerLanguage -v
func TestDockerParityPerLanguage(t *testing.T) {
	assertDockerAvailable(t)

	raw := strings.TrimSpace(os.Getenv("DOCKER_PARITY_LANGS"))
	if raw == "" {
		t.Skip("set DOCKER_PARITY_LANGS=lang1,lang2,... to run per-language Docker parity")
	}

	langs := splitLangs(raw)
	if len(langs) == 0 {
		t.Skip("DOCKER_PARITY_LANGS is empty after parsing")
	}

	inventory := selectableParityInventory(os.Getenv("GTS_PARITY_MODE"), parseParityExcluded(os.Getenv("GTS_PARITY_SKIP_LANGS")))
	for _, lang := range langs {
		if err := validateParityLanguage(lang, inventory); err != nil {
			t.Fatalf("invalid DOCKER_PARITY_LANGS entry: %v", err)
		}
	}

	// Pre-build the image once before spawning parallel subtests.
	defaultRunner.buildImage(t)

	for _, lang := range langs {
		lang := lang
		t.Run(lang, func(t *testing.T) {
			t.Parallel()

			result := defaultRunner.runTest(t, containerOpts{
				RunRegex: parityRunRegexForChild("TestParityFreshParse", lang),
				Timeout:  300 * time.Second,
			})

			t.Logf("[%s] exit=%d oom=%v duration=%s", lang, result.ExitCode, result.OOMKilled, result.Duration.Round(time.Second))

			if result.OOMKilled {
				t.Fatalf("[%s] container was OOM-killed", lang)
			}
			if result.ParseErr != nil {
				t.Fatalf("[%s] malformed test output: %v", lang, result.ParseErr)
			}
			if err := validateRequiredLeafEvidence([]string{"TestParityFreshParse/" + lang}, result.Events); err != nil {
				t.Fatalf("[%s] %v", lang, err)
			}

			passed, failed, skipped := testOutcome(result.Events)
			t.Logf("[%s] passed=%d failed=%d skipped=%d", lang, passed, failed, skipped)

			if failed > 0 {
				names := failedTests(result.Events)
				for _, name := range names {
					out := testOutputFor(result.Events, name)
					t.Logf("[%s] FAIL %s:\n%s", lang, name, truncateTail(out, 1000))
				}
				t.Fatalf("[%s] %d test(s) failed", lang, failed)
			}

			if result.ExitCode != 0 {
				t.Fatalf("[%s] container exited with code %d", lang, result.ExitCode)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Utilities
// ---------------------------------------------------------------------------

// assertDockerAvailable skips the test if Docker is not reachable.
func assertDockerAvailable(t *testing.T) {
	t.Helper()
	if _, _, err := defaultRunner.runDockerCmd("info"); err != nil {
		t.Skipf("docker not available: %v", err)
	}
}

// splitLangs splits a comma-separated string into trimmed, non-empty names.
func splitLangs(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		name := strings.TrimSpace(part)
		if name != "" {
			out = append(out, name)
		}
	}
	return out
}
