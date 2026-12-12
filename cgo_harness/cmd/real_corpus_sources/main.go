package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

type lockEntry struct {
	Name    string   `json:"name"`
	RepoURL string   `json:"repo_url"`
	Commit  string   `json:"commit"`
	Subdir  string   `json:"subdir,omitempty"`
	Exts    []string `json:"extensions,omitempty"`
}

type sourcePlan struct {
	GeneratedFrom string         `json:"generated_from"`
	Root          string         `json:"root"`
	Apply         bool           `json:"apply"`
	Recursive     bool           `json:"recursive"`
	Languages     []sourceStatus `json:"languages"`
}

type sourceStatus struct {
	Language          string `json:"language"`
	RepoURL           string `json:"repo_url"`
	Commit            string `json:"commit"`
	Path              string `json:"path"`
	Exists            bool   `json:"exists"`
	GitDir            bool   `json:"git_dir"`
	Head              string `json:"head,omitempty"`
	RemoteURL         string `json:"remote_url,omitempty"`
	NeedsClone        bool   `json:"needs_clone"`
	NeedsRemoteUpdate bool   `json:"needs_remote_update"`
	NeedsFetch        bool   `json:"needs_fetch"`
	NeedsCheckout     bool   `json:"needs_checkout"`
	Command           string `json:"command,omitempty"`
	Error             string `json:"error,omitempty"`
}

func main() {
	var (
		lockPath    string
		root        string
		langsRaw    string
		langsFile   string
		outJSON     string
		outScript   string
		printScript bool
		apply       bool
		recursive   bool
	)
	flag.StringVar(&lockPath, "lock", "", "path to grammars/languages.lock")
	flag.StringVar(&root, "root", "", "external corpus source checkout root; default is ../gotreesitter-corpora/corpus_sources")
	flag.StringVar(&langsRaw, "langs", "all", "comma-separated languages, or all/all206/lock")
	flag.StringVar(&langsFile, "langs-file", "", "optional newline- or comma-separated language list")
	flag.StringVar(&outJSON, "out-json", "", "optional JSON plan/status path; stdout when no output option is set")
	flag.StringVar(&outScript, "out-script", "", "optional shell script path containing git checkout commands")
	flag.BoolVar(&printScript, "print-script", false, "print shell commands to stdout instead of JSON")
	flag.BoolVar(&apply, "apply", false, "run git clone/fetch/checkout operations")
	flag.BoolVar(&recursive, "recursive", false, "initialize nested submodules inside corpus repositories after checkout")
	flag.Parse()

	repoRoot, err := resolveRepoRoot()
	if err != nil {
		fatalf("resolve repo root: %v", err)
	}
	if err := os.Chdir(repoRoot); err != nil {
		fatalf("cd repo root: %v", err)
	}

	resolvedLock, err := resolveLockPath(lockPath)
	if err != nil {
		fatalf("resolve lock: %v", err)
	}
	resolvedRoot := resolveRoot(root, repoRoot)
	entries, err := parseLockFile(resolvedLock)
	if err != nil {
		fatalf("parse lock: %v", err)
	}
	names, err := selectLanguages(entries, langsRaw, langsFile)
	if err != nil {
		fatalf("select languages: %v", err)
	}
	plan := buildPlan(resolvedLock, resolvedRoot, entries, names, apply, recursive)
	var applyErr error
	if apply {
		applyErr = applyPlan(&plan)
	}
	if outScript != "" {
		if err := writeScript(outScript, plan.Languages); err != nil {
			fatalf("write script: %v", err)
		}
	}
	if printScript {
		if err := writeScript("-", plan.Languages); err != nil {
			fatalf("write script: %v", err)
		}
	}
	if outJSON != "" {
		if err := writeJSON(outJSON, plan); err != nil {
			fatalf("write json: %v", err)
		}
	}
	if outJSON == "" && outScript == "" && !printScript {
		if err := writeJSON("-", plan); err != nil {
			fatalf("write json: %v", err)
		}
	}
	if applyErr != nil {
		fmt.Fprintf(os.Stderr, "real_corpus_sources: %v\n", applyErr)
		os.Exit(1)
	}
}

func resolveLockPath(raw string) (string, error) {
	if strings.TrimSpace(raw) != "" {
		if _, err := os.Stat(raw); err != nil {
			return "", err
		}
		return raw, nil
	}
	for _, candidate := range []string{
		filepath.Join("grammars", "languages.lock"),
		filepath.Join("..", "grammars", "languages.lock"),
	} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("languages.lock not found")
}

func resolveRepoRoot() (string, error) {
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	root := strings.TrimSpace(string(out))
	if root == "" {
		return "", fmt.Errorf("empty git root")
	}
	return root, nil
}

func resolveRoot(raw string, repoRoot string) string {
	if strings.TrimSpace(raw) != "" {
		if filepath.IsAbs(raw) {
			return filepath.Clean(raw)
		}
		return filepath.Clean(filepath.Join(repoRoot, raw))
	}
	return filepath.Clean(filepath.Join(repoRoot, "..", "gotreesitter-corpora", "corpus_sources"))
}

func parseLockFile(path string) (map[string]lockEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	out := map[string]lockEntry{}
	scanner := bufio.NewScanner(f)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			return nil, fmt.Errorf("%s:%d: expected name repo commit", path, lineNo)
		}
		entry := lockEntry{Name: fields[0], RepoURL: fields[1], Commit: fields[2]}
		if len(fields) >= 4 {
			entry.Subdir = fields[3]
		}
		if len(fields) >= 5 {
			for _, ext := range strings.Split(fields[4], ",") {
				ext = strings.TrimSpace(ext)
				if ext != "" {
					entry.Exts = append(entry.Exts, ext)
				}
			}
		}
		out[entry.Name] = entry
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func selectLanguages(entries map[string]lockEntry, raw string, langsFile string) ([]string, error) {
	var names []string
	if strings.TrimSpace(langsFile) != "" {
		data, err := os.ReadFile(langsFile)
		if err != nil {
			return nil, err
		}
		names = parseLanguageList(string(data))
	} else {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.EqualFold(raw, "all") || strings.EqualFold(raw, "all206") || strings.EqualFold(raw, "lock") || strings.EqualFold(raw, "locked") {
			for name := range entries {
				names = append(names, name)
			}
		} else {
			names = parseLanguageList(raw)
		}
	}
	out := make([]string, 0, len(names))
	seen := map[string]bool{}
	for _, name := range names {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" || seen[name] {
			continue
		}
		if _, ok := entries[name]; !ok {
			return nil, fmt.Errorf("unknown language %q", name)
		}
		seen[name] = true
		out = append(out, name)
	}
	sort.Strings(out)
	return out, nil
}

func parseLanguageList(raw string) []string {
	raw = strings.ReplaceAll(raw, ",", "\n")
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(strings.SplitN(line, "#", 2)[0])
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func buildPlan(lockPath, root string, entries map[string]lockEntry, names []string, apply bool, recursive bool) sourcePlan {
	plan := sourcePlan{
		GeneratedFrom: lockPath,
		Root:          root,
		Apply:         apply,
		Recursive:     recursive,
		Languages:     make([]sourceStatus, 0, len(names)),
	}
	for _, name := range names {
		entry := entries[name]
		path := filepath.Clean(filepath.Join(root, name))
		status := inspectSourceUnderRoot(root, name, entry, path)
		status.Command = commandFor(status, recursive)
		plan.Languages = append(plan.Languages, status)
	}
	return plan
}

func inspectSource(name string, entry lockEntry, path string) sourceStatus {
	return inspectSourceUnderRoot(filepath.Dir(path), name, entry, path)
}

func inspectSourceUnderRoot(root string, name string, entry lockEntry, path string) sourceStatus {
	status := sourceStatus{
		Language: name,
		RepoURL:  entry.RepoURL,
		Commit:   entry.Commit,
		Path:     path,
	}
	if err := validateLanguageName(name); err != nil {
		status.Error = err.Error()
		return status
	}
	if root == "" {
		root = filepath.Dir(path)
	}
	st, statErr := os.Lstat(path)
	if statErr != nil && !os.IsNotExist(statErr) {
		status.Error = fmt.Sprintf("stat %s: %v", path, statErr)
		return status
	}
	if statErr == nil && st.Mode()&os.ModeSymlink != 0 {
		status.Exists = true
		status.Error = fmt.Sprintf("destination %s is a symlink; refusing to use it", path)
		return status
	}
	canonicalRoot, err := canonicalPath(root)
	if err != nil {
		status.Error = fmt.Sprintf("resolve corpus root %s: %v", root, err)
		return status
	}
	canonicalDest, err := canonicalPath(path)
	if err != nil {
		status.Error = fmt.Sprintf("resolve destination %s: %v", path, err)
		return status
	}
	if filepath.Dir(canonicalDest) != canonicalRoot || filepath.Base(canonicalDest) != name {
		status.Error = fmt.Sprintf("destination %s escapes corpus root %s", path, root)
		return status
	}
	if statErr != nil {
		status.NeedsClone = true
		return status
	}
	status.Exists = true
	if !st.IsDir() {
		status.Error = fmt.Sprintf("path exists but is not a git checkout: %s", path)
		return status
	}
	// Read HEAD and the remote only after verifying the exact checkout root;
	// HEAD/origin of an enclosing repository must never be borrowed.
	if !isExactGitCheckoutRoot(path) {
		status.Error = fmt.Sprintf("path %s exists but is not the intended git checkout root", path)
		return status
	}
	status.GitDir = true
	status.Head = gitOutput(path, "rev-parse", "HEAD")
	status.RemoteURL = gitOutput(path, "remote", "get-url", "origin")
	status.NeedsRemoteUpdate = strings.TrimSpace(entry.RepoURL) != "" && !sameGitRemote(status.RemoteURL, entry.RepoURL)
	status.NeedsFetch = status.NeedsRemoteUpdate || status.Head != entry.Commit
	status.NeedsCheckout = status.Head != "" && status.Head != entry.Commit
	return status
}

func validateLanguageName(name string) error {
	if name == "" || name == "." || name == ".." || strings.Contains(name, "/") || strings.Contains(name, "\\") || filepath.Base(name) != name {
		return fmt.Errorf("invalid language name %q: must be a single path component", name)
	}
	return nil
}

func canonicalPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved, nil
	}
	remainder := []string{}
	cur := abs
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		remainder = append([]string{filepath.Base(cur)}, remainder...)
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(append([]string{resolved}, remainder...)...), nil
		}
	}
	return abs, nil
}

func isExactGitCheckoutRoot(path string) bool {
	toplevel := gitOutput(path, "rev-parse", "--show-toplevel")
	if toplevel == "" {
		return false
	}
	canonicalDest, err := canonicalPath(path)
	if err != nil {
		return false
	}
	canonicalTop, err := canonicalPath(toplevel)
	if err != nil {
		return false
	}
	return canonicalDest == canonicalTop
}

func sameGitRemote(actual, expected string) bool {
	actual = strings.TrimSuffix(strings.TrimSpace(actual), ".git")
	expected = strings.TrimSuffix(strings.TrimSpace(expected), ".git")
	return actual != "" && actual == expected
}

func gitOutput(path string, args ...string) string {
	cmdArgs := append([]string{"-C", path}, args...)
	cmd := exec.Command("git", cmdArgs...)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func commandFor(status sourceStatus, recursive bool) string {
	if status.Error != "" {
		return rejectedCommand(status)
	}
	quotedPath := shellQuote(status.Path)
	quotedRepo := shellQuote(status.RepoURL)
	quotedCommit := shellQuote(status.Commit)
	recursiveStep := ""
	if recursive {
		recursiveStep = fmt.Sprintf(" && git -C %s submodule update --init --recursive", quotedPath)
	}
	if status.NeedsClone {
		if status.Exists && !status.GitDir {
			return rejectedCommand(status)
		}
		return fmt.Sprintf("mkdir -p %s && %s && git clone --filter=blob:none --no-checkout %s %s && git -C %s fetch --depth=1 origin %s && git -C %s checkout --detach FETCH_HEAD%s",
			shellQuote(filepath.Dir(status.Path)), checkoutCloneGuard(status.Path), quotedRepo, quotedPath, quotedPath, quotedCommit, quotedPath, recursiveStep)
	}
	guard := checkoutRootGuard(status.Path)
	remoteStep := ""
	if status.NeedsRemoteUpdate {
		remoteStep = fmt.Sprintf("git -C %s remote set-url origin %s && ", quotedPath, quotedRepo)
	}
	if status.NeedsFetch {
		return fmt.Sprintf("%s && %sgit -C %s fetch --depth=1 origin %s && git -C %s checkout --detach FETCH_HEAD%s",
			guard, remoteStep, quotedPath, quotedCommit, quotedPath, recursiveStep)
	}
	if recursive && status.GitDir {
		return fmt.Sprintf("%s && git -C %s submodule update --init --recursive", guard, quotedPath)
	}
	return ""
}

// checkoutRootGuard rejects a destination replaced by a symlink after
// script generation: the destination itself must not be a symlink and
// its physical location must remain the planned checkout (the intended
// child of the planned corpus root), for both the path and its git
// top-level. Comparing pwd -P of the path against pwd -P of the git
// top-level is not enough, since a symlink to another repository makes
// both sides resolve to that repository.
func checkoutRootGuard(path string) string {
	quotedPath := shellQuote(path)
	canonicalDest := canonicalPathOrClean(path)
	quotedDest := shellQuote(canonicalDest)
	return fmt.Sprintf("test ! -L %s && test \"$(cd %s && pwd -P)\" = %s && test \"$(cd \"$(git -C %s rev-parse --show-toplevel)\" && pwd -P)\" = %s", quotedPath, quotedPath, quotedDest, quotedPath, quotedDest)
}

// checkoutCloneGuard runs after the clone parent is created and before
// git clone mutates anything: the destination must not be a symlink and
// the physical parent must remain the planned corpus root.
func checkoutCloneGuard(path string) string {
	quotedPath := shellQuote(path)
	parent := filepath.Dir(path)
	canonicalParent := canonicalPathOrClean(parent)
	return fmt.Sprintf("test ! -L %s && test \"$(cd %s && pwd -P)\" = %s", quotedPath, shellQuote(parent), shellQuote(canonicalParent))
}

func canonicalPathOrClean(path string) string {
	if resolved, err := canonicalPath(path); err == nil {
		return resolved
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return filepath.Clean(abs)
}

// destinationStillIntended rechecks a destination immediately before
// applyPlan mutations: it must not be a symlink and its physical parent
// must be the planned corpus root with the language as its base name.
func destinationStillIntended(root, language, path string) error {
	st, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", path, err)
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("destination %s is a symlink; refusing to use it", path)
	}
	canonicalRoot := canonicalPathOrClean(root)
	canonicalDest := canonicalPathOrClean(path)
	if filepath.Dir(canonicalDest) != canonicalRoot || filepath.Base(canonicalDest) != language {
		return fmt.Errorf("destination %s escapes corpus root %s", path, root)
	}
	return nil
}

func rejectedCommand(status sourceStatus) string {
	msg := status.Error
	if msg == "" {
		msg = fmt.Sprintf("path exists but is not a git checkout: %s", status.Path)
	}
	return fmt.Sprintf("printf '%%s\\n' %s >&2; false", shellQuote("real_corpus_sources: "+msg))
}

func applyPlan(plan *sourcePlan) error {
	if err := os.MkdirAll(plan.Root, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", plan.Root, err)
	}
	var failures []string
	for i := range plan.Languages {
		status := &plan.Languages[i]
		if err := applyOne(plan, status); err != nil {
			failures = append(failures, fmt.Sprintf("%s: %s", status.Language, status.Error))
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("apply failed for %d language(s): %s", len(failures), strings.Join(failures, "; "))
	}
	return nil
}

func applyOne(plan *sourcePlan, status *sourceStatus) error {
	entry := lockEntry{RepoURL: status.RepoURL, Commit: status.Commit}
	// Revalidate immediately before any mutation so a destination changed
	// since planning cannot redirect git commands at the enclosing repo.
	fresh := inspectSourceUnderRoot(plan.Root, status.Language, entry, status.Path)
	if fresh.Error != "" {
		*status = fresh
		status.Command = commandFor(fresh, plan.Recursive)
		return fmt.Errorf("%s", fresh.Error)
	}
	*status = fresh
	status.Command = commandFor(fresh, plan.Recursive)
	if err := destinationStillIntended(plan.Root, status.Language, status.Path); err != nil {
		status.Error = err.Error()
		return err
	}
	needsFetchOrClone := fresh.NeedsClone || fresh.NeedsFetch
	if fresh.NeedsClone {
		if err := runGit("clone", "--filter=blob:none", "--no-checkout", status.RepoURL, status.Path); err != nil {
			status.Error = err.Error()
			return err
		}
	} else if fresh.NeedsRemoteUpdate {
		if err := runGit("-C", status.Path, "remote", "set-url", "origin", status.RepoURL); err != nil {
			status.Error = err.Error()
			return err
		}
	}
	if needsFetchOrClone {
		if err := runGit("-C", status.Path, "fetch", "--depth=1", "origin", status.Commit); err != nil {
			status.Error = err.Error()
			return err
		}
		if err := runGit("-C", status.Path, "checkout", "--detach", "FETCH_HEAD"); err != nil {
			status.Error = err.Error()
			return err
		}
	}
	if plan.Recursive {
		if err := runGit("-C", status.Path, "submodule", "update", "--init", "--recursive"); err != nil {
			status.Error = err.Error()
			return err
		}
	}
	updated := inspectSourceUnderRoot(plan.Root, status.Language, entry, status.Path)
	if updated.Error != "" {
		*status = updated
		status.Error = updated.Error
		status.Command = commandFor(updated, plan.Recursive)
		return fmt.Errorf("%s", updated.Error)
	}
	updated.Command = ""
	*status = updated
	return nil
}

func runGit(args ...string) error {
	cmd := exec.Command("git", args...)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	msg := strings.TrimSpace(string(out))
	if msg == "" {
		msg = err.Error()
	}
	return fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
}

func writeJSON(path string, plan sourcePlan) error {
	data, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if path == "-" {
		_, err = os.Stdout.Write(data)
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func writeScript(path string, statuses []sourceStatus) error {
	var b strings.Builder
	b.WriteString("#!/usr/bin/env bash\nset -euo pipefail\n\n")
	for _, status := range statuses {
		if status.Command == "" {
			continue
		}
		fmt.Fprintf(&b, "%s || exit 1\n", status.Command)
	}
	data := []byte(b.String())
	if path == "-" {
		_, err := os.Stdout.Write(data)
		return err
	}
	return os.WriteFile(path, data, 0o755)
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "real_corpus_sources: "+format+"\n", args...)
	os.Exit(1)
}
