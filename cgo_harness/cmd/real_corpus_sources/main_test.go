package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSelectLanguagesFromLock(t *testing.T) {
	entries := map[string]lockEntry{
		"go":     {Name: "go", RepoURL: "https://example.invalid/go", Commit: "abc"},
		"python": {Name: "python", RepoURL: "https://example.invalid/python", Commit: "def"},
	}
	got, err := selectLanguages(entries, "python,go,go", "")
	if err != nil {
		t.Fatalf("selectLanguages: %v", err)
	}
	if strings.Join(got, ",") != "go,python" {
		t.Fatalf("languages=%#v", got)
	}
	if _, err := selectLanguages(entries, "ruby", ""); err == nil {
		t.Fatal("expected unknown language error")
	}
}

func TestSelectLanguagesFromFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "langs.txt")
	if err := os.WriteFile(path, []byte("python\n# comment\ngo,rust\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	entries := map[string]lockEntry{
		"go":     {Name: "go", RepoURL: "https://example.invalid/go", Commit: "abc"},
		"python": {Name: "python", RepoURL: "https://example.invalid/python", Commit: "def"},
		"rust":   {Name: "rust", RepoURL: "https://example.invalid/rust", Commit: "123"},
	}
	got, err := selectLanguages(entries, "", path)
	if err != nil {
		t.Fatalf("selectLanguages: %v", err)
	}
	if strings.Join(got, ",") != "go,python,rust" {
		t.Fatalf("languages=%#v", got)
	}
}

func TestBuildPlanProducesSourceCheckoutCommands(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "corpus_sources")
	entries := map[string]lockEntry{
		"go": {Name: "go", RepoURL: "https://example.invalid/go", Commit: "abc123"},
	}
	plan := buildPlan("languages.lock", root, entries, []string{"go"}, false, false)
	if len(plan.Languages) != 1 {
		t.Fatalf("languages=%d", len(plan.Languages))
	}
	status := plan.Languages[0]
	if !status.NeedsClone || !strings.Contains(status.Command, "git clone --filter=blob:none --no-checkout") {
		t.Fatalf("status=%+v", status)
	}
	if !strings.Contains(status.Command, "abc123") || !strings.Contains(status.Command, "https://example.invalid/go") {
		t.Fatalf("command missing source details: %s", status.Command)
	}
	if strings.Contains(status.Command, "submodule update --init --recursive") {
		t.Fatalf("default command should not initialize submodules: %s", status.Command)
	}

	recursivePlan := buildPlan("languages.lock", root, entries, []string{"go"}, false, true)
	if !strings.Contains(recursivePlan.Languages[0].Command, "submodule update --init --recursive") {
		t.Fatalf("explicit recursive command missing submodule update: %s", recursivePlan.Languages[0].Command)
	}
}

func TestCommandForUpdatesWrongRemoteBeforeFetch(t *testing.T) {
	status := sourceStatus{
		RepoURL:           "https://example.invalid/new-corpus.git",
		Commit:            "abc123",
		Path:              filepath.Join("corpus_sources", "go"),
		Exists:            true,
		GitDir:            true,
		Head:              "old123",
		RemoteURL:         "https://example.invalid/old-grammar",
		NeedsRemoteUpdate: true,
		NeedsFetch:        true,
		NeedsCheckout:     true,
	}
	command := commandFor(status, false)
	if !strings.Contains(command, "remote set-url origin 'https://example.invalid/new-corpus.git'") {
		t.Fatalf("command missing remote update: %s", command)
	}
	if !strings.Contains(command, "fetch --depth=1 origin 'abc123'") || !strings.Contains(command, "checkout --detach FETCH_HEAD") {
		t.Fatalf("command missing fetch/checkout: %s", command)
	}
	if !sameGitRemote("https://example.invalid/new-corpus.git", "https://example.invalid/new-corpus") {
		t.Fatal("sameGitRemote should ignore .git suffix")
	}
}

func TestWriteScriptOmitsReadyLanguages(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "add.sh")
	statuses := []sourceStatus{
		{Language: "go", Command: "git clone --filter=blob:none --no-checkout https://example.invalid/go corpus_sources/go"},
		{Language: "python"},
	}
	if err := writeScript(path, statuses); err != nil {
		t.Fatalf("writeScript: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, "git clone --filter=blob:none --no-checkout https://example.invalid/go corpus_sources/go") {
		t.Fatalf("script missing command:\n%s", text)
	}
	if strings.Contains(text, "python") {
		t.Fatalf("script should omit ready languages:\n%s", text)
	}
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeTestFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func initTestRepo(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, path, "init")
	gitRun(t, path, "config", "user.email", "test@example.invalid")
	gitRun(t, path, "config", "user.name", "Test")
	gitRun(t, path, "config", "commit.gpgsign", "false")
	gitRun(t, path, "config", "protocol.file.allow", "always")
}

func commitTestRepo(t *testing.T, dir string, message string) string {
	t.Helper()
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-m", message)
	return gitRun(t, dir, "rev-parse", "HEAD")
}

func gitState(t *testing.T, dir string) (head string, branch string, origin string) {
	t.Helper()
	head = gitRun(t, dir, "rev-parse", "HEAD")
	branch = gitRun(t, dir, "symbolic-ref", "--short", "HEAD")
	origin = gitRun(t, dir, "remote", "get-url", "origin")
	return head, branch, origin
}

func assertGitStateUnchanged(t *testing.T, dir string, head string, branch string, origin string) {
	t.Helper()
	gotHead, gotBranch, gotOrigin := gitState(t, dir)
	if gotHead != head || gotBranch != branch || gotOrigin != origin {
		t.Fatalf("repo mutated: head %s->%s branch %s->%s origin %s->%s", head, gotHead, branch, gotBranch, origin, gotOrigin)
	}
}

func buildTestBinary(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "real_corpus_sources")
	cmd := exec.Command("go", "build", "-buildvcs=false", "-o", out, ".")
	data, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build: %v\n%s", err, data)
	}
	return out
}

func runTestBinary(t *testing.T, bin string, args ...string) (int, string, string) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=safe.directory", "GIT_CONFIG_VALUE_0=*")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		exitErr, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("run binary: %v", err)
		}
		code = exitErr.ExitCode()
	}
	return code, stdout.String(), stderr.String()
}

func readPlanJSON(t *testing.T, path string) sourcePlan {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var plan sourcePlan
	if err := json.Unmarshal(data, &plan); err != nil {
		t.Fatalf("parse json plan: %v\n%s", err, data)
	}
	return plan
}

func makeParentRepo(t *testing.T) (parent string, head string, branch string, origin string) {
	t.Helper()
	parent = filepath.Join(t.TempDir(), "parent")
	initTestRepo(t, parent)
	writeTestFile(t, filepath.Join(parent, "tracked.txt"), "tracked\n")
	writeTestFile(t, filepath.Join(parent, "corpus_sources", "go", "tracked.txt"), "ordinary directory in parent repo\n")
	head = commitTestRepo(t, parent, "initial")
	gitRun(t, parent, "remote", "add", "origin", "https://example.invalid/parent.git")
	_, branch, origin = gitState(t, parent)
	return parent, head, branch, origin
}

func TestApplyPlanRequiresExactCheckoutRoot(t *testing.T) {
	t.Run("OrdinaryNestedDirectoryRejectedDirectAndScript", func(t *testing.T) {
		parent, head, branch, origin := makeParentRepo(t)
		root := filepath.Join(parent, "corpus_sources")
		entries := map[string]lockEntry{
			"go": {Name: "go", RepoURL: "https://example.invalid/corpus-go.git", Commit: strings.Repeat("0", 40)},
		}
		plan := buildPlan("languages.lock", root, entries, []string{"go"}, true, false)
		status := plan.Languages[0]
		if status.Error == "" {
			t.Fatalf("ordinary nested directory was not rejected: status=%+v", status)
		}
		if status.GitDir || status.Head != "" || status.RemoteURL != "" {
			t.Fatalf("parent repo metadata leaked into rejected status: %+v", status)
		}
		if strings.Contains(status.Command, "clone") || strings.Contains(status.Command, "fetch") || strings.Contains(status.Command, "remote set-url") {
			t.Fatalf("rejected destination produced a mutating command: %s", status.Command)
		}
		if !strings.Contains(status.Command, "false") {
			t.Fatalf("rejected destination command should fail explicitly: %q", status.Command)
		}
		if err := applyPlan(&plan); err == nil {
			t.Fatal("applyPlan returned nil error for rejected ordinary directory")
		}
		if plan.Languages[0].Error == "" {
			t.Fatalf("applyPlan did not report rejection: %+v", plan.Languages[0])
		}
		assertGitStateUnchanged(t, parent, head, branch, origin)

		scriptPlan := buildPlan("languages.lock", root, entries, []string{"go"}, true, false)
		scriptPath := filepath.Join(t.TempDir(), "apply.sh")
		if err := writeScript(scriptPath, scriptPlan.Languages); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", scriptPath)
		cmd.Dir = parent
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("generated script succeeded for rejected destination:\n%s", out)
		}
		assertGitStateUnchanged(t, parent, head, branch, origin)
	})

	t.Run("GenuineNestedCheckoutAccepted", func(t *testing.T) {
		upstream := filepath.Join(t.TempDir(), "upstream")
		initTestRepo(t, upstream)
		writeTestFile(t, filepath.Join(upstream, "file.txt"), "upstream\n")
		upstreamHead := commitTestRepo(t, upstream, "upstream")
		root := filepath.Join(t.TempDir(), "corpus_sources")
		checkout := filepath.Join(root, "go")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		gitRun(t, "", "clone", upstream, checkout)
		entries := map[string]lockEntry{
			"go": {Name: "go", RepoURL: upstream, Commit: upstreamHead},
		}
		plan := buildPlan("languages.lock", root, entries, []string{"go"}, true, false)
		status := plan.Languages[0]
		if status.Error != "" || !status.GitDir || status.Head != upstreamHead {
			t.Fatalf("genuine nested checkout not accepted: %+v", status)
		}
	})

	t.Run("LinkedWorktreeAccepted", func(t *testing.T) {
		upstream := filepath.Join(t.TempDir(), "upstream")
		initTestRepo(t, upstream)
		writeTestFile(t, filepath.Join(upstream, "file.txt"), "upstream\n")
		upstreamHead := commitTestRepo(t, upstream, "upstream")
		root := filepath.Join(t.TempDir(), "corpus_sources")
		checkout := filepath.Join(root, "go")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		gitRun(t, upstream, "worktree", "add", "--detach", checkout, upstreamHead)
		entries := map[string]lockEntry{
			"go": {Name: "go", RepoURL: upstream, Commit: upstreamHead},
		}
		plan := buildPlan("languages.lock", root, entries, []string{"go"}, true, false)
		status := plan.Languages[0]
		if status.Error != "" || !status.GitDir || status.Head != upstreamHead {
			t.Fatalf("linked worktree not accepted: %+v", status)
		}
	})

	t.Run("AbsentDestination", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "corpus_sources")
		entries := map[string]lockEntry{
			"go": {Name: "go", RepoURL: "https://example.invalid/go.git", Commit: strings.Repeat("a", 40)},
		}
		plan := buildPlan("languages.lock", root, entries, []string{"go"}, true, false)
		status := plan.Languages[0]
		if status.Error != "" || status.Exists || !status.NeedsClone {
			t.Fatalf("absent destination should be cloneable: %+v", status)
		}
		if !strings.Contains(status.Command, "git clone") {
			t.Fatalf("absent destination command should clone: %s", status.Command)
		}
	})

	t.Run("SymlinkEscapeRejected", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), "outside")
		initTestRepo(t, outside)
		writeTestFile(t, filepath.Join(outside, "file.txt"), "outside\n")
		outsideHead := commitTestRepo(t, outside, "outside")
		gitRun(t, outside, "remote", "add", "origin", "https://example.invalid/outside.git")
		head0, branch0, origin0 := gitState(t, outside)
		_ = outsideHead
		root := filepath.Join(t.TempDir(), "corpus_sources")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(root, "go")); err != nil {
			t.Fatal(err)
		}
		upstream := filepath.Join(t.TempDir(), "upstream")
		initTestRepo(t, upstream)
		writeTestFile(t, filepath.Join(upstream, "file.txt"), "upstream\n")
		upstreamHead := commitTestRepo(t, upstream, "upstream")
		entries := map[string]lockEntry{
			"go": {Name: "go", RepoURL: upstream, Commit: upstreamHead},
		}
		plan := buildPlan("languages.lock", root, entries, []string{"go"}, true, false)
		status := plan.Languages[0]
		if status.Error == "" || !strings.Contains(status.Error, "symlink") {
			t.Fatalf("symlink destination was not rejected: %+v", status)
		}
		if status.GitDir || status.Head != "" {
			t.Fatalf("symlink target metadata leaked into status: %+v", status)
		}
		if err := applyPlan(&plan); err == nil {
			t.Fatal("applyPlan returned nil error for symlink destination")
		}
		if plan.Languages[0].Error == "" {
			t.Fatalf("applyPlan did not report symlink rejection: %+v", plan.Languages[0])
		}
		assertGitStateUnchanged(t, outside, head0, branch0, origin0)
	})

	t.Run("ChangedDestinationBetweenPlanningAndExecution", func(t *testing.T) {
		parent, head, branch, origin := makeParentRepo(t)
		root := filepath.Join(parent, "corpus_sources")
		goDir := filepath.Join(root, "go")
		if err := os.RemoveAll(goDir); err != nil {
			t.Fatal(err)
		}
		entries := map[string]lockEntry{
			"go": {Name: "go", RepoURL: "https://example.invalid/corpus-go.git", Commit: strings.Repeat("0", 40)},
		}
		plan := buildPlan("languages.lock", root, entries, []string{"go"}, true, false)
		if !plan.Languages[0].NeedsClone {
			t.Fatalf("expected cloneable absent destination: %+v", plan.Languages[0])
		}
		writeTestFile(t, filepath.Join(goDir, "marker.txt"), "do not touch\n")
		if err := applyPlan(&plan); err == nil {
			t.Fatal("applyPlan returned nil error for changed destination")
		}
		status := plan.Languages[0]
		if status.Error == "" || !strings.Contains(status.Error, "not the intended git checkout root") {
			t.Fatalf("changed destination was not revalidated as rejected: %+v", status)
		}
		data, err := os.ReadFile(filepath.Join(goDir, "marker.txt"))
		if err != nil || string(data) != "do not touch\n" {
			t.Fatalf("marker file changed: %q err=%v", data, err)
		}
		assertGitStateUnchanged(t, parent, head, branch, origin)
	})
}

func TestApplyPlanPreservesFailuresAndExitsNonzero(t *testing.T) {
	upstream := filepath.Join(t.TempDir(), "upstream")
	initTestRepo(t, upstream)
	writeTestFile(t, filepath.Join(upstream, "file.txt"), "upstream\n")
	upstreamHead := commitTestRepo(t, upstream, "upstream")
	badRepo := filepath.Join(t.TempDir(), "no-such-repo")
	entries := map[string]lockEntry{
		"go":     {Name: "go", RepoURL: upstream, Commit: upstreamHead},
		"python": {Name: "python", RepoURL: badRepo, Commit: strings.Repeat("1", 40)},
	}
	root := filepath.Join(t.TempDir(), "corpus_sources")
	plan := buildPlan("languages.lock", root, entries, []string{"go", "python"}, true, false)
	if err := applyPlan(&plan); err == nil {
		t.Fatal("applyPlan returned nil error despite a failed language operation")
	}
	byLang := map[string]sourceStatus{}
	for _, status := range plan.Languages {
		byLang[status.Language] = status
	}
	if byLang["go"].Error != "" || byLang["go"].Head != upstreamHead {
		t.Fatalf("successful language not preserved: %+v", byLang["go"])
	}
	if byLang["python"].Error == "" {
		t.Fatalf("failed language error was not preserved: %+v", byLang["python"])
	}

	lockPath := filepath.Join(t.TempDir(), "languages.lock")
	writeTestFile(t, lockPath, "go "+upstream+" "+upstreamHead+"\npython "+badRepo+" "+strings.Repeat("1", 40)+"\n")
	bin := buildTestBinary(t)

	binaryRoot := filepath.Join(t.TempDir(), "binary_corpus")
	outJSON := filepath.Join(t.TempDir(), "plan.json")
	code, _, _ := runTestBinary(t, bin, "-lock", lockPath, "-root", binaryRoot, "-langs", "go,python", "-apply", "-out-json", outJSON)
	if code == 0 {
		t.Fatal("binary exited 0 despite a failed language operation")
	}
	jsonPlan := readPlanJSON(t, outJSON)
	jsonByLang := map[string]sourceStatus{}
	for _, status := range jsonPlan.Languages {
		jsonByLang[status.Language] = status
	}
	if jsonByLang["go"].Error != "" || jsonByLang["go"].Head != upstreamHead {
		t.Fatalf("json success status wrong: %+v", jsonByLang["go"])
	}
	if jsonByLang["python"].Error == "" {
		t.Fatalf("json failure status missing error: %+v", jsonByLang["python"])
	}

	scriptRoot := filepath.Join(t.TempDir(), "script_corpus")
	scriptPath := filepath.Join(t.TempDir(), "apply.sh")
	code, _, stderr := runTestBinary(t, bin, "-lock", lockPath, "-root", scriptRoot, "-langs", "go,python", "-apply", "-out-script", scriptPath)
	if code == 0 {
		t.Fatal("script-only binary exited 0 despite a failed language operation")
	}
	if !strings.Contains(stderr, "python") {
		t.Fatalf("script-only stderr summary missing failed language: %q", stderr)
	}
	if _, err := os.Stat(scriptPath); err != nil {
		t.Fatalf("script output was not written before nonzero exit: %v", err)
	}
}

func TestRecursiveMatchingCheckout(t *testing.T) {
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	base := t.TempDir()
	subOrigin := filepath.Join(base, "sub-origin")
	initTestRepo(t, subOrigin)
	writeTestFile(t, filepath.Join(subOrigin, "sub.txt"), "submodule content\n")
	commitTestRepo(t, subOrigin, "submodule")

	parentOrigin := filepath.Join(base, "parent-origin")
	initTestRepo(t, parentOrigin)
	writeTestFile(t, filepath.Join(parentOrigin, "main.txt"), "main\n")
	commitTestRepo(t, parentOrigin, "main")
	gitRun(t, parentOrigin, "-c", "protocol.file.allow=always", "submodule", "add", subOrigin, "sub")
	parentHead := commitTestRepo(t, parentOrigin, "add submodule")

	root := filepath.Join(base, "corpus_sources")
	checkout := filepath.Join(root, "go")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, "", "-c", "protocol.file.allow=always", "clone", parentOrigin, checkout)
	subFile := filepath.Join(checkout, "sub", "sub.txt")
	if _, err := os.Stat(subFile); !os.IsNotExist(err) {
		t.Fatalf("submodule should start uninitialized, stat err=%v", err)
	}

	entries := map[string]lockEntry{
		"go": {Name: "go", RepoURL: parentOrigin, Commit: parentHead},
	}
	plan := buildPlan("languages.lock", root, entries, []string{"go"}, true, true)
	status := plan.Languages[0]
	if status.Error != "" || !status.GitDir || status.NeedsFetch || status.NeedsRemoteUpdate {
		t.Fatalf("matching checkout misclassified: %+v", status)
	}
	if !strings.Contains(status.Command, "submodule update --init --recursive") {
		t.Fatalf("matching recursive checkout command missing submodule update: %q", status.Command)
	}
	if strings.Contains(status.Command, "fetch") || strings.Contains(status.Command, "clone") || strings.Contains(status.Command, "remote set-url") {
		t.Fatalf("matching recursive checkout should not fetch/clone: %s", status.Command)
	}

	if err := applyPlan(&plan); err != nil {
		t.Fatalf("direct recursive applyPlan returned error: %v status=%+v", err, plan.Languages[0])
	}
	if plan.Languages[0].Error != "" {
		t.Fatalf("direct recursive apply failed: %+v", plan.Languages[0])
	}
	data, err := os.ReadFile(subFile)
	if err != nil || string(data) != "submodule content\n" {
		t.Fatalf("direct recursive apply did not initialize submodule: %q err=%v", data, err)
	}

	gitRun(t, checkout, "submodule", "deinit", "-f", "sub")
	scriptPlan := buildPlan("languages.lock", root, entries, []string{"go"}, true, true)
	scriptPath := filepath.Join(base, "apply.sh")
	if err := writeScript(scriptPath, scriptPlan.Languages); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", scriptPath)
	cmd.Dir = base
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated recursive script failed: %v\n%s", err, out)
	}
	data, err = os.ReadFile(subFile)
	if err != nil || string(data) != "submodule content\n" {
		t.Fatalf("generated recursive script did not initialize submodule: %q err=%v", data, err)
	}

	gitRun(t, checkout, "submodule", "deinit", "-f", "sub")
	lockPath := filepath.Join(base, "languages.lock")
	writeTestFile(t, lockPath, "go "+parentOrigin+" "+parentHead+"\n")
	bin := buildTestBinary(t)
	outJSON := filepath.Join(base, "plan.json")
	code, _, _ := runTestBinary(t, bin, "-lock", lockPath, "-root", root, "-langs", "go", "-apply", "-recursive", "-out-json", outJSON)
	if code != 0 {
		t.Fatalf("binary recursive matching apply exited %d", code)
	}
	data, err = os.ReadFile(subFile)
	if err != nil || string(data) != "submodule content\n" {
		t.Fatalf("binary recursive apply did not initialize submodule: %q err=%v", data, err)
	}
	jsonPlan := readPlanJSON(t, outJSON)
	if len(jsonPlan.Languages) != 1 || jsonPlan.Languages[0].Error != "" {
		t.Fatalf("binary json status wrong: %+v", jsonPlan.Languages)
	}
}
