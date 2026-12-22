//go:build cgo && (treesitter_c_parity || treesitter_c_bench)

package cgoharness

/*
#cgo linux LDFLAGS: -ldl
#cgo freebsd LDFLAGS: -ldl
#cgo netbsd LDFLAGS: -ldl
#cgo openbsd LDFLAGS: -ldl
#include <dlfcn.h>
#include <stdlib.h>

typedef const void* (*ts_parity_lang_fn)(void);

static void* tsParityOpen(const char* path) {
	dlerror();
	return dlopen(path, RTLD_NOW | RTLD_LOCAL);
}

static void* tsParitySymbol(void* handle, const char* name) {
	dlerror();
	return dlsym(handle, name);
}

static int tsParityClose(void* handle) {
	return dlclose(handle);
}

static const char* tsParityError(void) {
	return dlerror();
}

static const void* tsParityCall(void* symbol) {
	ts_parity_lang_fn fn = (ts_parity_lang_fn)symbol;
	return fn();
}
*/
import "C"

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/odvcencio/gotreesitter/internal/grammarpatch"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

type parityLockEntry struct {
	Name    string
	RepoURL string
	Commit  string
	Subdir  string
}

type parityCRef struct {
	lang       *sitter.Language
	raw        unsafe.Pointer // the TSLanguage the shared object returned
	handle     unsafe.Pointer
	soPath     string
	symbol     string // the function in soPath that returns the TSLanguage
	freshProof *COracleFreshSourceProof
}

// COracleFreshSourceProof is available only from a qualifying cold build.
type COracleFreshSourceProof struct {
	Schema         string            `json:"schema"`
	Mode           string            `json:"mode"`
	Language       string            `json:"language"`
	Repo           string            `json:"repo"`
	Commit         string            `json:"commit"`
	Subdir         string            `json:"subdir"`
	ExpectedParser string            `json:"expected_parser"`
	ActualParser   string            `json:"actual_parser"`
	ParserSHA256   string            `json:"parser_sha256"`
	ABI            int               `json:"abi"`
	Sources        map[string]string `json:"sources"`
	ArtifactSHA256 string            `json:"artifact_sha256"`
}

type paritySourceCapture struct {
	srcDir, parserPath string
	sources            []string
	regenerated        bool
}

const (
	parityMinLanguageVersion = 13
	parityMaxLanguageVersion = 15
	parityGenerateABI        = 15
	parityRepoRootEnv        = "GTS_PARITY_REPO_ROOT"
	parityCBuildCacheEnv     = "GTS_PARITY_C_REF_BUILD_CACHE"
	parityCBuildJobsEnv      = "GTS_PARITY_C_REF_BUILD_JOBS"
	parityExtraLockEnv       = "GTS_PARITY_EXTRA_LOCK"
)

// The C oracle contract is intentionally explicit. The Go binding release is
// pinned by commit and replaced with harness-local sources in go.mod.
// The independently pinned runtime and binding patch are authenticated by
// internal/coracle/upstream.json. Grammar commits come from
// grammars/languages.lock.
const (
	COracleContractVersion = "tree-sitter-c-v1"
	COracleBindingModule   = "github.com/tree-sitter/go-tree-sitter"
	COracleBindingVersion  = "v0.25.0"
	COracleBindingCommit   = "adc13ffd8b2c0b01b878fda9f7c422ce0df5fad3"
	COracleRuntimeVersion  = "0.27.1"
	COracleRuntimeCommit   = "10eb5ac119eec9cb4267a8e035066473983f5f3a"
	COracleWorkCountPatch  = "tree_sitter_v0_27_1.patch"
	COracleGrammarCFlags   = "-std=c11 -fPIC -O2 -fno-strict-aliasing -fsigned-char -I ."
)

// COracleBuildIdentity describes the in-process cgo parity transport. The
// tree-sitter runtime is statically included by go-tree-sitter in the Go test
// binary. The exact locked grammar is an -O2 shared object loaded with dlopen.
// Publication throughput uses pure_c/run_go_benchmark.sh instead, which links
// both the same runtime and grammar statically into a standalone executable.
type COracleBuildIdentity struct {
	Contract              string `json:"contract"`
	Transport             string `json:"transport"`
	BindingModule         string `json:"binding_module"`
	BindingVersion        string `json:"binding_version"`
	BindingCommit         string `json:"binding_commit"`
	RuntimeVersion        string `json:"runtime_version"`
	RuntimeCommit         string `json:"runtime_commit"`
	RuntimeLinkage        string `json:"runtime_linkage"`
	SourcesManifestSHA256 string `json:"sources_manifest_sha256"`
	Language              string `json:"language"`
	GrammarRepo           string `json:"grammar_repo"`
	GrammarCommit         string `json:"grammar_commit"`
	GrammarSubdir         string `json:"grammar_subdir"`
	GrammarPatchIdentity  string `json:"grammar_patch_identity"`
	GrammarLinkage        string `json:"grammar_linkage"`
	GrammarCompileFlags   string `json:"grammar_compile_flags"`
	CompilerPath          string `json:"compiler_path"`
	CompilerVersion       string `json:"compiler_version"`
	GrammarArtifactPath   string `json:"grammar_artifact_path"`
	GrammarArtifactSHA256 string `json:"grammar_artifact_sha256"`
}

var languageVersionPattern = regexp.MustCompile(`(?m)^#define\s+LANGUAGE_VERSION\s+(\d+)`)

type parityCRefBuild struct {
	done chan struct{}
	ref  *parityCRef
	err  error
}

var parityCRefState = struct {
	once          sync.Once
	lock          map[string]parityLockEntry
	rootDir       string
	buildCacheDir string
	buildSem      chan struct{}

	mu       sync.Mutex
	refs     map[string]*parityCRef
	inflight map[string]*parityCRefBuild
	err      error
}{}

// parityRemoveCRefRoot removes the parity C temp root created by
// COracleLanguage. The loaded .so files must stay until the process ends,
// so this runs from TestMain after m.Run() finishes.
func parityRemoveCRefRoot() {
	parityCRefState.mu.Lock()
	rootDir := parityCRefState.rootDir
	parityCRefState.rootDir = ""
	parityCRefState.mu.Unlock()
	parityRemoveCRefRootPath(rootDir)
}

// parityRemoveCRefRootPath removes rootDir only when it is under
// os.TempDir(). It reports whether the removal happened; a missing
// folder under os.TempDir() counts as removed.
func parityRemoveCRefRootPath(rootDir string) bool {
	if rootDir == "" {
		return false
	}
	tempDir, err := filepath.Abs(os.TempDir())
	if err != nil {
		return false
	}
	root, err := filepath.Abs(rootDir)
	if err != nil {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	if resolved, err := filepath.EvalSymlinks(tempDir); err == nil {
		tempDir = resolved
	}
	rel, err := filepath.Rel(tempDir, root)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	if err := os.RemoveAll(root); err != nil {
		return false
	}
	return true
}

// COracleLanguage loads a C reference language compiled from the pinned
// grammars/languages.lock commit. An optional extra lock can add opt-in
// grammars without changing the default grammar lock. It is the single
// in-process binding used by both treesitter_c_parity and treesitter_c_bench.
func COracleLanguage(name string) (*sitter.Language, error) {
	parityCRefState.once.Do(func() {
		lockPath, err := findParityLockPath()
		if err != nil {
			parityCRefState.err = err
			return
		}
		lock, err := loadParityLock(lockPath)
		if err != nil {
			parityCRefState.err = err
			return
		}
		if extraLockPath := strings.TrimSpace(os.Getenv(parityExtraLockEnv)); extraLockPath != "" {
			extraLock, err := loadParityLock(extraLockPath)
			if err != nil {
				parityCRefState.err = fmt.Errorf("load extra parity lock: %w", err)
				return
			}
			for name, entry := range extraLock {
				if _, exists := lock[name]; exists {
					parityCRefState.err = fmt.Errorf("extra parity lock duplicates %q", name)
					return
				}
				lock[name] = entry
			}
		}
		rootDir, err := os.MkdirTemp("", "gotreesitter-parity-c-*")
		if err != nil {
			parityCRefState.err = fmt.Errorf("create parity temp root: %w", err)
			return
		}
		parityCRefState.lock = lock
		parityCRefState.rootDir = rootDir
		parityCRefState.buildCacheDir = parityDefaultCBuildCacheDir(lockPath)
		parityCRefState.buildSem = make(chan struct{}, parityCBuildJobs())
		parityCRefState.refs = make(map[string]*parityCRef)
		parityCRefState.inflight = make(map[string]*parityCRefBuild)
	})
	if parityCRefState.err != nil {
		return nil, parityCRefState.err
	}

	parityCRefState.mu.Lock()
	if ref, ok := parityCRefState.refs[name]; ok {
		parityCRefState.mu.Unlock()
		return ref.lang, nil
	}
	entry, ok := parityCRefState.lock[name]
	if !ok {
		parityCRefState.mu.Unlock()
		return nil, fmt.Errorf("parity lock has no entry for %q", name)
	}
	if build := parityCRefState.inflight[name]; build != nil {
		parityCRefState.mu.Unlock()
		<-build.done
		if build.err != nil {
			return nil, build.err
		}
		return build.ref.lang, nil
	}

	build := &parityCRefBuild{done: make(chan struct{})}
	parityCRefState.inflight[name] = build
	rootDir := parityCRefState.rootDir
	cacheDir := parityCRefState.buildCacheDir
	buildSem := parityCRefState.buildSem
	parityCRefState.mu.Unlock()

	buildSem <- struct{}{}
	ref, err := func() (*parityCRef, error) {
		defer func() { <-buildSem }()
		return buildParityCRef(rootDir, cacheDir, entry)
	}()

	parityCRefState.mu.Lock()
	build.ref = ref
	build.err = err
	if err != nil {
		delete(parityCRefState.inflight, name)
		close(build.done)
		parityCRefState.mu.Unlock()
		return nil, err
	}
	parityCRefState.refs[name] = ref
	delete(parityCRefState.inflight, name)
	close(build.done)
	parityCRefState.mu.Unlock()
	return ref.lang, nil
}

// ParityCLanguage is retained as the parity-facing name for the shared oracle
// binding. Benchmark code must use COracleLanguage rather than another C
// runtime or grammar package.
func ParityCLanguage(name string) (*sitter.Language, error) {
	return COracleLanguage(name)
}

// COracleIdentity loads the language if necessary and returns the exact
// runtime, grammar, compiler and grammar-artifact identity used by the cgo
// transport.
func COracleIdentity(name string) (COracleBuildIdentity, error) {
	manifest := sitter.SourceManifest()
	var provenance struct {
		Pins map[string]string `json:"pins"`
	}
	if err := json.Unmarshal(manifest, &provenance); err != nil {
		return COracleBuildIdentity{}, fmt.Errorf("decode compiled oracle provenance: %w", err)
	}
	for key, want := range map[string]string{"BindingCommit": COracleBindingCommit, "BindingVersion": COracleBindingVersion, "RuntimeCommit": COracleRuntimeCommit, "RuntimeVersion": COracleRuntimeVersion} {
		if provenance.Pins[key] != want {
			return COracleBuildIdentity{}, fmt.Errorf("compiled C oracle %s=%s, contract requires %s", key, provenance.Pins[key], want)
		}
	}
	manifestSHA := sha256.Sum256(manifest)
	if _, err := COracleLanguage(name); err != nil {
		return COracleBuildIdentity{}, err
	}

	parityCRefState.mu.Lock()
	entry := parityCRefState.lock[name]
	ref := parityCRefState.refs[name]
	parityCRefState.mu.Unlock()
	if ref == nil {
		return COracleBuildIdentity{}, fmt.Errorf("C oracle %q has no loaded reference", name)
	}

	artifactSHA, err := fileSHA256(ref.soPath)
	if err != nil {
		return COracleBuildIdentity{}, fmt.Errorf("hash C oracle grammar artifact: %w", err)
	}
	compilerPath, compilerVersion := cOracleCompilerIdentity()
	patchIdentity, err := cOraclePatchIdentity(entry)
	if err != nil {
		return COracleBuildIdentity{}, err
	}
	return COracleBuildIdentity{
		Contract:              COracleContractVersion,
		Transport:             "cgo_parity_binding",
		BindingModule:         COracleBindingModule,
		BindingVersion:        COracleBindingVersion,
		BindingCommit:         COracleBindingCommit,
		RuntimeVersion:        COracleRuntimeVersion,
		RuntimeCommit:         COracleRuntimeCommit,
		SourcesManifestSHA256: hex.EncodeToString(manifestSHA[:]),
		RuntimeLinkage:        "static_cgo_test_binary",
		Language:              name,
		GrammarRepo:           entry.RepoURL,
		GrammarCommit:         entry.Commit,
		GrammarSubdir:         entry.Subdir,
		GrammarPatchIdentity:  patchIdentity,
		GrammarLinkage:        "shared_dlopen",
		GrammarCompileFlags:   COracleGrammarCFlags,
		CompilerPath:          compilerPath,
		CompilerVersion:       compilerVersion,
		GrammarArtifactPath:   ref.soPath,
		GrammarArtifactSHA256: artifactSHA,
	}, nil
}

// COracleFreshProof returns no proof for cache hits or unqualified cold builds.
// The returned data is independent of the loader's retained state.
func COracleFreshProof(name string) *COracleFreshSourceProof {
	parityCRefState.mu.Lock()
	defer parityCRefState.mu.Unlock()
	ref := parityCRefState.refs[name]
	if ref == nil || ref.freshProof == nil {
		return nil
	}
	p := *ref.freshProof
	p.Sources = make(map[string]string, len(ref.freshProof.Sources))
	for k, v := range ref.freshProof.Sources {
		p.Sources[k] = v
	}
	return &p
}

// cOraclePatchIdentity binds the effective per-language patch configuration and
// contents, not unrelated changes elsewhere in the grammar lock or patch tree.
func cOraclePatchIdentity(entry parityLockEntry) (string, error) {
	spec, ok := grammarpatch.Lookup(entry.Name)
	if !ok {
		return "none", nil
	}
	return parityPreparationIdentityForSpec(spec)
}

// parityPreparationIdentityForSpec is the fallible grammar preparation
// identity for one patch specification: the serialized Spec (including
// RegenerateParser, GeneratorVersion, GenerateFromJSON,
// InstallDependencies and ExtraFile) bound to the ordered patch digests. A
// patch-read error is returned, never a placeholder identity.
func parityPreparationIdentityForSpec(spec grammarpatch.Spec) (string, error) {
	patches, err := parityGrammarPatches(spec, spec.File)
	if err != nil {
		return "", err
	}
	return parityPatchIdentityForSpec(spec, patches)
}

func parityPatchIdentityForSpec(spec grammarpatch.Spec, patches []parityGrammarPatch) (string, error) {
	config, err := json.Marshal(spec)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(append(append(config, 0), parityPatchDigests(patches)...))
	return hex.EncodeToString(sum[:]), nil
}

// COracleDeepDigest returns the gts-deep-tree-v1 structural digest emitted by the
// static publication artifact's --dump mode. It covers cross-runtime symbol
// identity through type+named, byte and point spans, extra/missing/error
// flags, child order and incoming field identity.
func COracleDeepDigest(tree *sitter.Tree) (string, error) {
	return cOracleDeepDigest(tree, time.Time{})
}

var errCOracleDeepDigestTimeout = errors.New("C oracle deep digest exceeded wall timeout")

// cOracleDeepDigestWithin applies a wall bound to digest materialization. The
// parser timeout has already ended when admission reaches this walk, so the
// digest needs its own independent bound.
func cOracleDeepDigestWithin(tree *sitter.Tree, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		return "", errCOracleDeepDigestTimeout
	}
	return cOracleDeepDigest(tree, time.Now().Add(timeout))
}

func cOracleDeepDigest(tree *sitter.Tree, deadline time.Time) (string, error) {
	if tree == nil || tree.RootNode() == nil {
		return "", fmt.Errorf("cannot digest nil C oracle tree")
	}
	checkDeadline := func() error {
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return errCOracleDeepDigestTimeout
		}
		return nil
	}
	if err := checkDeadline(); err != nil {
		return "", err
	}
	h := sha256.New()
	_, _ = h.Write([]byte("gts-deep-tree-v1\x00"))
	root := tree.RootNode()
	cursor := root.Walk()
	defer cursor.Close()
	writeCOracleDeepNodeHeader(h, root, "")
	for {
		if err := checkDeadline(); err != nil {
			return "", err
		}
		if cursor.GotoFirstChild() {
			writeCOracleDeepNodeHeader(h, cursor.Node(), cursor.FieldName())
			continue
		}
		for !cursor.GotoNextSibling() {
			if err := checkDeadline(); err != nil {
				return "", err
			}
			if !cursor.GotoParent() {
				return hex.EncodeToString(h.Sum(nil)), nil
			}
		}
		writeCOracleDeepNodeHeader(h, cursor.Node(), cursor.FieldName())
	}
}

func writeCOracleDeepNodeHeader(h hash.Hash, node *sitter.Node, field string) {
	writeCOracleDeepString(h, node.Kind())
	writeCOracleDeepString(h, field)
	writeCOracleDeepU32(h, uint32(node.StartByte()))
	writeCOracleDeepU32(h, uint32(node.EndByte()))
	start := node.StartPosition()
	end := node.EndPosition()
	writeCOracleDeepU32(h, uint32(start.Row))
	writeCOracleDeepU32(h, uint32(start.Column))
	writeCOracleDeepU32(h, uint32(end.Row))
	writeCOracleDeepU32(h, uint32(end.Column))
	var flags byte
	if node.IsNamed() {
		flags |= 1 << 0
	}
	if node.IsExtra() {
		flags |= 1 << 1
	}
	if node.IsMissing() {
		flags |= 1 << 2
	}
	if node.IsError() {
		flags |= 1 << 3
	}
	if node.HasError() {
		flags |= 1 << 4
	}
	_, _ = h.Write([]byte{flags})
	childCount := node.ChildCount()
	writeCOracleDeepU32(h, uint32(childCount))
}

func writeCOracleDeepU32(h hash.Hash, value uint32) {
	var buf [4]byte
	binary.LittleEndian.PutUint32(buf[:], value)
	_, _ = h.Write(buf[:])
}

func writeCOracleDeepString(h hash.Hash, value string) {
	writeCOracleDeepU32(h, uint32(len(value)))
	_, _ = h.Write([]byte(value))
}

func findParityLockPath() (string, error) {
	candidates := []string{
		filepath.Join("grammars", "languages.lock"),
		filepath.Join("..", "grammars", "languages.lock"),
	}
	for _, path := range candidates {
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("could not find grammars/languages.lock from cgo_harness")
}

func buildParityCRef(rootDir, cacheDir string, entry parityLockEntry) (*parityCRef, error) {
	if ref, ok := loadCachedParityCRef(cacheDir, entry); ok {
		return ref, nil
	}

	repoDir, localRepo := parityLocalRepoDir(entry)
	if !localRepo {
		// Compute a temp clone destination under rootDir.
		repoDir = filepath.Join(rootDir, "repos", paritySafeName(entry.Name))
		commitShort := entry.Commit
		if len(commitShort) > 12 {
			commitShort = commitShort[:12]
		}
		if cacheDir := parityRepoCacheDir(); cacheDir != "" {
			cachedRepo, cacheErr := findCachedParityRepo(cacheDir, entry.Name, commitShort)
			if cacheErr != nil {
				return nil, fmt.Errorf("%s: parity repo cache miss: %w", entry.Name, cacheErr)
			}
			if err := clonePinnedRepoFromLocalCache(cachedRepo, entry.Commit, repoDir); err != nil {
				return nil, fmt.Errorf("%s: clone pinned repo from local cache: %w", entry.Name, err)
			}
		} else if err := clonePinnedRepo(entry.RepoURL, entry.Commit, repoDir); err != nil {
			return nil, fmt.Errorf("%s: clone pinned repo: %w", entry.Name, err)
		}
	}
	repoKind := "pinned parity repository"
	if localRepo {
		repoKind = "local parity repository"
	}
	if err := verifyPinnedRepo(repoDir, entry.Commit); err != nil {
		return nil, fmt.Errorf("%s: %s %s rejected: %w", entry.Name, repoKind, repoDir, err)
	}
	var candidate *COracleFreshSourceProof
	if os.Getenv("GTS_W5_PRIVATE_ORACLE_PREPARE") != "" {
		candidate = freshParserCandidate(repoDir, entry)
	}
	stageDir := ""
	if localRepo {
		// A local checkout is immutable input: prepared sources go to a
		// private staged copy. A fresh clone under rootDir is already
		// private, so it is patched in place (stageDir empty).
		stageDir = filepath.Join(rootDir, "repos", paritySafeName(entry.Name))
	}
	preparedDir, err := prepareParityGrammarSource(entry, repoDir, stageDir)
	if err != nil {
		return nil, fmt.Errorf("%s: prepare grammar source: %w", entry.Name, err)
	}
	repoDir = preparedDir

	buildDir := filepath.Join(rootDir, "build", paritySafeName(entry.Name))
	if err := os.MkdirAll(buildDir, 0o755); err != nil {
		return nil, fmt.Errorf("%s: mkdir build dir: %w", entry.Name, err)
	}
	soPath := filepath.Join(buildDir, "parser.so")
	var capture paritySourceCapture
	if err := compileParserShared(entry, repoDir, soPath, buildDir, &capture); err != nil {
		return nil, fmt.Errorf("%s: compile parser shared library: %w", entry.Name, err)
	}

	var loadErrs []string
	for _, symbol := range parityLanguageSymbols(entry) {
		ref, err := loadParitySharedLanguage(soPath, symbol)
		if err == nil {
			ref.freshProof = finishFreshParserProof(repoDir, entry, soPath, candidate, capture)
			storeCachedParityCRef(cacheDir, entry, soPath)
			return ref, nil
		}
		loadErrs = append(loadErrs, fmt.Sprintf("%s: %v", symbol, err))
	}
	return nil, fmt.Errorf("%s: load language symbol failed: %s", entry.Name, strings.Join(loadErrs, "; "))
}

// pinnedSourceDigest rejects symlinks, paths outside the checkout, untracked
// files, and bytes that differ from the pinned tree, including filter changes.
func pinnedSourceDigest(repoDir, path string) (string, string, bool) {
	rel, err := filepath.Rel(repoDir, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", "", false
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || filepath.Clean(resolved) != filepath.Clean(path) {
		return "", "", false
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", "", false
	}
	rel = filepath.ToSlash(rel)
	tree, err := parityGitStdout(repoDir, "ls-tree", "-z", "HEAD", "--", rel)
	if err != nil {
		return "", "", false
	}
	parts := strings.SplitN(strings.TrimSuffix(tree, "\x00"), "\t", 2)
	if len(parts) != 2 || parts[1] != rel {
		return "", "", false
	}
	fields := strings.Fields(parts[0])
	if len(fields) != 3 || fields[1] != "blob" || !pinnedRepoModeMatches(fields[0], info.Mode()) {
		return "", "", false
	}
	blob, err := parityGitStdout(repoDir, "hash-object", "--no-filters", "--", rel)
	if err != nil || strings.TrimSpace(blob) != fields[2] {
		return "", "", false
	}
	hash, err := fileSHA256(path)
	return rel, hash, err == nil
}

func freshParserCandidate(repoDir string, entry parityLockEntry) *COracleFreshSourceProof {
	if _, patched := grammarpatch.Lookup(entry.Name); patched {
		return nil
	}
	path := filepath.Join(repoDir, entry.Subdir, "parser.c")
	rel, hash, ok := pinnedSourceDigest(repoDir, path)
	if !ok {
		return nil
	}
	abi, ok := readParserLanguageVersion(path)
	if !ok || abi < parityMinLanguageVersion || abi > parityMaxLanguageVersion {
		return nil
	}
	return &COracleFreshSourceProof{Schema: "w5-fresh-source-v1", Mode: "committed-parser-no-patch-no-regeneration", Language: entry.Name, Repo: entry.RepoURL, Commit: entry.Commit, Subdir: entry.Subdir, ExpectedParser: rel, ParserSHA256: hash, ABI: abi}
}

func finishFreshParserProof(repoDir string, entry parityLockEntry, soPath string, candidate *COracleFreshSourceProof, capture paritySourceCapture) *COracleFreshSourceProof {
	if candidate == nil || capture.regenerated || capture.parserPath != filepath.Join(repoDir, entry.Subdir, "parser.c") || capture.srcDir != filepath.Join(repoDir, entry.Subdir) {
		return nil
	}
	if err := verifyPinnedRepo(repoDir, entry.Commit); err != nil {
		return nil
	}
	ignored, err := parityGitStdout(repoDir, "ls-files", "--others", "--ignored", "--exclude-standard", "-z")
	if err != nil || ignored != "" {
		return nil
	}
	tracked, err := parityGitStdout(repoDir, "ls-files", "--stage", "-z")
	if err != nil {
		return nil
	}
	for _, record := range strings.Split(tracked, "\x00") {
		if record != "" && !strings.HasPrefix(record, "100644 ") && !strings.HasPrefix(record, "100755 ") {
			return nil
		}
	}
	sources := make(map[string]string, len(capture.sources))
	for _, path := range capture.sources {
		rel, hash, ok := pinnedSourceDigest(repoDir, path)
		if !ok {
			return nil
		}
		sources[rel] = hash
	}
	if sources[candidate.ExpectedParser] != candidate.ParserSHA256 {
		return nil
	}
	abi, ok := readParserLanguageVersion(capture.parserPath)
	if !ok || abi != candidate.ABI {
		return nil
	}
	artifact, err := fileSHA256(soPath)
	if err != nil {
		return nil
	}
	proof := *candidate
	proof.ActualParser = candidate.ExpectedParser
	proof.Sources = sources
	proof.ArtifactSHA256 = artifact
	return &proof
}

func parityCBuildJobs() int {
	raw := strings.TrimSpace(os.Getenv(parityCBuildJobsEnv))
	if raw == "" {
		return 1
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 1
	}
	return n
}

func parityDefaultCBuildCacheDir(lockPath string) string {
	raw := strings.TrimSpace(os.Getenv(parityCBuildCacheEnv))
	switch strings.ToLower(raw) {
	case "0", "false", "off", "none", "no":
		return ""
	}
	if raw != "" {
		if abs, err := filepath.Abs(raw); err == nil {
			return abs
		}
		return raw
	}

	repoRoot := filepath.Dir(filepath.Dir(lockPath))
	if abs, err := filepath.Abs(repoRoot); err == nil {
		repoRoot = abs
	}
	return filepath.Join(repoRoot, "harness_out", "parity_c_ref_cache", runtime.GOOS+"_"+runtime.GOARCH)
}

// parityArtifactCacheVersion invalidates artifact-cache entries built
// before the complete preparation recipe (and the ignored-input policy)
// were part of cache identity. Bump it whenever the recipe embedded in a
// cached artifact changes meaning.
const parityArtifactCacheVersion = "parity-artifact-cache-v2"

func parityCachedSOPath(cacheDir string, entry parityLockEntry) string {
	path, _ := parityCachedSOPathWithError(cacheDir, entry)
	return path
}

// parityCachedSOPathWithError fails closed on a preparation-identity
// error: an unreadable patch must prevent cache reuse instead of falling
// back to a placeholder identity. An empty cacheDir keeps cache-disabled
// behaviour and returns ("", nil).
func parityCachedSOPathWithError(cacheDir string, entry parityLockEntry) (string, error) {
	if strings.TrimSpace(cacheDir) == "" {
		return "", nil
	}
	patchIdentity, err := cOraclePatchIdentity(entry)
	if err != nil {
		return "", fmt.Errorf("compute grammar preparation identity for %s: %w", entry.Name, err)
	}
	return parityCacheSOPathForIdentity(cacheDir, entry, patchIdentity), nil
}

// parityCacheSOPathForIdentity derives the artifact-cache path from the
// fallible preparation identity used for COracleIdentity, so the reported
// recipe and the recipe identifying the cached artifact cannot disagree.
func parityCacheSOPathForIdentity(cacheDir string, entry parityLockEntry, patchIdentity string) string {
	compilerPath, compilerVersion := cOracleCompilerIdentity()
	keyInput := strings.Join([]string{
		parityArtifactCacheVersion,
		entry.Name,
		entry.RepoURL,
		entry.Commit,
		entry.Subdir,
		patchIdentity,
		parityPinnedGenerators[entry.Name],
		COracleGrammarCFlags,
		compilerPath,
		compilerVersion,
		strconv.Itoa(parityMinLanguageVersion),
		strconv.Itoa(parityMaxLanguageVersion),
		strconv.Itoa(parityGenerateABI),
		runtime.GOOS,
		runtime.GOARCH,
	}, "\x00")
	sum := sha256.Sum256([]byte(keyInput))
	return filepath.Join(cacheDir, paritySafeName(entry.Name)+"-"+hex.EncodeToString(sum[:])[:16]+".so")
}

type parityGrammarPatch struct {
	name   string
	path   string
	digest string
}

func parityGrammarPatches(spec any, primary string) ([]parityGrammarPatch, error) {
	names := []string{primary}
	// The paired harness is built against the root modules of both revisions.
	if multi, ok := spec.(interface{ PatchFiles() []string }); ok {
		names = multi.PatchFiles()
	}
	patches := make([]parityGrammarPatch, 0, len(names))
	for _, name := range names {
		rel := filepath.Join("grammars", "patches", name)
		path := rel
		if _, err := os.Stat(path); os.IsNotExist(err) {
			path = filepath.Join("..", rel)
		}
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("find grammar patch %s: %w", name, err)
		}
		digest, err := fileSHA256(absolute)
		if err != nil {
			return nil, fmt.Errorf("read grammar patch %s: %w", name, err)
		}
		patches = append(patches, parityGrammarPatch{name: name, path: absolute, digest: digest})
	}
	return patches, nil
}

func parityPatchDigests(patches []parityGrammarPatch) string {
	hashes := make([]string, len(patches))
	for i, patch := range patches {
		hashes[i] = patch.digest
	}
	return strings.Join(hashes, "\x00")
}

// prepareParityGrammarSource returns the directory holding the effective
// grammar sources for a verified pinned checkout: a private staged copy
// with the repository-approved grammar patch applied when the checkout
// must stay immutable, otherwise the checkout itself. stageDir is the
// writable-copy destination used when staging is needed; pass "" when
// repoDir is already a private copy (a fresh clone) so nothing is copied.
// This is the shared preparation step for the ordinary parity loader and
// for scanner-coverage builds, so both compile the same effective scanner
// source. Approved generated files created later in the private stage are
// not subject to the pinned-checkout ignored-file policy.
func prepareParityGrammarSource(entry parityLockEntry, repoDir, stageDir string) (string, error) {
	effectiveDir := repoDir
	if parityLocalRepoNeedsWritableStage(entry, repoDir) && stageDir != "" {
		if err := grammarpatch.StageWritableCopy(repoDir, stageDir); err != nil {
			return "", fmt.Errorf("stage writable copy from %s: %w", repoDir, err)
		}
		effectiveDir = stageDir
	}
	if err := applyParityGrammarPatch(entry, effectiveDir); err != nil {
		return "", fmt.Errorf("apply grammar patch: %w", err)
	}
	return effectiveDir, nil
}

func parityLocalRepoNeedsWritableStage(entry parityLockEntry, repoDir string) bool {
	if _, hasPatch := grammarpatch.Lookup(entry.Name); hasPatch {
		return true
	}
	if _, pinned := parityPinnedGenerators[entry.Name]; pinned {
		return true
	}
	parserPath := filepath.Join(repoDir, entry.Subdir, "parser.c")
	if _, err := os.Stat(parserPath); err != nil {
		return true
	}
	if version, ok := readParserLanguageVersion(parserPath); ok &&
		(version < parityMinLanguageVersion || version > parityMaxLanguageVersion) {
		return true
	}
	return false
}

func applyParityGrammarPatch(entry parityLockEntry, repoDir string) error {
	spec, hasPatch := grammarpatch.Lookup(entry.Name)
	if !hasPatch {
		return nil
	}
	patches, err := parityGrammarPatches(spec, spec.File)
	if err != nil {
		return err
	}
	for _, patch := range patches {
		for _, args := range [][]string{{"apply", "--check", patch.path}, {"apply", patch.path}} {
			if err := runCommand(repoDir, "git", args...); err != nil {
				return fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
			}
		}
	}
	if spec.RegenerateParser {
		return regenerateParityGrammar(repoDir, entry.Subdir, spec)
	}
	return nil
}

const parityNPMCIMaxAttempts = 4

var (
	parityNPMCIRetryBaseDelay = 2 * time.Second
	parityNPMCIRetrySleep     = time.Sleep
	parityTransientHTTPCodeRe = regexp.MustCompile(`(?i)\b(?:status(?:\s+code)?|http(?:\s+status)?|response\s+code)[:\s]+(?:408|429|[56]\d\d)\b|\b(?:e408|e429|e[56]\d\d)\b`)
)

func isTransientParityNPMCIError(output string) bool {
	if parityTransientHTTPCodeRe.MatchString(output) {
		return true
	}
	lower := strings.ToLower(output)
	for _, needle := range []string{
		"download failed",
		"econnreset",
		"etimedout",
		"eai_again",
		"enotfound",
		"epipe",
		"econnrefused",
		"ehostunreach",
		"enetunreach",
		"socket hang up",
		"fetch failed",
		"network timeout",
		"premature close",
		"unexpected end of file",
		"unexpected eof",
		"eintegrity",
		"z_buf_error",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func runParityNPMCIWithRetry(repoDir string) error {
	delay := parityNPMCIRetryBaseDelay
	for attempt := 1; attempt <= parityNPMCIMaxAttempts; attempt++ {
		install := exec.Command("npm", "ci")
		install.Dir = repoDir
		out, err := install.CombinedOutput()
		if err == nil {
			return nil
		}
		trimmed := strings.TrimSpace(string(out))
		if attempt == parityNPMCIMaxAttempts || !isTransientParityNPMCIError(trimmed) {
			if attempt > 1 {
				return fmt.Errorf("npm ci (after %d attempts): %v: %s", attempt, err, trimmed)
			}
			return fmt.Errorf("npm ci: %v: %s", err, trimmed)
		}
		parityNPMCIRetrySleep(delay)
		delay *= 2
	}
	return nil
}

// regenerateParityGrammar must also compile against older root revisions: W5
// uses the current oracle harness with both baseline and candidate modules.
func regenerateParityGrammar(repoDir, subdir string, spec any) error {
	if generator, ok := spec.(interface{ RegenerateForHarness(string, string) error }); ok {
		return generator.RegenerateForHarness(repoDir, subdir)
	}
	// Older baseline modules predate the shared generator and use npm ci.
	if err := runParityNPMCIWithRetry(repoDir); err != nil {
		return err
	}
	generator := filepath.Join(repoDir, "node_modules", ".bin", "tree-sitter")
	generate := exec.Command(generator, "generate")
	generate.Dir = filepath.Join(repoDir, filepath.Dir(subdir))
	if out, err := generate.CombinedOutput(); err != nil {
		return fmt.Errorf("tree-sitter generate: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func loadCachedParityCRef(cacheDir string, entry parityLockEntry) (*parityCRef, bool) {
	soPath, err := parityCachedSOPathWithError(cacheDir, entry)
	if err != nil {
		return nil, false
	}
	if soPath == "" {
		return nil, false
	}
	if _, err := os.Stat(soPath); err != nil {
		return nil, false
	}
	ref, err := loadParitySharedLanguageAny(soPath, parityLanguageSymbols(entry))
	if err == nil {
		return ref, true
	}
	_ = os.Remove(soPath)
	return nil, false
}

func storeCachedParityCRef(cacheDir string, entry parityLockEntry, soPath string) {
	cacheSO, err := parityCachedSOPathWithError(cacheDir, entry)
	if err != nil {
		return
	}
	if cacheSO == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(cacheSO), 0o755); err != nil {
		return
	}
	tmp := fmt.Sprintf("%s.tmp.%d.%d", cacheSO, os.Getpid(), time.Now().UnixNano())
	if err := runCommand("", "cp", soPath, tmp); err != nil {
		_ = os.Remove(tmp)
		return
	}
	if err := os.Rename(tmp, cacheSO); err != nil {
		_ = os.Remove(tmp)
	}
}

func parityLocalRepoDir(entry parityLockEntry) (string, bool) {
	root := strings.TrimSpace(os.Getenv(parityRepoRootEnv))
	if root == "" {
		return "", false
	}

	var candidates []string
	add := func(path string) {
		if path == "" {
			return
		}
		for _, existing := range candidates {
			if existing == path {
				return
			}
		}
		candidates = append(candidates, path)
	}

	add(filepath.Join(root, entry.Name))

	repo := strings.TrimSuffix(strings.TrimSpace(entry.RepoURL), "/")
	repo = strings.TrimSuffix(repo, ".git")
	if idx := strings.LastIndex(repo, "/"); idx >= 0 && idx+1 < len(repo) {
		base := repo[idx+1:]
		add(filepath.Join(root, parityRepoBaseDir(base)))
	}

	switch entry.Name {
	case "gitcommit":
		add(filepath.Join(root, "gitcommit_gbprod"))
	case "tsx", "typescript":
		add(filepath.Join(root, "typescript"))
	case "xml", "dtd":
		add(filepath.Join(root, "xml"))
	case "markdown", "markdown_inline":
		add(filepath.Join(root, "markdown"))
	case "php":
		add(filepath.Join(root, "php"))
	case "ocaml":
		add(filepath.Join(root, "ocaml"))
	case "csv":
		add(filepath.Join(root, "csv"))
	}

	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate, true
		}
	}
	return "", false
}

func parityRepoBaseDir(base string) string {
	base = strings.TrimSpace(base)
	base = strings.TrimSuffix(base, ".git")
	base = strings.TrimPrefix(base, "tree-sitter-")
	base = strings.TrimPrefix(base, "tree_sitter_")
	return paritySafeName(base)
}

func parityLanguageSymbols(entry parityLockEntry) []string {
	var out []string
	seen := make(map[string]bool)
	add := func(sym string) {
		if sym == "" || seen[sym] {
			return
		}
		seen[sym] = true
		out = append(out, sym)
	}

	add("tree_sitter_" + paritySafeName(entry.Name))
	add("tree_sitter_" + strings.ToUpper(strings.TrimSpace(entry.Name)))

	repo := strings.TrimSuffix(strings.TrimSpace(entry.RepoURL), "/")
	repo = strings.TrimSuffix(repo, ".git")
	if idx := strings.LastIndex(repo, "/"); idx >= 0 && idx+1 < len(repo) {
		base := repo[idx+1:]
		add("tree_sitter_" + paritySafeName(base))
		if strings.HasPrefix(base, "tree-sitter-") {
			add("tree_sitter_" + paritySafeName(strings.TrimPrefix(base, "tree-sitter-")))
		}
		if strings.HasPrefix(base, "tree_sitter_") {
			add("tree_sitter_" + paritySafeName(strings.TrimPrefix(base, "tree_sitter_")))
		}
	}

	return out
}

func loadParityLock(path string) (map[string]parityLockEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open lock file %s: %w", path, err)
	}
	defer f.Close()

	entries := make(map[string]parityLockEntry)
	scanner := bufio.NewScanner(f)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return nil, fmt.Errorf("%s:%d: invalid lock line %q", path, lineNum, line)
		}

		entry := parityLockEntry{
			Name:    fields[0],
			RepoURL: fields[1],
			Subdir:  "src",
		}
		next := 2
		if len(fields) > next && looksLikeCommitHash(fields[next]) {
			entry.Commit = fields[next]
			next++
		}
		if len(fields) > next {
			entry.Subdir = fields[next]
		}
		entries[entry.Name] = entry
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan lock file %s: %w", path, err)
	}
	return entries, nil
}

func parityRepoCacheDir() string {
	return strings.TrimSpace(os.Getenv("GTS_PARITY_REPO_CACHE"))
}

func findCachedParityRepo(cacheDir, name, commitShort string) (string, error) {
	candidates := []string{
		filepath.Join(cacheDir, name+"-"+commitShort),
		filepath.Join(cacheDir, paritySafeName(name)+"-"+commitShort),
		filepath.Join(cacheDir, paritySafeName(name+"-"+commitShort)),
	}
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("checked %s", strings.Join(candidates, ", "))
}

func clonePinnedRepoFromLocalCache(cacheRepoDir, commit, dest string) error {
	if err := verifyPinnedRepo(cacheRepoDir, commit); err != nil {
		return fmt.Errorf("cached parity repository %s rejected: %w", cacheRepoDir, err)
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	// The verified host cache can be copied directly. Both the bind-mounted
	// source and copied destination are verified with a repository-scoped
	// safe.directory setting before compilation.
	return runCommand("", "cp", "-a", cacheRepoDir+string(filepath.Separator)+".", dest)
}

func verifyPinnedRepo(repoDir, commit string) error {
	commit = strings.TrimSpace(commit)
	if commit == "" {
		return fmt.Errorf("pinned commit is empty")
	}

	head, err := parityGitOutput(repoDir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return fmt.Errorf("read HEAD: %w", err)
	}
	want, err := parityGitOutput(repoDir, "rev-parse", "--verify", commit+"^{commit}")
	if err != nil {
		return fmt.Errorf("resolve pinned commit %s: %w", commit, err)
	}
	head = strings.TrimSpace(head)
	want = strings.TrimSpace(want)
	if head != want {
		return fmt.Errorf("HEAD mismatch: got %s, want pinned commit %s", head, want)
	}

	// Ignored untracked files are invisible to `git status` but can still
	// enter the build: compileParserShared selects scanner files by
	// filesystem existence. Reject them on the immutable pinned checkout
	// before any staging, patching, generation or compilation; approved
	// generated files in a later private stage are not checked here.
	ignored, err := parityGitStdout(repoDir, "ls-files", "--others", "--ignored", "--exclude-standard", "-z")
	if err != nil {
		return fmt.Errorf("inspect ignored files: %w", err)
	}
	if ignored != "" {
		paths := make([]string, 0, 8)
		for _, rel := range strings.Split(ignored, "\x00") {
			if rel != "" {
				paths = append(paths, rel)
			}
		}
		if len(paths) > 0 {
			return fmt.Errorf("working tree contains %d ignored file(s) that must match the pinned commit (first ignored path %s): ignored untracked files can enter the pinned C build; remove them or use an exact pinned checkout", len(paths), paths[0])
		}
	}

	status, err := parityGitOutput(repoDir, "status", "--porcelain=v1", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return fmt.Errorf("inspect working tree: %w", err)
	}
	if status = strings.TrimSpace(status); status != "" {
		// Some upstream grammar commits contain blobs whose line endings conflict
		// with their own .gitattributes. Git reports those fresh checkouts as
		// modified even though the worktree bytes still exactly match HEAD. Keep
		// the fail-closed provenance gate, but distinguish that filter artifact
		// from a real source mutation by comparing the reported paths without
		// applying Git's clean filters.
		if err := verifyPinnedRepoStatusBytes(repoDir); err != nil {
			return fmt.Errorf("working tree is not clean (tracked and untracked files must match the pinned commit):\n%s\nexact-byte verification: %w", status, err)
		}
	}
	return nil
}

func verifyPinnedRepoStatusBytes(repoDir string) error {
	untracked, err := parityGitStdout(repoDir, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return fmt.Errorf("inspect untracked files: %w", err)
	}
	if untracked != "" {
		return fmt.Errorf("untracked path %q", strings.Split(untracked, "\x00")[0])
	}

	changed, err := parityGitStdout(repoDir, "diff", "--name-only", "-z", "HEAD", "--")
	if err != nil {
		return fmt.Errorf("list changed paths: %w", err)
	}
	for _, rel := range strings.Split(changed, "\x00") {
		if rel == "" {
			continue
		}
		entry, err := parityGitStdout(repoDir, "ls-tree", "-z", "HEAD", "--", rel)
		if err != nil {
			return fmt.Errorf("read pinned tree entry %q: %w", rel, err)
		}
		entry = strings.TrimSuffix(entry, "\x00")
		fields := strings.Fields(strings.SplitN(entry, "\t", 2)[0])
		if len(fields) != 3 || fields[1] != "blob" {
			return fmt.Errorf("path %q is not a pinned blob", rel)
		}

		info, err := os.Lstat(filepath.Join(repoDir, filepath.FromSlash(rel)))
		if err != nil {
			return fmt.Errorf("stat %q: %w", rel, err)
		}
		if !pinnedRepoModeMatches(fields[0], info.Mode()) {
			return fmt.Errorf("path %q mode differs from pinned mode %s", rel, fields[0])
		}
		got, err := parityGitStdout(repoDir, "hash-object", "--no-filters", "--", rel)
		if err != nil {
			return fmt.Errorf("hash raw bytes for %q: %w", rel, err)
		}
		if strings.TrimSpace(got) != fields[2] {
			return fmt.Errorf("path %q bytes differ from pinned blob", rel)
		}
	}
	return nil
}

func pinnedRepoModeMatches(want string, got os.FileMode) bool {
	switch want {
	case "100644":
		return got.IsRegular() && got.Perm()&0o111 == 0
	case "100755":
		return got.IsRegular() && got.Perm()&0o111 != 0
	case "120000":
		return got&os.ModeSymlink != 0
	default:
		return false
	}
}

func parityGitStdout(repoDir string, args ...string) (string, error) {
	gitArgs := append([]string{"-c", "safe.directory=" + repoDir, "-C", repoDir}, args...)
	cmd := exec.Command("git", gitArgs...)
	cmd.Env = append(
		os.Environ(),
		"GIT_HTTP_VERSION=HTTP/1.1",
		"GIT_TERMINAL_PROMPT=0",
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err == nil {
		return string(out), nil
	}
	msg := strings.TrimSpace(stderr.String())
	if msg == "" {
		msg = err.Error()
	}
	return "", fmt.Errorf("git %s: %s", strings.Join(gitArgs, " "), msg)
}

func parityGitOutput(repoDir string, args ...string) (string, error) {
	// A cache mounted into a root-owned Docker container can legitimately have a
	// different owner. Scope safe.directory to the exact repository being
	// verified instead of mutating global Git configuration or weakening the
	// check for arbitrary paths.
	gitArgs := append([]string{"-c", "safe.directory=" + repoDir, "-C", repoDir}, args...)
	cmd := exec.Command("git", gitArgs...)
	cmd.Env = append(
		os.Environ(),
		"GIT_HTTP_VERSION=HTTP/1.1",
		"GIT_TERMINAL_PROMPT=0",
	)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return string(out), nil
	}
	msg := strings.TrimSpace(string(out))
	if msg == "" {
		msg = err.Error()
	}
	return "", fmt.Errorf("git %s: %s", strings.Join(gitArgs, " "), msg)
}

// parityCloneRetryPause is the wait before the one extra clone attempt.
var parityCloneRetryPause = 2 * time.Second

// clonePinnedRepo clones repoURL into dest. A clone that fails part-way leaves
// a non-empty dest, which would make every later clone into it fail with
// "already exists and is not an empty directory", so dest is removed after each
// failed attempt. A failed clone is tried once more after a short pause.
func clonePinnedRepo(repoURL, commit, dest string) error {
	err := clonePinnedRepoOnce(repoURL, dest)
	if err != nil {
		time.Sleep(parityCloneRetryPause)
		err = clonePinnedRepoOnce(repoURL, dest)
	}
	if err != nil {
		return err
	}
	return clonePinnedCheckout(commit, dest)
}

func clonePinnedRepoOnce(repoURL, dest string) error {
	err := runCloneRetry(dest, 4, "clone", "--depth=1", repoURL, dest)
	if err != nil && retryableCommandError(err) {
		// Fall back to a full clone if shallow clone repeatedly fails with a
		// transient GitHub transport error.
		err = runCloneRetry(dest, 2, "clone", repoURL, dest)
	}
	return err
}

// runCloneRetry runs git with args like runCommandRetry and removes dest after
// every failed attempt.
func runCloneRetry(dest string, attempts int, args ...string) error {
	if attempts < 1 {
		attempts = 1
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		err := runCommand("", "git", args...)
		if err == nil {
			return nil
		}
		lastErr = err
		if rmErr := os.RemoveAll(dest); rmErr != nil {
			return fmt.Errorf("%w (and removing %s failed: %v)", err, dest, rmErr)
		}
		if !retryableCommandError(err) || i == attempts-1 {
			break
		}
		delay := time.Duration(i+1) * time.Second
		if delay > 5*time.Second {
			delay = 5 * time.Second
		}
		time.Sleep(delay)
	}
	return lastErr
}

func clonePinnedCheckout(commit, dest string) error {
	if commit == "" {
		return nil
	}
	if err := runCommand("", "git", "-C", dest, "checkout", "--detach", commit); err == nil {
		return nil
	}
	if err := runCommandRetry("", 4, "git", "-C", dest, "fetch", "--depth=1", "origin", commit); err != nil {
		return err
	}
	return runCommandRetry("", 2, "git", "-C", dest, "checkout", "--detach", "FETCH_HEAD")
}

// parityGrammarCCompileArgs returns the arguments for compiling one C source of a grammar oracle.
// The first seven match COracleGrammarCFlags (a test checks this). -fsigned-char makes the oracle
// the pinned C source compiled with signed char on every architecture (char is unsigned by default
// on linux/arm64, so a scanner that compares or widens char values could answer differently there).
// -fno-strict-aliasing is part of
// them because tree-sitter's array.h casts a scanner's own array structs to its Array type; a
// compiler that assumes strict aliasing may then keep a stale "contents" pointer across the
// growing realloc and write an element into the freed block (tree-sitter-haskell scanner.c:651).
// Upstream's own builds do not pass the flag, so an oracle must not depend on the compiler's
// choice there.
func parityGrammarCCompileArgs(sourceName, obj string) []string {
	return []string{"-std=c11", "-fPIC", "-O2", "-fno-strict-aliasing", "-fsigned-char", "-I", ".", "-c", sourceName, "-o", obj}
}

// parityGrammarCXXCompileArgs is the same for a C++ scanner.
func parityGrammarCXXCompileArgs(sourceName, obj string) []string {
	return []string{"-std=c++17", "-fPIC", "-O2", "-fno-strict-aliasing", "-fsigned-char", "-I", ".", "-c", sourceName, "-o", obj}
}

func compileParserShared(entry parityLockEntry, repoDir, outSO, objDir string, capture *paritySourceCapture) error {
	srcDir, parserPath, regenerated, err := resolveParserSourceWithCapture(entry, repoDir)
	if err != nil {
		return err
	}

	sources := []string{parserPath}
	for _, scannerName := range []string{"scanner.c", "scanner.cc", "scanner.cpp", "scanner.cxx"} {
		scannerPath := filepath.Join(srcDir, scannerName)
		if _, err := os.Stat(scannerPath); err == nil {
			sources = append(sources, scannerPath)
		}
	}
	if capture != nil {
		*capture = paritySourceCapture{srcDir: srcDir, parserPath: parserPath, sources: append([]string(nil), sources...), regenerated: regenerated}
	}

	var (
		objects []string
		hasCXX  bool
	)
	for _, source := range sources {
		ext := strings.ToLower(filepath.Ext(source))
		obj := filepath.Join(objDir, paritySafeName(filepath.Base(source))+".o")
		// Use a relative source name so __FILE__ does not contain a temp path.
		sourceName := filepath.Base(source)
		switch ext {
		case ".cc", ".cpp", ".cxx":
			hasCXX = true
			if err := runCommand(srcDir, "c++", parityGrammarCXXCompileArgs(sourceName, obj)...); err != nil {
				return err
			}
		default:
			if err := runCommand(srcDir, "cc", parityGrammarCCompileArgs(sourceName, obj)...); err != nil {
				return err
			}
		}
		objects = append(objects, obj)
	}

	linker := "cc"
	if hasCXX {
		linker = "c++"
	}
	args := []string{"-shared", "-fPIC", "-o", outSO}
	args = append(args, objects...)
	return runCommand("", linker, args...)
}

func resolveParserSource(entry parityLockEntry, repoDir string) (string, string, error) {
	srcDir, parserPath, _, err := resolveParserSourceWithCapture(entry, repoDir)
	return srcDir, parserPath, err
}

func resolveParserSourceWithCapture(entry parityLockEntry, repoDir string) (string, string, bool, error) {
	srcDir := filepath.Join(repoDir, entry.Subdir)
	parserPath := filepath.Join(srcDir, "parser.c")
	regenerated := false

	if version, ok := parityPinnedGenerators[entry.Name]; ok {
		// Grammars owned via internal/tablebuild (or lacking a committed
		// parser.c) build their C oracle from the pinned src/grammar.json using
		// the matching unmodified tree-sitter generator release. No fallback to
		// the generator on PATH: a parser.c from another version would be a
		// different oracle.
		regenerated = true
		if err := generateParserWithPinnedCLI(repoDir, srcDir, version); err != nil {
			return "", "", regenerated, err
		}
	} else if _, err := os.Stat(parserPath); err != nil {
		// Some repos don't commit parser.c. Try regenerating first, then fall
		// back to a repo-wide search.
		regenerated = true
		_ = regenerateParserSource(repoDir, srcDir)
		if _, err := os.Stat(parserPath); err != nil {
			found, findErr := findParserC(repoDir)
			if findErr != nil {
				return "", "", regenerated, fmt.Errorf("parser.c not found in %s", repoDir)
			}
			parserPath = found
			srcDir = filepath.Dir(found)
		}
	}

	if version, ok := readParserLanguageVersion(parserPath); ok &&
		(version < parityMinLanguageVersion || version > parityMaxLanguageVersion) {
		regenerated = true
		if err := regenerateParserSource(repoDir, srcDir); err != nil {
			return "", "", regenerated, fmt.Errorf(
				"parser.c ABI %d incompatible (need %d..%d) and regeneration failed: %w",
				version, parityMinLanguageVersion, parityMaxLanguageVersion, err,
			)
		}
		if _, err := os.Stat(parserPath); err != nil {
			found, findErr := findParserC(repoDir)
			if findErr != nil {
				return "", "", regenerated, fmt.Errorf("parser.c not found after regeneration in %s", repoDir)
			}
			parserPath = found
			srcDir = filepath.Dir(found)
		}
		if regeneratedVersion, ok := readParserLanguageVersion(parserPath); ok &&
			(regeneratedVersion < parityMinLanguageVersion || regeneratedVersion > parityMaxLanguageVersion) {
			return "", "", regenerated, fmt.Errorf(
				"parser.c ABI %d still incompatible after regeneration (need %d..%d)",
				regeneratedVersion, parityMinLanguageVersion, parityMaxLanguageVersion,
			)
		}
	}

	return srcDir, parserPath, regenerated, nil
}

// parityPinnedGenerators names the grammars whose C oracle is written from the
// pinned src/grammar.json by one release of the unmodified tree-sitter
// generator: either because the pinned commit holds no parser.c (swift) or
// because the grammar is grammargen-owned via internal/tablebuild (v0.27.1,
// ABI 15) and its upstream commit holds an older ABI-14 parser.c (http,
// hurl, liquid). The release is built into the parity image under
// /opt/tree-sitter-cli/<version> (cgo_harness/docker/Dockerfile).
var parityPinnedGenerators = map[string]string{
	"http":   "0.27.1",
	"hurl":   "0.27.1",
	"liquid": "0.27.1",
	"swift":  "0.27.2",
}

// pinnedGeneratorVersionMatches reports whether generator --version
// output names exactly version as its second field, so "tree-sitter
// 0.27.10" does not satisfy a request for 0.27.1. A trailing build
// description after the version is allowed.
func pinnedGeneratorVersionMatches(out []byte, version string) bool {
	fields := strings.Fields(string(out))
	return len(fields) >= 2 && fields[0] == "tree-sitter" && fields[1] == version
}

// generateParserWithPinnedCLI writes parser.c and tree_sitter/parser.h into
// srcDir from srcDir/grammar.json with the generator release `version`, at
// the newest ABI the harness reads.
func generateParserWithPinnedCLI(repoDir, srcDir, version string) error {
	root := os.Getenv("PARITY_TREE_SITTER_ROOT")
	if root == "" {
		root = "/opt/tree-sitter-cli"
	}
	bin := filepath.Join(root, version, "bin", "tree-sitter")
	if _, err := os.Stat(bin); err != nil {
		return fmt.Errorf("tree-sitter %s is not installed at %s (rebuild the parity image): %w", version, bin, err)
	}
	grammarRoot, err := findGrammarRoot(repoDir, srcDir)
	if err != nil {
		grammarRoot = filepath.Dir(srcDir)
	}
	if out, err := exec.Command(bin, "--version").CombinedOutput(); err != nil || !pinnedGeneratorVersionMatches(out, version) {
		return fmt.Errorf("%s --version = %q (%v), want tree-sitter %s", bin, strings.TrimSpace(string(out)), err, version)
	}
	return runCommand(grammarRoot, bin, "generate", "--abi", strconv.Itoa(parityGenerateABI), "-o", srcDir, filepath.Join(srcDir, "grammar.json"))
}

func regenerateParserSource(repoDir, hintDir string) error {
	grammarRoot, err := findGrammarRoot(repoDir, hintDir)
	if err != nil {
		return err
	}

	abis := make([]int, 0, parityMaxLanguageVersion-parityMinLanguageVersion+1)
	for abi := parityGenerateABI; abi >= parityMinLanguageVersion; abi-- {
		abis = append(abis, abi)
	}

	tryGenerate := func(cmd string, args ...string) error {
		var lastErr error
		for _, abi := range abis {
			abiArgs := append(args, "--abi", strconv.Itoa(abi))
			if err := runCommand(grammarRoot, cmd, abiArgs...); err == nil {
				return nil
			} else {
				lastErr = err
			}
		}
		if lastErr == nil {
			return fmt.Errorf("all ABI attempts failed")
		}
		return fmt.Errorf("all ABI attempts failed; last error: %w", lastErr)
	}

	if _, err := exec.LookPath("tree-sitter"); err == nil {
		if err := tryGenerate("tree-sitter", "generate"); err == nil {
			return nil
		}
	}
	return tryGenerate("npx", "--yes", "tree-sitter-cli", "generate")
}

func findGrammarRoot(repoDir, hintDir string) (string, error) {
	repoDir = filepath.Clean(repoDir)
	dir := filepath.Clean(hintDir)
	if dir == "." || dir == "" || !strings.HasPrefix(dir, repoDir) {
		dir = repoDir
	}

	for {
		if hasGrammarDefinition(dir) {
			return dir, nil
		}
		if dir == repoDir {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	if hasGrammarDefinition(repoDir) {
		return repoDir, nil
	}
	return "", fmt.Errorf("grammar root not found under %s", repoDir)
}

func hasGrammarDefinition(dir string) bool {
	candidates := []string{"grammar.js", "grammar.ts"}
	for _, name := range candidates {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

func readParserLanguageVersion(parserPath string) (int, bool) {
	source, err := os.ReadFile(parserPath)
	if err != nil {
		return 0, false
	}
	match := languageVersionPattern.FindSubmatch(source)
	if len(match) != 2 {
		return 0, false
	}
	version, err := strconv.Atoi(string(match[1]))
	if err != nil {
		return 0, false
	}
	return version, true
}

func loadParitySharedLanguageAny(soPath string, symbols []string) (*parityCRef, error) {
	var loadErrs []string
	for _, symbol := range symbols {
		ref, err := loadParitySharedLanguage(soPath, symbol)
		if err == nil {
			return ref, nil
		}
		loadErrs = append(loadErrs, fmt.Sprintf("%s: %v", symbol, err))
	}
	return nil, fmt.Errorf("load language symbol failed: %s", strings.Join(loadErrs, "; "))
}

func loadParitySharedLanguage(soPath, symbol string) (*parityCRef, error) {
	cPath := C.CString(soPath)
	defer C.free(unsafe.Pointer(cPath))

	handle := C.tsParityOpen(cPath)
	if handle == nil {
		return nil, fmt.Errorf("dlopen %s: %s", soPath, parityDLError())
	}

	cSym := C.CString(symbol)
	defer C.free(unsafe.Pointer(cSym))

	sym := C.tsParitySymbol(handle, cSym)
	if sym == nil {
		C.tsParityClose(handle)
		return nil, fmt.Errorf("dlsym %s: %s", symbol, parityDLError())
	}

	langPtr := C.tsParityCall(sym)
	if langPtr == nil {
		C.tsParityClose(handle)
		return nil, fmt.Errorf("%s returned nil TSLanguage", symbol)
	}

	lang := sitter.NewLanguage(unsafe.Pointer(langPtr))
	if lang == nil {
		C.tsParityClose(handle)
		return nil, fmt.Errorf("NewLanguage(%s) returned nil", symbol)
	}

	return &parityCRef{
		lang:   lang,
		raw:    unsafe.Pointer(langPtr),
		handle: handle,
		soPath: soPath,
		symbol: symbol,
	}, nil
}

// cOracleGrammarLibrary returns the shared object that holds a C oracle grammar
// and the function in it that returns the TSLanguage, for a program that loads
// the same grammar outside this process.
func cOracleGrammarLibrary(name string) (path, symbol string, err error) {
	if _, err := COracleLanguage(name); err != nil {
		return "", "", err
	}
	parityCRefState.mu.Lock()
	defer parityCRefState.mu.Unlock()
	ref := parityCRefState.refs[name]
	if ref == nil {
		return "", "", fmt.Errorf("C oracle %q has no loaded reference", name)
	}
	return ref.soPath, ref.symbol, nil
}

// cOracleRawLanguage returns the TSLanguage pointer of a loaded C oracle
// grammar for direct runtime calls the binding does not expose.
func cOracleRawLanguage(name string) (unsafe.Pointer, error) {
	if _, err := COracleLanguage(name); err != nil {
		return nil, err
	}
	parityCRefState.mu.Lock()
	ref := parityCRefState.refs[name]
	parityCRefState.mu.Unlock()
	if ref == nil || ref.raw == nil {
		return nil, fmt.Errorf("C oracle %q has no loaded reference", name)
	}
	return ref.raw, nil
}

func parityDLError() string {
	if err := C.tsParityError(); err != nil {
		return C.GoString(err)
	}
	return "unknown dynamic loader error"
}

func runCommand(dir, cmdName string, args ...string) error {
	cmd := exec.Command(cmdName, args...)
	cmd.Dir = dir
	if cmdName == "git" {
		cmd.Env = append(
			os.Environ(),
			"GIT_HTTP_VERSION=HTTP/1.1",
			"GIT_TERMINAL_PROMPT=0",
		)
	}
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	msg := strings.TrimSpace(string(out))
	if msg == "" {
		msg = err.Error()
	}
	return fmt.Errorf("%s %s: %s", cmdName, strings.Join(args, " "), msg)
}

func runCommandRetry(dir string, attempts int, cmdName string, args ...string) error {
	if attempts < 1 {
		attempts = 1
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		err := runCommand(dir, cmdName, args...)
		if err == nil {
			return nil
		}
		lastErr = err
		if !retryableCommandError(err) || i == attempts-1 {
			break
		}
		delay := time.Duration(i+1) * time.Second
		if delay > 5*time.Second {
			delay = 5 * time.Second
		}
		time.Sleep(delay)
	}
	return lastErr
}

func retryableCommandError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "The requested URL returned error: 500") ||
		strings.Contains(msg, "remote: Internal Server Error") ||
		strings.Contains(msg, "expected flush after ref listing") ||
		strings.Contains(msg, "expected 'packfile'") ||
		strings.Contains(msg, "Could not resolve host") ||
		strings.Contains(msg, "Temporary failure in name resolution") ||
		strings.Contains(msg, "Name or service not known") ||
		strings.Contains(msg, "TLS handshake timeout") ||
		strings.Contains(msg, "operation timed out") ||
		strings.Contains(msg, "Operation timed out") ||
		strings.Contains(msg, "Connection reset by peer") ||
		strings.Contains(msg, "connection reset by peer")
}

func cOracleCompilerIdentity() (string, string) {
	path, err := exec.LookPath("cc")
	if err != nil {
		return "cc", "unknown"
	}
	out, err := exec.Command(path, "--version").Output()
	if err != nil {
		return path, "unknown"
	}
	version := strings.TrimSpace(string(out))
	if idx := strings.IndexByte(version, '\n'); idx >= 0 {
		version = version[:idx]
	}
	if version == "" {
		version = "unknown"
	}
	return path, version
}

func fileSHA256(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func findParserC(repoDir string) (string, error) {
	var candidates []string
	err := filepath.WalkDir(repoDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			base := filepath.Base(path)
			if base == ".git" || base == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == "parser.c" {
			candidates = append(candidates, path)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if len(candidates) == 0 {
		return "", fmt.Errorf("parser.c not found")
	}
	for _, c := range candidates {
		if strings.Contains(c, string(filepath.Separator)+"src"+string(filepath.Separator)+"parser.c") {
			return c, nil
		}
	}
	return candidates[0], nil
}

func looksLikeCommitHash(s string) bool {
	if len(s) < 7 || len(s) > 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') {
			continue
		}
		return false
	}
	return true
}

func paritySafeName(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return "lang"
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteRune(r)
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "lang"
	}
	return out
}
