//go:build cgo && treesitter_c_parity

// Command gts_grammar_receipt emits one gts-grammar-receipt/v1 JSON file for
// one grammar. It is built and run in the cgo harness Docker image so the
// recorded C identity and parity evidence use the locked oracle toolchain.
//
// Relative paths: run changes the working directory to -repo-root before it
// reads or writes anything, so a relative -out, -corpus-root, or -corpus-lock
// resolves against the repository root, not against the directory where the
// command started. -repo-root itself resolves against the starting directory.
// Use absolute paths to avoid the difference. The Lean receipt also sets the
// GTS_PARITY_EXTRA_LOCK environment variable for the whole process.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	cgo_harness "github.com/odvcencio/gotreesitter/cgo_harness"
	"github.com/odvcencio/gotreesitter/cgo_harness/internal/editsession"
	"github.com/odvcencio/gotreesitter/grammars"
	leanpkg "github.com/odvcencio/gotreesitter/grammars/lean"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified"
	"github.com/odvcencio/gotreesitter/internal/grammarreceipt"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

const (
	defaultCorpusRoot = "/corpus_sources"
	maxCorpusFiles    = 4
	maxCorpusFileSize = 1 << 10
)

var cohortOne = map[string]bool{
	"go":       true,
	"c_sharp":  true,
	"elixir":   true,
	"html":     true,
	"markdown": true,
	"php":      true,
	"python":   true,
}

var cohortFourE = map[string]bool{"ada": true, "apex": true, "jsdoc": true, "meson": true}

func main() {
	var grammarName, outputPath, repoRoot, corpusRoot, corpusLock, expectedLockSHA, leanOracleLock, gotreesitterCommit string
	var gitTreeDirty bool
	var recordTimeout bool
	var timeoutLimit string
	flag.StringVar(&grammarName, "grammar", "", "one grammar name (required)")
	flag.StringVar(&outputPath, "out", "", "receipt JSON output path (required); a relative path resolves against -repo-root")
	flag.StringVar(&repoRoot, "repo-root", "..", "gotreesitter repository root (resolved against the starting directory; the command then changes into it)")
	flag.StringVar(&corpusRoot, "corpus-root", defaultCorpusRoot, "pinned corpus source checkout root; a relative path resolves against -repo-root")
	flag.StringVar(&corpusLock, "corpus-lock", "", "corpus_sources.lock path (required); a relative path resolves against -repo-root")
	flag.StringVar(&expectedLockSHA, "corpus-lock-sha256", "", "expected SHA-256 for the complete corpus lock")
	flag.StringVar(&leanOracleLock, "lean-c-oracle-lock", "", "extra C grammar lock for Lean 4")
	flag.StringVar(&gotreesitterCommit, "gotreesitter-commit", "", "host-verified gotreesitter Git commit")
	flag.BoolVar(&gitTreeDirty, "git-tree-dirty", false, "whether the host worktree had changes")
	flag.BoolVar(&recordTimeout, "record-timeout", false, "write an explicit timeout receipt without running parity")
	flag.StringVar(&timeoutLimit, "time-limit", "", "per-grammar wall-time limit recorded for a timeout receipt")
	flag.Parse()
	if flag.NArg() != 0 || grammarName == "" || outputPath == "" || corpusLock == "" {
		flag.Usage()
		os.Exit(2)
	}
	var err error
	if recordTimeout {
		if timeoutLimit == "" {
			fmt.Fprintln(os.Stderr, "gts_grammar_receipt: -time-limit is required with -record-timeout")
			os.Exit(2)
		}
		err = writeTimeoutReceipt(grammarName, outputPath, repoRoot, corpusRoot, corpusLock, expectedLockSHA, leanOracleLock, gotreesitterCommit, gitTreeDirty, timeoutLimit)
	} else {
		err = run(grammarName, outputPath, repoRoot, corpusRoot, corpusLock, expectedLockSHA, leanOracleLock, gotreesitterCommit, gitTreeDirty)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "gts_grammar_receipt:", err)
		os.Exit(1)
	}
}

func isUnavailableCorpusSample(err error, corpusRoot, name string) bool {
	if err == nil {
		return false
	}
	if strings.Contains(err.Error(), "no corpus files selected for "+name) {
		return true
	}
	var pathErr *os.PathError
	if !errors.As(err, &pathErr) || !errors.Is(err, os.ErrNotExist) {
		return false
	}
	grammarRoot, err := filepath.Abs(filepath.Join(corpusRoot, name))
	if err != nil {
		return false
	}
	missingPath, err := filepath.Abs(pathErr.Path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(grammarRoot, missingPath)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func run(name, outputPath, repoRoot, corpusRoot, corpusLock, expectedLockSHA, leanOracleLock, gotreesitterCommit string, gitTreeDirty bool) error {
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		return fmt.Errorf("resolve repository root: %w", err)
	}
	if err := os.Chdir(root); err != nil {
		return fmt.Errorf("change to repository root: %w", err)
	}
	name = strings.TrimSpace(name)
	entry, ok := findGrammar(name)
	if !ok {
		return fmt.Errorf("unknown grammar %q", name)
	}
	lang := entry.Language()
	if lang == nil {
		return fmt.Errorf("grammar %q returned a nil language", name)
	}
	top50Ranks, err := loadTop50Ranks(root)
	if err != nil {
		return err
	}
	if name == "lean" {
		if strings.TrimSpace(leanOracleLock) == "" {
			return errors.New("Lean receipt requires -lean-c-oracle-lock")
		}
		if err := os.Setenv("GTS_PARITY_EXTRA_LOCK", leanOracleLock); err != nil {
			return fmt.Errorf("set Lean C oracle lock: %w", err)
		}
	}

	head := strings.TrimSpace(gotreesitterCommit)
	if head == "" {
		var err error
		head, gitTreeDirty, err = gitIdentity(root)
		if err != nil {
			return err
		}
	}
	if !validGitCommit(head) {
		return fmt.Errorf("gotreesitter commit %q is not a full Git commit", head)
	}
	blobPath, err := grammarBlobPath(root, name)
	if err != nil {
		return err
	}
	blobSHA, err := hashFile(blobPath)
	if err != nil {
		return fmt.Errorf("hash grammar blob %s: %w", blobPath, err)
	}

	manifest, err := cgo_harness.MaterializeForestCorpusManifest(cgo_harness.ForestCorpusMaterializeOptions{
		GotreesitterRevision: head,
		CorpusLockPath:       corpusLock,
		CorpusRoot:           corpusRoot,
		Languages:            []string{name},
		RegistryExtensions:   map[string][]string{name: entry.Extensions},
		Selection: cgo_harness.ForestCorpusSelection{
			Order: "largest", MaxFiles: maxCorpusFiles, MaxFileBytes: maxCorpusFileSize,
		},
	})
	corpusUnavailableReason := ""
	if err != nil {
		if !isUnavailableCorpusSample(err, corpusRoot, name) {
			return fmt.Errorf("select pinned corpus: %w", err)
		}
		var emptyErr error
		manifest, emptyErr = emptyCorpusManifest(head, corpusLock)
		if emptyErr != nil {
			return emptyErr
		}
		corpusUnavailableReason = err.Error()
	}
	if expectedLockSHA != "" && !strings.EqualFold(manifest.CorpusLock.SHA256, strings.TrimSpace(expectedLockSHA)) {
		return fmt.Errorf("corpus lock sha256 %s, want %s", manifest.CorpusLock.SHA256, expectedLockSHA)
	}
	corpusJSON, err := json.Marshal(manifest)
	if err != nil {
		return fmt.Errorf("encode corpus manifest identity: %w", err)
	}
	files := make([]selectedFile, 0, len(manifest.Files))
	for _, file := range manifest.Files {
		path := filepath.Join(corpusRoot, name, filepath.FromSlash(file.Path))
		source, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read selected corpus %s: %w", file.Path, err)
		}
		files = append(files, selectedFile{identity: file, path: path, source: source})
	}
	sort.Slice(files, func(i, j int) bool {
		if len(files[i].source) != len(files[j].source) {
			return len(files[i].source) > len(files[j].source)
		}
		return files[i].identity.Path < files[j].identity.Path
	})

	cIdentity, err := cgo_harness.COracleIdentity(name)
	if err != nil {
		return fmt.Errorf("load locked C oracle identity: %w", err)
	}
	cLang, err := cgo_harness.COracleLanguage(name)
	if err != nil {
		return fmt.Errorf("load locked C grammar: %w", err)
	}
	cParser := sitter.NewParser()
	defer cParser.Close()
	if err := cParser.SetLanguage(cLang); err != nil {
		return fmt.Errorf("set locked C grammar: %w", err)
	}

	route, err := routeProbe(entry, lang)
	if err != nil {
		return fmt.Errorf("classify compact route: %w", err)
	}
	cohort := graduationCohort(name, lang, route.Status, top50Ranks)
	if cohort == "" {
		return fmt.Errorf("could not classify graduation cohort for %q", name)
	}
	goParser := newGoParser(lang)

	corpus := grammarreceipt.CorpusIdentity{
		LockPath: filepath.Base(corpusLock), LockSHA256: manifest.CorpusLock.SHA256,
		ManifestSHA256: sha256String(corpusJSON),
		Selection:      grammarreceipt.CorpusSelection{Order: "largest", MaxFiles: maxCorpusFiles, MaxFileBytes: maxCorpusFileSize},
	}
	for _, file := range files {
		corpus.Files = append(corpus.Files, grammarreceipt.CorpusFile{
			Repository: file.identity.Repository, Revision: file.identity.Revision,
			Path: file.identity.Path, Bytes: file.identity.Bytes, SHA256: file.identity.SHA256,
		})
	}

	fresh := freshParity(entry, lang, route, files, goParser, cParser)
	if corpusUnavailableReason != "" && fresh.FirstFailure != nil {
		fresh.FirstFailure.Error = corpusUnavailableReason
	}
	addCorpusRouteSamples(&route, fresh.Files)
	incremental, invariant := incrementalGate(entry, lang, files, goParser, cParser)
	if corpusUnavailableReason != "" {
		if incremental.FirstFailure != nil {
			incremental.FirstFailure.Error = corpusUnavailableReason
		}
		if len(invariant.Failures) > 0 {
			invariant.Failures[0].Error = corpusUnavailableReason
		}
	}
	for _, file := range fresh.Files {
		if !file.RootCoversInput && file.GoStopReason == string(gotreesitter.ParseStopAccepted) {
			invariant.RootCoverageFailures++
			appendInvariantFailure(&invariant, grammarreceipt.Failure{Category: "fresh-corpus-root-does-not-cover-input", Path: file.Path, GoValue: file.GoStopReason})
		}
		if !file.ErrorRootHasError {
			invariant.ErrorRootFailures++
			appendInvariantFailure(&invariant, grammarreceipt.Failure{Category: "fresh-corpus-error-root-without-has-error", Path: file.Path})
		}
	}
	if invariant.RootCoverageFailures != 0 || invariant.ErrorRootFailures != 0 {
		invariant.Status = grammarreceipt.ResultFail
	}

	receipt := grammarreceipt.Receipt{
		Schema: grammarreceipt.SchemaV1, GeneratedAt: time.Now().UTC(),
		Grammar:            grammarreceipt.GrammarIdentity{Name: name, BlobSHA256: blobSHA},
		GotreesitterCommit: head, GitTreeDirty: gitTreeDirty,
		COracle: grammarreceipt.COracleIdentity{
			RuntimeVersion: cIdentity.RuntimeVersion, RuntimeCommit: cIdentity.RuntimeCommit,
			Grammar:       grammarreceipt.CGrammarArtifact{Repository: cIdentity.GrammarRepo, Commit: cIdentity.GrammarCommit, SHA256: cIdentity.GrammarArtifactSHA256},
			BindingModule: cIdentity.BindingModule, BindingVersion: cIdentity.BindingVersion,
			BindingCommit: cIdentity.BindingCommit, Transport: cIdentity.Transport,
			CompilerPath: cIdentity.CompilerPath, CompilerVersion: cIdentity.CompilerVersion,
			CompileFlags: cIdentity.GrammarCompileFlags, RuntimeLinkage: cIdentity.RuntimeLinkage,
			GrammarLinkage: cIdentity.GrammarLinkage,
		},
		Cohort: cohort, Route: route, Corpus: corpus,
		FreshParity: fresh, IncrementalParity: incremental, InvariantGate: invariant,
	}
	if err := receipt.Validate(); err != nil {
		return fmt.Errorf("generated invalid receipt: %w", err)
	}
	data, err := json.MarshalIndent(receipt, "", "  ")
	if err != nil {
		return fmt.Errorf("encode receipt: %w", err)
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	if err := os.WriteFile(outputPath, data, 0o644); err != nil {
		return fmt.Errorf("write receipt: %w", err)
	}
	fmt.Printf("receipt=%s grammar=%s cohort=%s route=%s fresh=%s incremental=%s invariant=%s\n",
		outputPath, name, cohort, route.Status, fresh.Status, incremental.Status, invariant.Status)
	return nil
}

func writeTimeoutReceipt(name, outputPath, repoRoot, corpusRoot, corpusLock, expectedLockSHA, leanOracleLock, gotreesitterCommit string, gitTreeDirty bool, timeLimit string) error {
	limit, err := time.ParseDuration(timeLimit)
	if err != nil || limit <= 0 {
		return fmt.Errorf("invalid timeout limit %q", timeLimit)
	}
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		return fmt.Errorf("resolve repository root: %w", err)
	}
	if err := os.Chdir(root); err != nil {
		return fmt.Errorf("change to repository root: %w", err)
	}
	name = strings.TrimSpace(name)
	entry, ok := findGrammar(name)
	if !ok {
		return fmt.Errorf("unknown grammar %q", name)
	}
	lang := entry.Language()
	if lang == nil {
		return fmt.Errorf("grammar %q returned a nil language", name)
	}
	if name == "lean" {
		if strings.TrimSpace(leanOracleLock) == "" {
			return errors.New("Lean timeout receipt requires -lean-c-oracle-lock")
		}
		if err := os.Setenv("GTS_PARITY_EXTRA_LOCK", leanOracleLock); err != nil {
			return fmt.Errorf("set Lean C oracle lock: %w", err)
		}
	}
	commit := strings.TrimSpace(gotreesitterCommit)
	if !validGitCommit(commit) {
		return fmt.Errorf("gotreesitter commit %q is not a full Git commit", commit)
	}
	blobPath, err := grammarBlobPath(root, name)
	if err != nil {
		return err
	}
	blobSHA, err := hashFile(blobPath)
	if err != nil {
		return fmt.Errorf("hash grammar blob %s: %w", blobPath, err)
	}
	top50Ranks, err := loadTop50Ranks(root)
	if err != nil {
		return err
	}
	manifest, err := cgo_harness.MaterializeForestCorpusManifest(cgo_harness.ForestCorpusMaterializeOptions{
		GotreesitterRevision: commit,
		CorpusLockPath:       corpusLock,
		CorpusRoot:           corpusRoot,
		Languages:            []string{name},
		RegistryExtensions:   map[string][]string{name: entry.Extensions},
		Selection:            cgo_harness.ForestCorpusSelection{Order: "largest", MaxFiles: maxCorpusFiles, MaxFileBytes: maxCorpusFileSize},
	})
	if err != nil {
		// A grammar with no eligible sample still gets a receipt, the same as
		// in the normal path: an empty manifest that pins the corpus lock.
		if !isUnavailableCorpusSample(err, corpusRoot, name) {
			return fmt.Errorf("select pinned corpus: %w", err)
		}
		var emptyErr error
		manifest, emptyErr = emptyCorpusManifest(commit, corpusLock)
		if emptyErr != nil {
			return emptyErr
		}
	}
	if expectedLockSHA != "" && !strings.EqualFold(manifest.CorpusLock.SHA256, strings.TrimSpace(expectedLockSHA)) {
		return fmt.Errorf("corpus lock sha256 %s, want %s", manifest.CorpusLock.SHA256, expectedLockSHA)
	}
	corpusJSON, err := json.Marshal(manifest)
	if err != nil {
		return fmt.Errorf("encode corpus manifest identity: %w", err)
	}
	cIdentity, err := cgo_harness.COracleIdentity(name)
	if err != nil {
		return fmt.Errorf("load locked C oracle identity: %w", err)
	}
	route, err := routeProbe(entry, lang)
	if err != nil {
		return fmt.Errorf("classify compact route: %w", err)
	}
	cohort := graduationCohort(name, lang, route.Status, top50Ranks)
	if cohort == "" {
		return fmt.Errorf("could not classify graduation cohort for %q", name)
	}
	corpus := grammarreceipt.CorpusIdentity{
		LockPath: filepath.Base(corpusLock), LockSHA256: manifest.CorpusLock.SHA256,
		ManifestSHA256: sha256String(corpusJSON),
		Selection:      grammarreceipt.CorpusSelection{Order: "largest", MaxFiles: maxCorpusFiles, MaxFileBytes: maxCorpusFileSize},
	}
	for _, file := range manifest.Files {
		corpus.Files = append(corpus.Files, grammarreceipt.CorpusFile{
			Repository: file.Repository, Revision: file.Revision, Path: file.Path, Bytes: file.Bytes, SHA256: file.SHA256,
		})
	}
	failure := &grammarreceipt.Failure{Category: "timeout", Error: "Docker wall-time limit reached before parity and invariant checks completed"}
	cOracle := grammarreceipt.COracleIdentity{
		RuntimeVersion: cIdentity.RuntimeVersion, RuntimeCommit: cIdentity.RuntimeCommit,
		Grammar:       grammarreceipt.CGrammarArtifact{Repository: cIdentity.GrammarRepo, Commit: cIdentity.GrammarCommit, SHA256: cIdentity.GrammarArtifactSHA256},
		BindingModule: cIdentity.BindingModule, BindingVersion: cIdentity.BindingVersion, BindingCommit: cIdentity.BindingCommit,
		Transport: cIdentity.Transport, CompilerPath: cIdentity.CompilerPath, CompilerVersion: cIdentity.CompilerVersion,
		CompileFlags: cIdentity.GrammarCompileFlags, RuntimeLinkage: cIdentity.RuntimeLinkage, GrammarLinkage: cIdentity.GrammarLinkage,
	}
	receipt := grammarreceipt.Receipt{
		Schema: grammarreceipt.SchemaV1, GeneratedAt: time.Now().UTC(),
		Grammar:            grammarreceipt.GrammarIdentity{Name: name, BlobSHA256: blobSHA},
		GotreesitterCommit: commit, GitTreeDirty: gitTreeDirty, COracle: cOracle,
		Cohort: cohort, Route: route, Corpus: corpus,
		Execution:         &grammarreceipt.ExecutionResult{Status: grammarreceipt.ResultTimeout, TimeLimit: timeLimit, Details: failure.Error},
		FreshParity:       grammarreceipt.ParityResult{Status: grammarreceipt.ResultTimeout, Cases: len(manifest.Files), FirstFailure: failure},
		IncrementalParity: grammarreceipt.ParityResult{Status: grammarreceipt.ResultTimeout, Cases: editsession.InvariantSteps, FirstFailure: failure},
		InvariantGate:     grammarreceipt.InvariantResult{Status: grammarreceipt.ResultTimeout, SessionSteps: editsession.InvariantSteps, NoEditReparsePass: false, Failures: []grammarreceipt.Failure{*failure}},
	}
	if err := receipt.Validate(); err != nil {
		return fmt.Errorf("generated invalid timeout receipt: %w", err)
	}
	data, err := json.MarshalIndent(receipt, "", "  ")
	if err != nil {
		return fmt.Errorf("encode timeout receipt: %w", err)
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	if err := os.WriteFile(outputPath, data, 0o644); err != nil {
		return fmt.Errorf("write timeout receipt: %w", err)
	}
	fmt.Printf("recorded timeout receipt=%s grammar=%s time_limit=%s parity=timeout invariant=timeout\n", outputPath, name, timeLimit)
	return nil
}

// emptyCorpusManifest is the manifest for a grammar with no eligible corpus
// sample. It still pins the corpus lock by digest.
func emptyCorpusManifest(revision, corpusLock string) (cgo_harness.ForestCorpusManifest, error) {
	lockSHA, err := hashFile(corpusLock)
	if err != nil {
		return cgo_harness.ForestCorpusManifest{}, fmt.Errorf("hash corpus lock without samples: %w", err)
	}
	return cgo_harness.ForestCorpusManifest{
		Schema:               cgo_harness.ForestCorpusManifestSchema,
		GotreesitterRevision: revision,
		CorpusLock:           cgo_harness.ForestCorpusManifestLock{Path: filepath.Base(corpusLock), SHA256: lockSHA},
		Selection:            cgo_harness.ForestCorpusSelection{Order: "largest", MaxFiles: maxCorpusFiles, MaxFileBytes: maxCorpusFileSize},
		Files:                []cgo_harness.ForestCorpusManifestFile{},
	}, nil
}

type selectedFile struct {
	identity cgo_harness.ForestCorpusManifestFile
	path     string
	source   []byte
}

func findGrammar(name string) (grammars.LangEntry, bool) {
	if name == "lean" {
		return grammars.LangEntry{Name: "lean", Extensions: []string{".lean"}, Language: leanpkg.Language}, true
	}
	for _, entry := range grammars.AllLanguages() {
		if entry.Name == name && entry.Language != nil {
			return entry, true
		}
	}
	return grammars.LangEntry{}, false
}

func grammarBlobPath(root, name string) (string, error) {
	candidates := []string{
		filepath.Join(root, "grammars", "grammar_blobs", name+".bin"),
		filepath.Join(root, "grammars", name, name+".bin"),
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("no embedded grammar blob found for %q", name)
}

func gitIdentity(root string) (string, bool, error) {
	commit, err := gitOutput(root, "rev-parse", "HEAD")
	if err != nil {
		return "", false, fmt.Errorf("read gotreesitter commit: %w", err)
	}
	status, err := gitOutput(root, "status", "--porcelain")
	if err != nil {
		return "", false, fmt.Errorf("read gotreesitter worktree status: %w", err)
	}
	return strings.TrimSpace(commit), status != "", nil
}

func gitOutput(root string, args ...string) (string, error) {
	command := exec.Command("git", append([]string{"-C", root}, args...)...)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(output), nil
}

func validGitCommit(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func routeProbe(entry grammars.LangEntry, lang *gotreesitter.Language) (grammarreceipt.CompactRoute, error) {
	probeName := "grammars.ParseSmokeSample"
	probeSource := grammars.ParseSmokeSample(entry.Name)
	if entry.Name == "lean" {
		probeName = "lean.TestParseCoreAndNestedComments"
		probeSource = "/- nested /- comment -/ -/\ndef o4ReceiptProbe := 1\n"
	}
	probe := []byte(probeSource)
	route := grammarreceipt.CompactRoute{Probe: probeName, ProbeSHA256: sha256String(probe)}
	support := grammars.EvaluateParseSupport(entry, lang)
	if support.Backend != grammars.ParseBackendDFA {
		route.Status = grammarreceipt.RouteDeclined
		route.DeclineReason = support.Reason
		route.SampledFiles = 1
		route.DeclinedFiles = 1
		return route, nil
	}
	before := snapshotRouteCounters()
	parser := gotreesitter.NewParser(lang)
	tree, parseErr := parser.Parse(probe)
	evidence := routeEvidenceSince(before)
	completed := parseErr == nil && tree != nil && tree.RootNode() != nil && tree.ParseStopReason() == gotreesitter.ParseStopAccepted
	if tree != nil {
		tree.Release()
	}
	route.Status, route.DeclineReason = observedRoute(route, completed, evidence)
	route.SampledFiles = 1
	switch route.Status {
	case grammarreceipt.RouteAccepted:
		route.AcceptedFiles = 1
	case grammarreceipt.RouteUnavailable:
		route.UnavailableFiles = 1
	default:
		route.DeclinedFiles = 1
	}
	return route, nil
}

// routeEvidence is the route-service evidence observed local to one parse:
// how many parses the route served (fresh or incremental) and the decline
// counts by reason, each as a delta from counters taken before the parse.
type routeEvidence struct {
	servedFresh int64
	servedIncr  int64
	declines    map[string]int64
}

func (e routeEvidence) served() int64 { return e.servedFresh + e.servedIncr }

func (e routeEvidence) declineReason() string {
	reasons := make([]string, 0, len(e.declines))
	for reason, count := range e.declines {
		if count > 0 {
			reasons = append(reasons, reason)
		}
	}
	if len(reasons) == 0 {
		return ""
	}
	sort.Strings(reasons)
	return reasons[0]
}

type routeCountersSnapshot struct {
	declines    map[string]int64
	servedFresh int64
	servedIncr  int64
}

func snapshotRouteCounters() routeCountersSnapshot {
	declines, servedFresh, servedIncr := bind.RouteCounters()
	copied := make(map[string]int64, len(declines))
	for reason, count := range declines {
		copied[reason] = count
	}
	return routeCountersSnapshot{declines: copied, servedFresh: servedFresh, servedIncr: servedIncr}
}

func routeEvidenceSince(before routeCountersSnapshot) routeEvidence {
	after := snapshotRouteCounters()
	ev := routeEvidence{
		servedFresh: after.servedFresh - before.servedFresh,
		servedIncr:  after.servedIncr - before.servedIncr,
		declines:    make(map[string]int64),
	}
	for reason, count := range after.declines {
		if delta := count - before.declines[reason]; delta > 0 {
			ev.declines[reason] = delta
		}
	}
	return ev
}

// observedRoute classifies one parse from its observed evidence. A positive
// (accepted) claim requires route service observed local to the parse and an
// accepted completion; a partial tree, a parse error, an unsupported backend,
// or no route evidence at all never becomes acceptance. A forest probe status
// is preserved.
func observedRoute(probe grammarreceipt.CompactRoute, completed bool, ev routeEvidence) (grammarreceipt.RouteStatus, string) {
	if probe.Status == grammarreceipt.RouteForest {
		return grammarreceipt.RouteForest, ""
	}
	if completed && ev.served() > 0 {
		return grammarreceipt.RouteAccepted, ""
	}
	if reason := ev.declineReason(); reason != "" {
		return grammarreceipt.RouteDeclined, "route declined: " + reason
	}
	if probe.Status == grammarreceipt.RouteDeclined && probe.DeclineReason != "" {
		return grammarreceipt.RouteDeclined, probe.DeclineReason
	}
	if !completed {
		return grammarreceipt.RouteUnavailable, "parse did not complete with an accepted stop and no route service evidence was observed"
	}
	return grammarreceipt.RouteUnavailable, "parse completed without route service evidence"
}

func graduationCohort(name string, lang *gotreesitter.Language, route grammarreceipt.RouteStatus, top50Ranks map[string]int) string {
	if name == "lean" {
		return "Lean 4"
	}
	if name == "go" {
		return "1a"
	}
	if cohortOne[name] {
		return "1b"
	}
	if index, ok := top50Ranks[name]; ok {
		if index < 20 {
			return "2"
		}
		return "3"
	}
	if cohortFourE[name] {
		return "4-E"
	}
	if lang.ExternalScanner != nil {
		if scanner, ok := lang.ExternalScanner.(interface{ ExternalScannerIsStateless() bool }); ok && scanner.ExternalScannerIsStateless() {
			return "4-B"
		}
		return "4-C"
	}
	if route == grammarreceipt.RouteAccepted {
		return "4-A"
	}
	return "4-D"
}

// designTop50Replacements are the six replacements docs/v1-design.md makes
// to the updater's top-50 list. grammars/update_tier1_top50.txt keeps the
// replaced names and does not define top-50 membership for graduation.
var designTop50Replacements = [][2]string{
	{"json5", "dockerfile"},
	{"gomod", "proto"},
	{"ini", "groovy"},
	{"d", "vue"},
	{"awk", "solidity"},
	{"elm", "matlab"},
}

func loadTop50Ranks(root string) (map[string]int, error) {
	data, err := os.ReadFile(filepath.Join(root, "grammars", "update_tier1_top50.txt"))
	if err != nil {
		return nil, fmt.Errorf("read top-50 cohort roster: %w", err)
	}
	var names []string
	seen := make(map[string]bool)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if seen[line] {
			return nil, fmt.Errorf("top-50 cohort roster repeats %q", line)
		}
		seen[line] = true
		names = append(names, line)
	}
	if len(names) != 50 {
		return nil, fmt.Errorf("top-50 cohort roster has %d grammars, want 50", len(names))
	}

	// Apply the design replacements at their updater positions. A roster
	// that has already been migrated in full is accepted as-is; a partial
	// migration (some pairs replaced, some not, or both names present) is
	// rejected rather than silently ranked.
	migrated, unmigrated := 0, 0
	for _, pair := range designTop50Replacements {
		oldPresent := seen[pair[0]]
		newPresent := seen[pair[1]]
		switch {
		case oldPresent && !newPresent:
			unmigrated++
		case newPresent && !oldPresent:
			migrated++
		default:
			return nil, fmt.Errorf("top-50 roster is inconsistently migrated for %q -> %q", pair[0], pair[1])
		}
	}
	if migrated != 0 && unmigrated != 0 {
		return nil, fmt.Errorf("top-50 roster is partially migrated: %d of %d design replacements applied", migrated, len(designTop50Replacements))
	}
	// The replacement targets must be canonical grammar names.
	canonical := make(map[string]bool)
	for _, entry := range grammars.AllLanguages() {
		canonical[entry.Name] = true
	}
	for _, pair := range designTop50Replacements {
		if !canonical[pair[1]] {
			return nil, fmt.Errorf("design top-50 replacement %q is not a canonical grammar name", pair[1])
		}
	}
	replacement := make(map[string]string, len(designTop50Replacements))
	if unmigrated != 0 {
		for _, pair := range designTop50Replacements {
			replacement[pair[0]] = pair[1]
		}
	}
	ranks := make(map[string]int, 50)
	for i, name := range names {
		if target, ok := replacement[name]; ok {
			name = target
		}
		if _, exists := ranks[name]; exists {
			return nil, fmt.Errorf("top-50 cohort roster repeats %q after design replacements", name)
		}
		ranks[name] = i
	}
	if len(ranks) != 50 {
		return nil, fmt.Errorf("top-50 cohort roster has %d grammars after design replacements, want 50", len(ranks))
	}
	return ranks, nil
}

// newGoParser builds the public parser. It is the only supported route;
// the probe status recorded in the receipt is observed evidence about that
// route, not a selector between routes.
func newGoParser(lang *gotreesitter.Language) *gotreesitter.Parser {
	return gotreesitter.NewParser(lang)
}

func freshParity(entry grammars.LangEntry, lang *gotreesitter.Language, route grammarreceipt.CompactRoute, files []selectedFile, parser *gotreesitter.Parser, cParser *sitter.Parser) grammarreceipt.ParityResult {
	result := grammarreceipt.ParityResult{Cases: len(files)}
	if len(files) == 0 {
		result.Status = grammarreceipt.ResultUnavailable
		result.FirstFailure = &grammarreceipt.Failure{Category: "corpus-unavailable", Error: "no selected corpus files"}
		return result
	}
	for _, file := range files {
		fileResult := grammarreceipt.FileResult{
			Path: file.identity.Path, SourceSHA256: file.identity.SHA256, Bytes: len(file.source),
		}
		beforeRoute := snapshotRouteCounters()
		goTree, goErr := parseFresh(entry, lang, parser, file.source)
		ev := routeEvidenceSince(beforeRoute)
		completed := goErr == nil && goTree != nil && goTree.RootNode() != nil && goTree.ParseStopReason() == gotreesitter.ParseStopAccepted
		fileResult.Route, fileResult.DeclineReason = observedRoute(route, completed, ev)
		if goTree == nil || goTree.RootNode() == nil || goErr != nil {
			fileResult.GoParseError = "Go parse failed"
			if goErr != nil {
				fileResult.GoParseError = goErr.Error()
			}
			result.Errors++
			markFreshFailure(&result, grammarreceipt.Failure{Category: "go-parse-error", Path: file.identity.Path, Error: fileResult.GoParseError})
			if goTree != nil {
				goTree.Release()
			}
			result.Files = append(result.Files, fileResult)
			continue
		}
		root := goTree.RootNode()
		fileResult.GoStopReason = fmt.Sprint(goTree.ParseStopReason())
		fileResult.RootCoversInput = rootCovers(root, len(file.source))
		fileResult.ErrorRootHasError = !root.IsError() || root.HasError()
		goInspection, goDigestErr := benchfixtures.InspectGoTree(root, lang)
		if goDigestErr == nil {
			fileResult.GoTreeSHA256 = goInspection.SHA256
		} else {
			fileResult.GoParseError = goDigestErr.Error()
			result.Errors++
		}
		cTree := cParser.Parse(file.source, nil)
		if cTree == nil || cTree.RootNode() == nil {
			fileResult.CParseError = "locked C parse returned no tree"
			result.Errors++
			markFreshFailure(&result, grammarreceipt.Failure{Category: "c-parse-error", Path: file.identity.Path, Error: fileResult.CParseError})
			goTree.Release()
			if cTree != nil {
				cTree.Close()
			}
			result.Files = append(result.Files, fileResult)
			continue
		}
		fileResult.RootCoversInput = rootCoversLikeC(root, len(file.source), cTree.RootNode())
		cDigest, cDigestErr := cgo_harness.COracleDeepDigest(cTree)
		if cDigestErr == nil {
			fileResult.CTreeSHA256 = cDigest
		} else {
			fileResult.CParseError = cDigestErr.Error()
			result.Errors++
		}
		if goDigestErr == nil && cDigestErr == nil && goInspection.SHA256 == cDigest {
			fileResult.Pass = true
			result.Matched++
		} else {
			fileResult.Divergence = freshDivergence(root, lang, cTree.RootNode(), file.identity.Path, goInspection.SHA256, cDigest)
			markFreshFailure(&result, *fileResult.Divergence)
			result.Mismatched++
		}
		cTree.Close()
		goTree.Release()
		result.Files = append(result.Files, fileResult)
	}
	if result.Errors == 0 && result.Mismatched == 0 {
		result.Status = grammarreceipt.ResultPass
	} else {
		result.Status = grammarreceipt.ResultFail
	}
	return result
}

func markFreshFailure(result *grammarreceipt.ParityResult, failure grammarreceipt.Failure) {
	if result.FirstFailure == nil {
		result.FirstFailure = &failure
	}
}

func addCorpusRouteSamples(route *grammarreceipt.CompactRoute, files []grammarreceipt.FileResult) {
	if route == nil {
		return
	}
	route.SampledFiles = 1 + len(files)
	route.AcceptedFiles, route.DeclinedFiles, route.ForestFiles, route.UnavailableFiles = 0, 0, 0, 0
	reasons := make(map[string]bool)
	if route.Status == grammarreceipt.RouteAccepted {
		route.AcceptedFiles++
	} else if route.Status == grammarreceipt.RouteDeclined {
		route.DeclinedFiles++
		if route.DeclineReason != "" {
			reasons[route.DeclineReason] = true
		}
	} else if route.Status == grammarreceipt.RouteForest {
		route.ForestFiles++
	} else if route.Status == grammarreceipt.RouteUnavailable {
		route.UnavailableFiles++
		if route.DeclineReason != "" {
			reasons[route.DeclineReason] = true
		}
	}
	for _, file := range files {
		switch file.Route {
		case grammarreceipt.RouteAccepted:
			route.AcceptedFiles++
		case grammarreceipt.RouteDeclined:
			route.DeclinedFiles++
			if file.DeclineReason != "" {
				reasons[file.DeclineReason] = true
			}
		case grammarreceipt.RouteForest:
			route.ForestFiles++
		case grammarreceipt.RouteUnavailable:
			route.UnavailableFiles++
			if file.DeclineReason != "" {
				reasons[file.DeclineReason] = true
			}
		}
	}
	route.DeclineReasons = route.DeclineReasons[:0]
	for reason := range reasons {
		route.DeclineReasons = append(route.DeclineReasons, reason)
	}
	sort.Strings(route.DeclineReasons)
}

func freshDivergence(goRoot *gotreesitter.Node, lang *gotreesitter.Language, cRoot *sitter.Node, path, goDigest, cDigest string) *grammarreceipt.Failure {
	if divergence := cgo_harness.FirstDivergenceDumpV1(goRoot, lang, cRoot); divergence != nil {
		return &grammarreceipt.Failure{Category: divergence.Category, Path: path + ":" + divergence.Path, GoValue: divergence.GoValue, CValue: divergence.CValue}
	}
	return &grammarreceipt.Failure{Category: "tree-digest", Path: path, GoValue: goDigest, CValue: cDigest}
}

// cIncrementalParse is incrementalGate's C incremental parse. Tests
// replace it to inject a C incremental tree different from the fresh
// one; production uses the locked C parser incrementally.
var cIncrementalParse = func(cParser *sitter.Parser, source []byte, oldTree *sitter.Tree) *sitter.Tree {
	return cParser.Parse(source, oldTree)
}

func incrementalGate(entry grammars.LangEntry, lang *gotreesitter.Language, files []selectedFile, parser *gotreesitter.Parser, cParser *sitter.Parser) (grammarreceipt.ParityResult, grammarreceipt.InvariantResult) {
	result := grammarreceipt.ParityResult{Cases: editsession.InvariantSteps, Steps: make([]grammarreceipt.StepResult, 0, editsession.InvariantSteps)}
	invariant := grammarreceipt.InvariantResult{
		SessionSteps: editsession.InvariantSteps,
		UniqueSitesByEditClass: map[string]int{
			"insert": 0, "delete": 0, "replace": 0,
		},
	}
	if len(files) == 0 {
		result.Status = grammarreceipt.ResultUnavailable
		result.FirstFailure = &grammarreceipt.Failure{Category: "corpus-unavailable", Error: "no selected corpus files"}
		invariant.Status = grammarreceipt.ResultUnavailable
		invariant.NoEditReparsePass = false
		return result, invariant
	}
	seed := append([]byte(nil), files[0].source...)
	if len(seed) == 0 {
		seed = []byte("\n")
	}
	currentSource := seed
	currentTree, err := parseFresh(entry, lang, parser, currentSource)
	if err != nil || currentTree == nil || currentTree.RootNode() == nil {
		failure := grammarreceipt.Failure{Category: "session-initial-parse", Path: files[0].identity.Path, Error: errorText(err)}
		result.Status = grammarreceipt.ResultFail
		result.FirstFailure = &failure
		invariant.Status = grammarreceipt.ResultFail
		invariant.Failures = append(invariant.Failures, failure)
		return result, invariant
	}
	currentCTree := cParser.Parse(currentSource, nil)
	if currentCTree == nil || currentCTree.RootNode() == nil {
		failure := grammarreceipt.Failure{Category: "session-initial-c-parse", Path: files[0].identity.Path, Error: "locked C parse returned no tree"}
		result.Status = grammarreceipt.ResultFail
		result.FirstFailure = &failure
		invariant.Status = grammarreceipt.ResultFail
		invariant.Failures = append(invariant.Failures, failure)
		if currentCTree != nil {
			currentCTree.Close()
		}
		currentTree.Release()
		return result, invariant
	}

	stepIndex := 0
	siteSets := map[string]map[int]struct{}{
		"insert": {}, "delete": {}, "replace": {},
	}
	for _, editClass := range []string{"insert", "replace", "delete"} {
		for classStep := 0; classStep < editsession.StepsPerEditClass; classStep++ {
			start, oldEnd, replacement := editsession.SelectEdit(currentSource, editClass, classStep%editsession.SitesPerEditClass)
			newSource := editsession.ApplyEdit(currentSource, start, oldEnd, replacement)
			edit := gotreesitter.InputEdit{
				StartByte: uint32(start), OldEndByte: uint32(oldEnd), NewEndByte: uint32(start + len(replacement)),
				StartPoint: editsession.PointAt(currentSource, start), OldEndPoint: editsession.PointAt(currentSource, oldEnd),
				NewEndPoint: editsession.PointAt(newSource, start+len(replacement)),
			}
			oldHasError := currentTree.RootNode().HasError()
			currentTree.Edit(edit)
			incrementalTree, incErr := parseIncremental(entry, lang, parser, newSource, currentTree)
			if incrementalTree != currentTree {
				currentTree.Release()
			}
			stepIndex++
			siteSets[editClass][classStep%editsession.SitesPerEditClass] = struct{}{}
			invariant.UniqueSitesByEditClass[editClass] = len(siteSets[editClass])
			step := grammarreceipt.StepResult{
				Step: stepIndex, EditClass: editClass,
				Site:         fmt.Sprintf("%s:site-%02d", files[0].identity.Path, classStep%editsession.SitesPerEditClass),
				SourceSHA256: sha256String(newSource),
			}
			if incErr != nil || incrementalTree == nil || incrementalTree.RootNode() == nil {
				failure := grammarreceipt.Failure{Category: "incremental-parse-error", Path: step.Site, Error: errorText(incErr)}
				step.Failure = &failure
				appendIncrementalFailure(&result, step)
				appendInvariantFailure(&invariant, failure)
				if incrementalTree != nil {
					incrementalTree.Release()
				}
				if currentCTree != nil {
					currentCTree.Close()
					currentCTree = nil
				}
				currentTree, currentSource = nil, newSource
				break
			}
			freshTree, freshErr := parseFresh(entry, lang, parser, newSource)
			if freshErr != nil || freshTree == nil || freshTree.RootNode() == nil {
				failure := grammarreceipt.Failure{Category: "fresh-parse-error", Path: step.Site, Error: errorText(freshErr)}
				step.Failure = &failure
				step.GoIncrementalSHA256 = goTreeDigest(incrementalTree, lang)
				step.GoIncrementalEqualsFresh = false
				appendIncrementalFailure(&result, step)
				appendInvariantFailure(&invariant, failure)
				incrementalTree.Release()
				if freshTree != nil {
					freshTree.Release()
				}
				if currentCTree != nil {
					currentCTree.Close()
					currentCTree = nil
				}
				currentTree, currentSource = nil, newSource
				break
			}
			incDigest, incDigestErr := goDigest(incrementalTree, lang)
			freshDigest, freshDigestErr := goDigest(freshTree, lang)
			step.GoIncrementalSHA256, step.GoFreshSHA256 = incDigest, freshDigest
			// Literal Go-versus-Go observation. Whether it is a required
			// invariant is decided by D8 after both C results exist.
			step.GoIncrementalEqualsFresh = incDigestErr == nil && freshDigestErr == nil && incDigest == freshDigest
			cFreshTree := cParser.Parse(newSource, nil)
			cEdit := sitter.InputEdit{
				StartByte: uint(start), OldEndByte: uint(oldEnd), NewEndByte: uint(start + len(replacement)),
				StartPosition: cPoint(edit.StartPoint), OldEndPosition: cPoint(edit.OldEndPoint),
				NewEndPosition: cPoint(edit.NewEndPoint),
			}
			currentCTree.Edit(&cEdit)
			cIncrementalTree := cIncrementalParse(cParser, newSource, currentCTree)
			currentCTree.Close()
			currentCTree = cIncrementalTree
			if cFreshTree == nil || cFreshTree.RootNode() == nil {
				failure := grammarreceipt.Failure{Category: "locked-c-parse-error", Path: step.Site, Error: "locked C fresh parse returned no tree"}
				step.Failure = &failure
				if cFreshTree != nil {
					cFreshTree.Close()
				}
				if currentCTree != nil {
					currentCTree.Close()
					currentCTree = nil
				}
				appendIncrementalFailure(&result, step)
				freshTree.Release()
				incrementalTree.Release()
				currentTree, currentSource = nil, newSource
				break
			}
			var cIncrementalDigest string
			var cIncrementalErr error
			cIncrementalFailed := false
			if currentCTree == nil || currentCTree.RootNode() == nil {
				cIncrementalErr = errors.New("locked C incremental parse returned no tree")
				cIncrementalFailed = true
			} else {
				cIncrementalDigest, cIncrementalErr = cgo_harness.COracleDeepDigest(currentCTree)
			}
			cFreshDigest, cFreshErr := cgo_harness.COracleDeepDigest(cFreshTree)
			step.CIncrementalSHA256, step.CFreshSHA256 = cIncrementalDigest, cFreshDigest
			step.CIncrementalEqualsFresh = cIncrementalErr == nil && cFreshErr == nil && cIncrementalDigest == cFreshDigest
			step.LockedCParity = incDigestErr == nil && cFreshErr == nil && incDigest == cFreshDigest
			step.LockedCIncrementalParity = incDigestErr == nil && cIncrementalErr == nil && incDigest == cIncrementalDigest
			step.FreshLockedCParity = freshDigestErr == nil && cFreshErr == nil && freshDigest == cFreshDigest
			if cIncrementalErr != nil {
				step.CIncrementalFailure = &grammarreceipt.Failure{Category: "locked-c-incremental-error", Path: step.Site, Error: cIncrementalErr.Error()}
			}
			d8in, invariantInput := buildD8StepInputs(d8StepConstruction{
				lang:               lang,
				oldHasError:        oldHasError,
				incDigest:          incDigest,
				freshDigest:        freshDigest,
				cIncrementalDigest: cIncrementalDigest,
				cFreshDigest:       cFreshDigest,
				incDigestErr:       incDigestErr,
				freshDigestErr:     freshDigestErr,
				cIncrementalErr:    cIncrementalErr,
				cFreshErr:          cFreshErr,
				sourceLen:          len(newSource),
				incrementalTree:    incrementalTree,
				freshTree:          freshTree,
				cIncrementalTree:   cIncrementalTree,
				cFreshTree:         cFreshTree,
			})
			verdict := editsession.DecideD8(d8in)
			applyIncrementalInvariant(&step, &invariant, invariantInput)
			if cFreshErr != nil {
				step.Failure = &grammarreceipt.Failure{Category: "locked-c-digest-error", Path: step.Site, Error: cFreshErr.Error()}
			} else if step.Failure == nil && len(verdict.Missing) > 0 {
				// A missing required digest (including a failed required
				// incremental C parse) fails the step; the fresh clone used
				// to continue the C session cannot satisfy it.
				step.Failure = &grammarreceipt.Failure{Category: "d8-missing-required-digest", Path: step.Site, Error: strings.Join(verdict.Missing, ","), GoValue: incDigest, CValue: cIncrementalDigest}
			} else if step.Failure == nil && !verdict.Pass {
				step.Failure = d8DivergenceFailure(step.Site, verdict, invariantInput.incrementalRoot, invariantInput.freshRoot, invariantInput.cIncrementalRoot, invariantInput.cFreshRoot, lang, incDigest, freshDigest, cIncrementalDigest, cFreshDigest)
			}
			finishIncrementalStep(&step, verdict)
			if cIncrementalFailed {
				if cIncrementalTree != nil {
					cIncrementalTree.Close()
				}
				// Continue the diagnostic C session from the canonical fresh
				// result. A failed C incremental parse is separate evidence.
				currentCTree = cFreshTree.Clone()
			}
			cFreshTree.Close()
			if step.Pass {
				result.Matched++
				result.Steps = append(result.Steps, step)
			} else {
				appendIncrementalFailure(&result, step)
			}
			freshTree.Release()
			currentTree = incrementalTree
			currentSource = newSource
		}
		if currentTree == nil {
			break
		}
	}
	if currentCTree != nil {
		currentCTree.Close()
	}
	if currentTree != nil {
		allocs := testing.AllocsPerRun(5, func() {
			unchanged, err := parser.ParseIncremental(currentSource, currentTree)
			if err != nil {
				panic(err)
			}
			if unchanged != nil {
				unchanged.Release()
			}
		})
		invariant.NoEditReparseAllocsPerRun = allocs
		invariant.NoEditReparsePass = math.Abs(allocs) < 0.0001
		if !invariant.NoEditReparsePass {
			appendInvariantFailure(&invariant, grammarreceipt.Failure{Category: "no-edit-reparse-allocations", GoValue: fmt.Sprintf("%.4f", allocs), CValue: "0"})
		}
		currentTree.Release()
	} else {
		invariant.NoEditReparsePass = false
		appendInvariantFailure(&invariant, grammarreceipt.Failure{Category: "no-edit-reparse-unavailable", Error: "edit session did not complete"})
	}
	result.Status = grammarreceipt.ResultPass
	if len(result.Steps) != editsession.InvariantSteps || result.Matched != editsession.InvariantSteps {
		result.Status = grammarreceipt.ResultFail
	}
	if result.Status == grammarreceipt.ResultFail && result.FirstFailure == nil && len(invariant.Failures) > 0 {
		failure := invariant.Failures[0]
		result.FirstFailure = &failure
	}
	if invariant.StepsPassed != editsession.InvariantSteps || invariant.RootCoverageFailures != 0 || invariant.ErrorRootFailures != 0 || invariant.IncrementalFreshFailures != 0 || invariant.D8ErrReuseFailures != 0 || !invariant.NoEditReparsePass {
		invariant.Status = grammarreceipt.ResultFail
	} else {
		invariant.Status = grammarreceipt.ResultPass
	}
	return result, invariant
}

// errReuseCertified reports whether the language's certificate carries the
// ErrReuse mode, looked up by grammar blob SHA as in the Bicep D8 witness.
func errReuseCertified(lang *gotreesitter.Language) bool {
	if lang == nil {
		return false
	}
	sha, ok := lang.GrammarBlobSHA256()
	return ok && certified.Blobs[sha].Modes&certified.ErrReuse != 0
}

// d8CounterpartRoot returns the C root a Go incremental root is compared
// with: incremental C on an ErrReuse error step, fresh C otherwise.
func d8CounterpartRoot(errReuseStep bool, cIncrementalRoot, cFreshRoot *sitter.Node) *sitter.Node {
	if errReuseStep {
		return cIncrementalRoot
	}
	return cFreshRoot
}

// d8DivergenceFailure records the first divergence against the C counterpart
// the failed D8 comparison names.
func d8DivergenceFailure(site string, verdict editsession.D8Verdict, goIncRoot, goFreshRoot *gotreesitter.Node, cIncRoot, cFreshRoot *sitter.Node, lang *gotreesitter.Language, goIncDigest, goFreshDigest, cIncDigest, cFreshDigest string) *grammarreceipt.Failure {
	failed := ""
	if len(verdict.FailedComparisons) > 0 {
		failed = verdict.FailedComparisons[0]
	}
	switch failed {
	case "go_incremental_equals_c_incremental", "go_incremental_error_agrees_c_incremental":
		if divergence := cgo_harness.FirstDivergenceDumpV1(goIncRoot, lang, cIncRoot); divergence != nil {
			return &grammarreceipt.Failure{Category: divergence.Category, Path: site + ":" + divergence.Path, GoValue: divergence.GoValue, CValue: divergence.CValue}
		}
		return &grammarreceipt.Failure{Category: "locked-c-incremental-tree-digest-mismatch", Path: site, GoValue: goIncDigest, CValue: cIncDigest}
	case "go_fresh_equals_c_fresh", "go_fresh_error_agrees_c_fresh":
		if divergence := cgo_harness.FirstDivergenceDumpV1(goFreshRoot, lang, cFreshRoot); divergence != nil {
			return &grammarreceipt.Failure{Category: divergence.Category, Path: site + ":" + divergence.Path, GoValue: divergence.GoValue, CValue: divergence.CValue}
		}
		return &grammarreceipt.Failure{Category: "locked-c-tree-digest-mismatch", Path: site, GoValue: goFreshDigest, CValue: cFreshDigest}
	default:
		if divergence := cgo_harness.FirstDivergenceDumpV1(goIncRoot, lang, cFreshRoot); divergence != nil {
			return &grammarreceipt.Failure{Category: divergence.Category, Path: site + ":" + divergence.Path, GoValue: divergence.GoValue, CValue: divergence.CValue}
		}
		return &grammarreceipt.Failure{Category: "locked-c-tree-digest-mismatch", Path: site, GoValue: goIncDigest, CValue: cFreshDigest}
	}
}

// d8StepConstruction carries every fact one edit-session step needs to
// build its D8Input and its incrementalInvariantInput: the language
// (whose certificate decides ErrReuse), the old-tree error state, the
// four digests and their errors, the source length, and the four trees.
// The helper derives every root and has-error flag from those trees.
type d8StepConstruction struct {
	lang               *gotreesitter.Language
	oldHasError        bool
	incDigest          string
	freshDigest        string
	cIncrementalDigest string
	cFreshDigest       string
	incDigestErr       error
	freshDigestErr     error
	cIncrementalErr    error
	cFreshErr          error
	sourceLen          int
	incrementalTree    *gotreesitter.Tree
	freshTree          *gotreesitter.Tree
	cIncrementalTree   *sitter.Tree
	cFreshTree         *sitter.Tree
}

// buildD8StepInputs is the pure per-step construction extracted from
// incrementalGate: it decides every D8Input and invariant-input field
// from the raw results in in — ErrReuse from the language certificate,
// each root and has-error flag from its own tree, and each digest and
// availability from its own digest error.
func buildD8StepInputs(in d8StepConstruction) (editsession.D8Input, incrementalInvariantInput) {
	incrementalRoot := goTreeRoot(in.incrementalTree)
	freshRoot := goTreeRoot(in.freshTree)
	cIncrementalRoot := cTreeRoot(in.cIncrementalTree)
	cFreshRoot := cTreeRoot(in.cFreshTree)
	d8in := editsession.D8Input{
		ErrReuse:               errReuseCertified(in.lang),
		OldTreeHasError:        in.oldHasError,
		GoIncrementalHasError:  goRootHasError(incrementalRoot),
		GoFreshHasError:        goRootHasError(freshRoot),
		CIncrementalHasError:   cRootHasError(cIncrementalRoot),
		CFreshHasError:         cRootHasError(cFreshRoot),
		GoIncrementalDigest:    in.incDigest,
		GoFreshDigest:          in.freshDigest,
		CIncrementalDigest:     in.cIncrementalDigest,
		CFreshDigest:           in.cFreshDigest,
		GoIncrementalAvailable: in.incDigestErr == nil,
		GoFreshAvailable:       in.freshDigestErr == nil,
		CIncrementalAvailable:  in.cIncrementalErr == nil,
		CFreshAvailable:        in.cFreshErr == nil,
	}
	inv := incrementalInvariantInput{
		verdict:            editsession.DecideD8(d8in),
		sourceLen:          in.sourceLen,
		incDigest:          in.incDigest,
		freshDigest:        in.freshDigest,
		cIncrementalDigest: in.cIncrementalDigest,
		cFreshDigest:       in.cFreshDigest,
		incDigestErr:       in.incDigestErr,
		freshDigestErr:     in.freshDigestErr,
		incrementalRoot:    incrementalRoot,
		incrementalTree:    in.incrementalTree,
		freshRoot:          freshRoot,
		freshTree:          in.freshTree,
		cIncrementalRoot:   cIncrementalRoot,
		cFreshRoot:         cFreshRoot,
	}
	return d8in, inv
}

// goTreeRoot returns a Go tree's root, or nil for a nil tree.
func goTreeRoot(tree *gotreesitter.Tree) *gotreesitter.Node {
	if tree == nil {
		return nil
	}
	return tree.RootNode()
}

// cTreeRoot returns a C tree's root, or nil for a nil tree.
func cTreeRoot(tree *sitter.Tree) *sitter.Node {
	if tree == nil {
		return nil
	}
	return tree.RootNode()
}

func goRootHasError(root *gotreesitter.Node) bool {
	return root != nil && root.HasError()
}

func cRootHasError(root *sitter.Node) bool {
	return root != nil && root.HasError()
}

// d8FailureSides reports which counterpart side of a D8 verdict failed:
// the incremental side, the fresh side, or both.
func d8FailureSides(verdict editsession.D8Verdict) (incFails, freshFails bool) {
	for _, failed := range verdict.FailedComparisons {
		switch failed {
		case "go_incremental_equals_go_fresh", "go_incremental_equals_c_incremental", "go_incremental_error_agrees_c_incremental":
			incFails = true
		case "go_fresh_equals_c_fresh", "go_fresh_error_agrees_c_fresh":
			freshFails = true
		}
	}
	if len(verdict.Missing) > 0 && !verdict.Pass {
		for _, missing := range verdict.Missing {
			if missing == "c_incremental_digest" || missing == "go_incremental_digest" {
				incFails = true
			} else {
				freshFails = true
			}
		}
	}
	return incFails, freshFails
}

// incrementalInvariantInput carries the trees, digests, and verdict for
// one edit-session step into applyIncrementalInvariant.
type incrementalInvariantInput struct {
	verdict            editsession.D8Verdict
	sourceLen          int
	incDigest          string
	freshDigest        string
	cIncrementalDigest string
	cFreshDigest       string
	incDigestErr       error
	freshDigestErr     error
	incrementalRoot    *gotreesitter.Node
	incrementalTree    *gotreesitter.Tree
	freshRoot          *gotreesitter.Node
	freshTree          *gotreesitter.Tree
	cIncrementalRoot   *sitter.Node
	cFreshRoot         *sitter.Node
}

// d8InvariantTerm is the D8 term of a step's invariant result: the verdict
// itself on an ErrReuse error step (Go incremental = C incremental and Go
// fresh = C fresh), and Go incremental = Go fresh on a clean step.
func d8InvariantTerm(step *grammarreceipt.StepResult, verdict editsession.D8Verdict) bool {
	if verdict.Comparison == editsession.D8ComparisonErrReuse {
		return verdict.Pass
	}
	return step.GoIncrementalEqualsFresh
}

// applyIncrementalInvariant records one step's invariant accounting: the
// failure counters that apply to its D8 comparison, each Go root's
// coverage against its own C counterpart, and StepsPassed. Invariant
// predicates are counted only where they apply to this step's D8
// comparison: the Go incremental/fresh equality is required on a clean
// comparison, and each Go root's coverage is compared with its own C
// counterpart.
func applyIncrementalInvariant(step *grammarreceipt.StepResult, invariant *grammarreceipt.InvariantResult, in incrementalInvariantInput) {
	verdict := in.verdict
	errReuseStep := verdict.Comparison == editsession.D8ComparisonErrReuse
	incCoverageRoot := d8CounterpartRoot(errReuseStep, in.cIncrementalRoot, in.cFreshRoot)
	if verdict.Comparison == editsession.D8ComparisonClean && !step.GoIncrementalEqualsFresh {
		invariant.IncrementalFreshFailures++
		failure := grammarreceipt.Failure{Category: "incremental-fresh-mismatch", Path: step.Site, GoValue: in.incDigest, CValue: in.freshDigest, Error: joinErrors(in.incDigestErr, in.freshDigestErr)}
		appendInvariantFailure(invariant, failure)
		if step.Failure == nil {
			step.Failure = &failure
		}
	}
	if errReuseStep && !verdict.Pass {
		invariant.D8ErrReuseFailures++
		goValue, cValue := in.incDigest, in.cIncrementalDigest
		if incFails, freshFails := d8FailureSides(verdict); freshFails && !incFails {
			goValue, cValue = in.freshDigest, in.cFreshDigest
		}
		failure := grammarreceipt.Failure{
			Category: "d8-err-reuse-mismatch", Path: step.Site,
			GoValue: goValue, CValue: cValue,
			Error: strings.Join(append(append([]string(nil), verdict.FailedComparisons...), verdict.Missing...), ","),
		}
		appendInvariantFailure(invariant, failure)
	}
	if !rootCoversLikeC(in.incrementalRoot, in.sourceLen, incCoverageRoot) && in.incrementalTree.ParseStopReason() == gotreesitter.ParseStopAccepted {
		invariant.RootCoverageFailures++
		failure := grammarreceipt.Failure{Category: "root-does-not-cover-input", Path: step.Site, GoValue: fmt.Sprintf("%d:%d", in.incrementalRoot.StartByte(), in.incrementalRoot.EndByte()), Error: fmt.Sprint(in.incrementalTree.ParseStopReason())}
		appendInvariantFailure(invariant, failure)
		if step.Failure == nil {
			step.Failure = &failure
		}
	}
	if in.incrementalRoot.IsError() && !in.incrementalRoot.HasError() {
		invariant.ErrorRootFailures++
		failure := grammarreceipt.Failure{Category: "error-root-without-has-error", Path: step.Site}
		appendInvariantFailure(invariant, failure)
		if step.Failure == nil {
			step.Failure = &failure
		}
	}
	if !rootCoversLikeC(in.freshRoot, in.sourceLen, in.cFreshRoot) && in.freshTree.ParseStopReason() == gotreesitter.ParseStopAccepted {
		invariant.RootCoverageFailures++
		failure := grammarreceipt.Failure{Category: "fresh-root-does-not-cover-input", Path: step.Site, GoValue: fmt.Sprintf("%d:%d", in.freshRoot.StartByte(), in.freshRoot.EndByte()), Error: fmt.Sprint(in.freshTree.ParseStopReason())}
		appendInvariantFailure(invariant, failure)
		if step.Failure == nil {
			step.Failure = &failure
		}
	}
	if in.freshRoot.IsError() && !in.freshRoot.HasError() {
		invariant.ErrorRootFailures++
		failure := grammarreceipt.Failure{Category: "fresh-error-root-without-has-error", Path: step.Site}
		appendInvariantFailure(invariant, failure)
		if step.Failure == nil {
			step.Failure = &failure
		}
	}
	step.InvariantPass = d8InvariantTerm(step, verdict) &&
		rootCoverageExplained(in.incrementalRoot, in.incrementalTree, in.sourceLen, incCoverageRoot) && (!in.incrementalRoot.IsError() || in.incrementalRoot.HasError()) &&
		rootCoverageExplained(in.freshRoot, in.freshTree, in.sourceLen, in.cFreshRoot) && (!in.freshRoot.IsError() || in.freshRoot.HasError())
	if step.InvariantPass {
		invariant.StepsPassed++
	}
}

// finishIncrementalStep applies the D8 verdict for a step. A C incremental
// split is preserved as diagnostic evidence (CIncrementalFailure), never as
// the verdict itself: on an ErrReuse error step it is permitted when Go
// matches each C counterpart, and on a clean step it is diagnostic only.
func finishIncrementalStep(step *grammarreceipt.StepResult, verdict editsession.D8Verdict) {
	step.D8Comparison = string(verdict.Comparison)
	step.D8Pass = verdict.Pass
	if step.CIncrementalFailure == nil && verdict.CIncrementalAvailable && verdict.CFreshAvailable && !verdict.CIncrementalEqualsFresh {
		step.CIncrementalFailure = &grammarreceipt.Failure{Category: "c-incremental-fresh-mismatch", Path: step.Site, GoValue: step.CIncrementalSHA256, CValue: step.CFreshSHA256}
	}
	step.Pass = verdict.Pass && step.InvariantPass && step.Failure == nil
}

func appendIncrementalFailure(result *grammarreceipt.ParityResult, step grammarreceipt.StepResult) {
	if step.Failure != nil {
		if result.FirstFailure == nil {
			failure := *step.Failure
			result.FirstFailure = &failure
		}
	}
	result.Mismatched++
	result.Steps = append(result.Steps, step)
}

func appendInvariantFailure(result *grammarreceipt.InvariantResult, failure grammarreceipt.Failure) {
	if len(result.Failures) < 64 {
		result.Failures = append(result.Failures, failure)
	}
}

func cPoint(point gotreesitter.Point) sitter.Point {
	return sitter.Point{Row: uint(point.Row), Column: uint(point.Column)}
}

func parseFresh(entry grammars.LangEntry, lang *gotreesitter.Language, parser *gotreesitter.Parser, source []byte) (*gotreesitter.Tree, error) {
	if entry.TokenSourceFactory == nil {
		return parser.Parse(source)
	}
	return parser.ParseWithTokenSourceFactory(source, func(input []byte) (gotreesitter.TokenSource, error) {
		tokenSource := entry.TokenSourceFactory(input, lang)
		if tokenSource == nil {
			return nil, fmt.Errorf("grammar %s token source factory returned nil", entry.Name)
		}
		return tokenSource, nil
	})
}

func parseIncremental(entry grammars.LangEntry, lang *gotreesitter.Language, parser *gotreesitter.Parser, source []byte, oldTree *gotreesitter.Tree) (*gotreesitter.Tree, error) {
	if entry.TokenSourceFactory == nil {
		return parser.ParseIncremental(source, oldTree)
	}
	return parser.ParseIncrementalWithTokenSourceFactory(source, oldTree, func(input []byte) (gotreesitter.TokenSource, error) {
		tokenSource := entry.TokenSourceFactory(input, lang)
		if tokenSource == nil {
			return nil, fmt.Errorf("grammar %s token source factory returned nil", entry.Name)
		}
		return tokenSource, nil
	})
}

func rootCovers(root *gotreesitter.Node, length int) bool {
	return root != nil && root.StartByte() == 0 && int(root.EndByte()) >= length
}

// rootCoversLikeC reports whether root covers the whole input the way the
// locked C runtime's root does. C's root span excludes leading padding, so
// its root can start after byte 0 (on "\na" both roots span bytes 1..2). A
// Go root that does not start at byte 0 passes only when C's root also
// starts after byte 0, the two spans are identical, and the root reaches the
// end of the input. Without a C root the strict rule applies.
func rootCoversLikeC(root *gotreesitter.Node, length int, cRoot *sitter.Node) bool {
	if rootCovers(root, length) {
		return true
	}
	if root == nil || cRoot == nil || cRoot.StartByte() == 0 {
		return false
	}
	return uint(root.StartByte()) == cRoot.StartByte() &&
		uint(root.EndByte()) == cRoot.EndByte() &&
		int(root.EndByte()) >= length
}

func rootCoverageExplained(root *gotreesitter.Node, tree *gotreesitter.Tree, length int, cRoot *sitter.Node) bool {
	return tree != nil && (rootCoversLikeC(root, length, cRoot) || tree.ParseStopReason() != gotreesitter.ParseStopAccepted)
}

func goDigest(tree *gotreesitter.Tree, lang *gotreesitter.Language) (string, error) {
	if tree == nil || tree.RootNode() == nil {
		return "", errors.New("nil Go tree")
	}
	inspection, err := benchfixtures.InspectGoTree(tree.RootNode(), lang)
	if err != nil {
		return "", err
	}
	return inspection.SHA256, nil
}

func goTreeDigest(tree *gotreesitter.Tree, lang *gotreesitter.Language) string {
	digest, _ := goDigest(tree, lang)
	return digest
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func joinErrors(a, b error) string {
	var details []string
	if a != nil {
		details = append(details, a.Error())
	}
	if b != nil {
		details = append(details, b.Error())
	}
	return strings.Join(details, "; ")
}

func sha256String(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func hashFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return sha256String(data), nil
}
