//go:build cgo && treesitter_c_parity

package cgoharness

// Coverage side of the scanner differential test: build the pinned scanner
// source with gcc --coverage into a shared object, run the same calls through
// it, and read line and branch counts with gcov -b. Also reads the scanner's
// own string and character literals for the input generator.

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
	"unsafe"

	"github.com/odvcencio/gotreesitter/cgo_harness/internal/scandiff"
)

type sdCover struct {
	t    *testing.T
	lang string
	out  string
	// scannerHash is the SHA-256 of the effective scanner source compiled
	// for coverage (after ordinary parity preparation).
	scannerHash string
	srcDir      string
	repoRoot    string
	scanner     string
	objDir      string
	so          string
	symName     string
	literals    [][]byte
	best        int
	files       map[string]*sdGcovFile // last measurement
}

type sdGcovFile struct {
	lines    map[int]bool // line -> executed
	branches map[string]bool
}

// sdRepoOf finds the pinned checkout of a grammar in the parity repo cache.
func sdRepoOf(lang string) (repoDir string, entry parityLockEntry, ok bool) {
	parityCRefState.mu.Lock()
	entry, found := parityCRefState.lock[lang]
	parityCRefState.mu.Unlock()
	if !found {
		return "", entry, false
	}
	short := entry.Commit
	if len(short) > 12 {
		short = short[:12]
	}
	root := parityRepoCacheDir()
	for _, base := range []string{root, filepath.Join(root, "repos")} {
		if base == "" {
			continue
		}
		if dir, err := findCachedParityRepo(base, lang, short); err == nil {
			return dir, entry, true
		}
	}
	// The ordinary parity loader also accepts a local parity root checkout
	// (GTS_PARITY_REPO_ROOT); coverage must find the same checkout rather
	// than requiring a separate repo-cache layout.
	if dir, ok := parityLocalRepoDir(entry); ok {
		return dir, entry, true
	}
	return "", entry, false
}

// sdScannerPath finds the pinned scanner source of a grammar.
func sdScannerPath(lang string) (string, bool) {
	dir, entry, ok := sdRepoOf(lang)
	if !ok {
		return "", false
	}
	return sdPickScanner(filepath.Join(dir, entry.Subdir))
}

func sdPickScanner(dir string) (string, bool) {
	for _, n := range []string{"scanner.c", "scanner.cc", "scanner.cpp", "scanner.cxx"} {
		p := filepath.Join(dir, n)
		if _, err := os.Stat(p); err == nil {
			return p, true
		}
	}
	return "", false
}

// sdCoverObjDir creates the coverage build directory for lang. The directory
// belongs to t: it stays available for the whole test (coverage drivers loaded
// from it close by deferred calls) and is removed when t completes.
func sdCoverObjDir(t *testing.T, lang string) (string, error) {
	dir, err := os.MkdirTemp("", "sdcov-"+lang+"-")
	if err != nil {
		return "", err
	}
	if abs, absErr := filepath.Abs(dir); absErr == nil {
		dir = abs
	}
	// Registered immediately after creation, before any staging or compile
	// step that can fail: those error paths return without a cover, and the
	// directory (with the staged grammar tree under it) must not outlive t.
	// Cleanups run after the test body's deferred driver Close calls.
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir, nil
}

// sdCoverMkdir allocates newSdCover's coverage build directory. It is a
// seam so tests can record the directory newSdCover allocated and check
// that it is removed when the owning test ends.
var sdCoverMkdir = sdCoverObjDir

func newSdCover(t *testing.T, lang, out string) (*sdCover, error) {
	repo, entry, ok := sdRepoOf(lang)
	if !ok {
		return nil, fmt.Errorf("no pinned checkout for %s (set GTS_PARITY_REPO_CACHE)", lang)
	}
	// The coverage object is built from a different compile of the scanner source: check that the source is
	// the pinned commit and unmodified before it replaces the pinned object.
	if err := verifyPinnedRepo(repo, entry.Commit); err != nil {
		return nil, fmt.Errorf("the checkout of %s is not the pinned commit: %w", lang, err)
	}
	var err error
	c := &sdCover{t: t, lang: lang, out: out, repoRoot: repo}
	c.objDir, err = sdCoverMkdir(t, lang)
	if err != nil {
		return nil, err
	}
	// Compile the same effective scanner source the ordinary parity loader
	// uses: private staging plus repository-approved patches (and any
	// regeneration they imply), never the raw pinned checkout directly
	// when preparation would change it. Coverage keeps the staged tree
	// under objDir so gcov source attribution follows the compiled source.
	effectiveDir, err := prepareParityGrammarSource(entry, repo, filepath.Join(c.objDir, "stage"))
	if err != nil {
		return nil, fmt.Errorf("prepare %s scanner source for coverage: %w", lang, err)
	}
	if abs, absErr := filepath.Abs(effectiveDir); absErr == nil {
		effectiveDir = abs
	}
	c.repoRoot = effectiveDir
	// Run the ordinary loader's source-resolution step too
	// (resolveParserSourceWithCapture, as compileParserShared does): it
	// regenerates pinned-generator parsers (writing tree_sitter/parser.h),
	// regenerates incompatible parsers, and can move srcDir to a fallback
	// parser.c directory. Preparation has already staged a writable copy
	// for every case that can write here (pinned generators, missing or
	// incompatible parser.c), so resolution writes only inside the stage.
	// Pick the scanner from the resolved srcDir, as the ordinary build does.
	srcDir, _, _, err := resolveParserSourceWithCapture(entry, effectiveDir)
	if err != nil {
		return nil, fmt.Errorf("resolve %s parser source for coverage: %w", lang, err)
	}
	if abs, absErr := filepath.Abs(srcDir); absErr == nil {
		srcDir = abs
	}
	p, ok := sdPickScanner(srcDir)
	if !ok {
		return nil, fmt.Errorf("no scanner source in prepared %s source %s", lang, srcDir)
	}
	if abs, absErr := filepath.Abs(p); absErr == nil {
		p = abs
	}
	c.scannerHash, err = fileSHA256(p)
	if err != nil {
		return nil, err
	}
	src, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	m := regexp.MustCompile(`tree_sitter_(\w+?)_external_scanner_create`).FindSubmatch(src)
	if m == nil {
		return nil, fmt.Errorf("%s: no tree_sitter_*_external_scanner_create in the source", p)
	}
	c.srcDir, c.scanner, c.symName, c.literals = filepath.Dir(p), p, string(m[1]), sdLiterals(p)
	// Same semantic compile flags as the ordinary scanner build
	// (parityGrammar{,CXX}CompileArgs: language standard, -fsigned-char,
	// -fno-strict-aliasing, include path), with only coverage
	// instrumentation, -O0 and debug info changed. The source is named by
	// its absolute prepared path (and -I points at its directory, the
	// directory ordinary builds reach with Dir=srcDir and -I .) so gcov
	// attributes counters to the prepared source file below.
	cc, link := "cc", "cc"
	obj := filepath.Join(c.objDir, "scanner.o")
	var compileArgs []string
	if filepath.Ext(p) == ".c" {
		compileArgs = parityGrammarCCompileArgs(p, obj)
	} else {
		cc, link = "c++", "c++"
		compileArgs = parityGrammarCXXCompileArgs(p, obj)
	}
	for i, a := range compileArgs {
		if a == "-I" && i+1 < len(compileArgs) && compileArgs[i+1] == "." {
			compileArgs[i+1] = c.srcDir
		}
	}
	for i, a := range compileArgs {
		if a == "-O2" {
			compileArgs[i] = "-O0"
		}
	}
	for i, a := range compileArgs {
		if a == "-O0" {
			compileArgs = append(compileArgs[:i+1], append([]string{"-g", "--coverage"}, compileArgs[i+1:]...)...)
			break
		}
	}
	run := func(name string, args ...string) error {
		cmd := exec.Command(name, args...)
		cmd.Dir = c.objDir
		if o, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%s %v: %v\n%s", name, args, err, o)
		}
		return nil
	}
	if err := run(cc, compileArgs...); err != nil {
		return nil, err
	}
	// libgcov's dump and reset are hidden in the shared object: export one hook that calls both.
	hook := filepath.Join(c.objDir, "hook.c")
	if err := os.WriteFile(hook, []byte("void __gcov_dump(void); void __gcov_reset(void);\nvoid sd_gcov_hook(void) { __gcov_dump(); __gcov_reset(); }\n"), 0o644); err != nil {
		return nil, err
	}
	hobj := filepath.Join(c.objDir, "hook.o")
	if err := run("cc", "-fPIC", "-O0", "-c", hook, "-o", hobj); err != nil {
		return nil, err
	}
	c.so = filepath.Join(c.objDir, "scan.so")
	if err := run(link, "--coverage", "-shared", "-o", c.so, obj, hobj); err != nil {
		return nil, err
	}
	return c, nil
}

// TestScandiffCoverObjDirCleaned: the private coverage directory, with the
// staged checkout and coverage objects under it, is removed when the owning
// test ends, including the error paths of newSdCover that return after the
// directory is created.
func TestScandiffCoverObjDirCleaned(t *testing.T) {
	var dir string
	// Safety net for this test itself, registered on the parent so a failure
	// here does not leave the directory behind either; the assertion below
	// runs before it.
	defer func() {
		if dir != "" {
			os.RemoveAll(dir)
		}
	}()
	t.Run("alloc", func(t *testing.T) {
		d, err := sdCoverObjDir(t, "yaml")
		if err != nil {
			t.Fatal(err)
		}
		dir = d
		stage := filepath.Join(dir, "stage")
		if err := os.MkdirAll(stage, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stage, "scanner.c"), []byte("int x;"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(stage, "scanner.c")); err != nil {
			t.Fatalf("staged file must exist while the test runs: %v", err)
		}
	})
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("coverage objDir %s still exists after the owning test completed (stat err=%v), want it removed", dir, err)
	}
}

// TestScandiffCoverObjDirCleanedViaNewSdCover: newSdCover's own objDir (the
// directory holding the staged checkout), not just sdCoverObjDir in
// isolation, is removed when the owning test ends. The seam records the
// directory newSdCover allocates; reverting newSdCover to a bare
// os.MkdirTemp leaves it behind (and records nothing) and fails here.
func TestScandiffCoverObjDirCleanedViaNewSdCover(t *testing.T) {
	if _, _, ok := sdRepoOf("yaml"); !ok {
		// sdRepoOf reads the parity lock COracleLanguage loads; trigger that
		// load only when a seeded yaml checkout is actually present, so an
		// unseeded run skips without attempting a clone.
		seeded := false
		for _, root := range []string{os.Getenv("GTS_PARITY_REPO_ROOT"), "/tmp/grammar_parity"} {
			if root != "" {
				if _, err := os.Stat(filepath.Join(root, "yaml")); err == nil {
					seeded = true
				}
			}
		}
		if !seeded {
			t.Skip("no pinned yaml checkout exists")
		}
		if _, err := COracleLanguage("yaml"); err != nil {
			t.Skipf("yaml C oracle unavailable (seed the pinned repo): %v", err)
		}
		if _, _, ok := sdRepoOf("yaml"); !ok {
			t.Skip("no pinned yaml checkout exists")
		}
	}
	var recorded string
	orig := sdCoverMkdir
	sdCoverMkdir = func(st *testing.T, lang string) (string, error) {
		dir, err := orig(st, lang)
		if err == nil {
			recorded = dir
		}
		return dir, err
	}
	defer func() { sdCoverMkdir = orig }()
	compared := false
	var coverObj string
	t.Run("newSdCover", func(t *testing.T) {
		cover, err := newSdCover(t, "yaml", "")
		if cover != nil && cover.objDir != "" {
			recorded = cover.objDir
		}
		if recorded == "" {
			t.Fatalf("newSdCover allocated no objDir (err=%v)", err)
		}
		if _, err := os.Stat(recorded); err != nil {
			t.Fatalf("objDir %s must exist while the owning subtest runs: %v", recorded, err)
		}
		coverObj = recorded
		compared = true
	})
	if !compared {
		t.Fatal("subtest compared nothing: newSdCover objDir cleanup was not checked")
	}
	if _, err := os.Stat(coverObj); !os.IsNotExist(err) {
		t.Fatalf("coverage objDir %s still exists after the owning subtest completed (stat err=%v), want it removed", coverObj, err)
	}
}

// TestScandiffCoverResolvesParserSource: coverage must run the ordinary
// loader's source-resolution step (resolveParserSourceWithCapture), not
// just prepareParityGrammarSource. Swift is a pinned-generator grammar
// with a scanner and no committed tree_sitter/parser.h (http and hurl,
// the other pinned-generator examples, have no scanner for newSdCover to
// build): on the preparation-only path the header is never generated and
// the coverage compile cannot find it.
func TestScandiffCoverResolvesParserSource(t *testing.T) {
	seededDir := func(lang string) bool {
		for _, root := range []string{os.Getenv("GTS_PARITY_REPO_ROOT"), "/tmp/grammar_parity"} {
			if root != "" {
				if _, err := os.Stat(filepath.Join(root, lang)); err == nil {
					return true
				}
			}
		}
		return false
	}
	if _, _, ok := sdRepoOf("swift"); !ok {
		// sdRepoOf reads the parity lock COracleLanguage loads; trigger that
		// load with any seeded grammar (yaml preferred, it is small).
		if !seededDir("swift") {
			t.Skip("no pinned swift checkout exists")
		}
		loaded := false
		for _, lang := range []string{"yaml", "swift"} {
			if seededDir(lang) {
				if _, err := COracleLanguage(lang); err == nil {
					loaded = true
					break
				}
			}
		}
		if !loaded {
			t.Skip("no seeded grammar oracle available to load the parity lock")
		}
		if _, _, ok := sdRepoOf("swift"); !ok {
			t.Skip("no pinned swift checkout exists")
		}
	}
	_, entry, _ := sdRepoOf("swift")
	cover, err := newSdCover(t, "swift", "")
	if err != nil {
		t.Fatalf("coverage build: %v", err)
	}
	// Checked before any ordinary-path call below, which would generate
	// the header itself and mask a missing resolution step in newSdCover.
	header := filepath.Join(cover.srcDir, "tree_sitter", "parser.h")
	if _, err := os.Stat(header); err != nil {
		t.Fatalf("parser.h %s was not generated by newSdCover: %v", header, err)
	}
	buildDir := t.TempDir()
	var capture paritySourceCapture
	if err := compileParserShared(entry, cover.repoRoot, filepath.Join(buildDir, "parser.so"), buildDir, &capture); err != nil {
		t.Fatalf("ordinary compileParserShared: %v", err)
	}
	ordScanner, ok := sdPickScanner(capture.srcDir)
	if !ok {
		t.Fatalf("no scanner in ordinary capture srcDir %s", capture.srcDir)
	}
	if cover.scanner != ordScanner {
		t.Fatalf("coverage scanner %s != ordinary capture scanner %s", cover.scanner, ordScanner)
	}
}

// A10-14: coverage must compile the same effective (patched) scanner source
// as the ordinary parity replay, not the raw upstream checkout scanner.
func TestScannerOracleEffectiveSourceIdentity(t *testing.T) {
	// Preparation failure control: a checkout whose scanner does not match
	// the patch context must fail preparation instead of silently
	// compiling an unpatched scanner.
	yamlEntry := parityLockEntry{Name: "yaml", RepoURL: "https://github.com/tree-sitter-grammars/tree-sitter-yaml", Commit: "a1c4812a73ec5e089de8e441fdea3a921e8d5079", Subdir: "src"}
	badDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(badDir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "src", "scanner.c"), []byte("int not_the_yaml_scanner;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareParityGrammarSource(yamlEntry, badDir, filepath.Join(t.TempDir(), "bad-stage")); err == nil {
		t.Fatal("preparation of mismatched scanner succeeded, want patch application failure")
	}

	cl, err := COracleLanguage("yaml")
	if err != nil {
		t.Skipf("yaml C oracle unavailable (seed the pinned repo): %v", err)
	}
	repo, entry, ok := sdRepoOf("yaml")
	if !ok {
		parityCRefState.mu.Lock()
		lockEntry := parityCRefState.lock["yaml"]
		parityCRefState.mu.Unlock()
		localDir, lok := parityLocalRepoDir(lockEntry)
		if !lok {
			t.Skip("no pinned yaml checkout in parity repo cache or local parity root")
		}
		short := lockEntry.Commit
		if len(short) > 12 {
			short = short[:12]
		}
		cacheDir := t.TempDir()
		if err := os.Symlink(localDir, filepath.Join(cacheDir, "yaml-"+short)); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GTS_PARITY_REPO_CACHE", cacheDir)
		repo, entry, ok = sdRepoOf("yaml")
		if !ok {
			t.Skip("pinned yaml checkout not found in arranged parity repo cache")
		}
	}
	cover, err := newSdCover(t, "yaml", "")
	if err != nil {
		t.Fatalf("coverage build: %v", err)
	}
	covBytes, err := os.ReadFile(cover.scanner)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(covBytes), "BR_DQT_STR_END] && (is_br || has_nwl)") {
		t.Fatalf("coverage scanner %s lacks the patched BR_DQT_STR_END condition the ordinary parity replay uses", cover.scanner)
	}
	origPath, ok := sdPickScanner(filepath.Join(repo, entry.Subdir))
	if !ok {
		t.Fatalf("no scanner in pinned yaml checkout %s", filepath.Join(repo, entry.Subdir))
	}
	origHash, err := fileSHA256(origPath)
	if err != nil {
		t.Fatal(err)
	}
	covHash, err := fileSHA256(cover.scanner)
	if err != nil {
		t.Fatal(err)
	}
	if origHash == covHash {
		t.Fatalf("coverage scanner hash equals the unpatched pinned scanner hash %s; coverage patch/staging did not run", covHash)
	}
	if cover.scannerHash != covHash {
		t.Fatalf("coverage recorded scanner hash %s, want effective source hash %s", cover.scannerHash, covHash)
	}

	// Ordinary parity preparation (the shared helper the loader uses) must
	// yield the same effective scanner source as coverage.
	ordDir, err := prepareParityGrammarSource(entry, repo, filepath.Join(t.TempDir(), "ordinary-stage"))
	if err != nil {
		t.Fatalf("ordinary preparation: %v", err)
	}
	ordScanner, ok := sdPickScanner(filepath.Join(ordDir, entry.Subdir))
	if !ok {
		t.Fatalf("no scanner in ordinarily prepared source %s", filepath.Join(ordDir, entry.Subdir))
	}
	ordHash, err := fileSHA256(ordScanner)
	if err != nil {
		t.Fatal(err)
	}
	if ordHash != covHash {
		t.Fatalf("effective scanner hash mismatch: ordinary %s (%s) != coverage %s (%s)", ordHash, ordScanner, covHash, cover.scanner)
	}

	// Coverage and replay calls must agree on the dedented closing quote
	// of the YAML witness, sequentially and at the closing-quote offset.
	coverDrv, err := scandiff.New(unsafe.Pointer(cl.Inner), cover.so, cover.symName)
	if err != nil {
		t.Fatalf("coverage driver: %v", err)
	}
	defer coverDrv.Close()
	replayDrv, err := scandiff.New(unsafe.Pointer(cl.Inner), "", "")
	if err != nil {
		t.Fatalf("replay driver: %v", err)
	}
	defer replayDrv.Close()
	src := []byte("root:\n  key: \"line1\n\"\n")
	closeQuote := strings.Index(string(src), "\n\"\n") + 1
	if closeQuote <= 0 || closeQuote >= len(src) {
		t.Fatalf("witness %q has no dedented closing quote", src)
	}
	pointOf := func(off int) (uint32, uint32) {
		var row, col uint32
		for i := 0; i < off && i < len(src); i++ {
			if src[i] == '\n' {
				row++
				col = 0
			} else {
				col++
			}
		}
		return row, col
	}
	sameRecord := func(a, b scandiff.Record) bool {
		return a.Crash == b.Crash && a.Found == b.Found && a.Symbol == b.Symbol &&
			a.Start == b.Start && a.End == b.End && a.StartRow == b.StartRow &&
			a.StartCol == b.StartCol && a.EndRow == b.EndRow && a.EndCol == b.EndCol &&
			bytes.Equal(a.State, b.State)
	}
	drive := func(d *scandiff.Driver) []scandiff.Record {
		d.SetSource(src)
		d.Reset()
		mask := make([]bool, d.ExternalCount())
		for i := range mask {
			mask[i] = true
		}
		var out []scandiff.Record
		var state []byte
		for off := 0; off < len(src) && len(out) < 64; {
			row, col := pointOf(off)
			rec := d.Call(off, row, col, mask, state)
			out = append(out, rec)
			if rec.Crash != 0 {
				break
			}
			if !rec.Found {
				off++
				state = nil
				continue
			}
			state = rec.State
			if int(rec.End) <= off {
				off++
			} else {
				off = int(rec.End)
			}
		}
		return out
	}
	covRecs, repRecs := drive(coverDrv), drive(replayDrv)
	if len(covRecs) != len(repRecs) {
		t.Fatalf("sequential scanner calls differ in length: coverage %d records %v, replay %d records %v", len(covRecs), covRecs, len(repRecs), repRecs)
	}
	for i := range covRecs {
		if !sameRecord(covRecs[i], repRecs[i]) {
			t.Fatalf("sequential scanner call %d differs: coverage %+v, replay %+v", i, covRecs[i], repRecs[i])
		}
	}
	// gcov attribution must still resolve to the prepared scanner source.
	if _, _, lines, ltot, err := cover.measure(coverDrv); err != nil {
		t.Fatalf("coverage measure on prepared scanner: %v", err)
	} else if ltot == 0 || lines == 0 {
		t.Fatalf("coverage measure on prepared scanner reported lines=%d total=%d, want executed lines attributed to %s", lines, ltot, cover.scanner)
	}
	for _, d := range []*scandiff.Driver{coverDrv, replayDrv} {
		d.SetSource(src)
		d.Reset()
	}
	mask := make([]bool, coverDrv.ExternalCount())
	for i := range mask {
		mask[i] = true
	}
	row, col := pointOf(closeQuote)
	covAtQuote := coverDrv.Call(closeQuote, row, col, mask, nil)
	repAtQuote := replayDrv.Call(closeQuote, row, col, mask, nil)
	if !sameRecord(covAtQuote, repAtQuote) {
		t.Fatalf("closing-quote call at byte %d differs: coverage %+v, replay %+v", closeQuote, covAtQuote, repAtQuote)
	}
}

// sdParseGcov reads one .gcov file made by `gcov -b -c`. A branch is taken when its integer count is above
// zero; a percentage (what gcov -b prints without -c) is refused, because "taken 0%" is not taken.
func sdParseGcov(text string) (*sdGcovFile, error) {
	f := &sdGcovFile{lines: map[int]bool{}, branches: map[string]bool{}}
	cur := 0
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, "branch") {
			fs := strings.Fields(l)
			if len(fs) < 3 {
				return nil, fmt.Errorf("bad branch line %q", l)
			}
			key := fmt.Sprintf("%d:%s", cur, fs[1])
			switch {
			case fs[2] == "never":
				f.branches[key] = false
			case fs[2] == "taken" && len(fs) >= 4:
				n, err := strconv.ParseUint(fs[3], 10, 64)
				if err != nil {
					return nil, fmt.Errorf("branch count %q is not an integer (was gcov run with -c?)", fs[3])
				}
				f.branches[key] = n > 0
			default:
				return nil, fmt.Errorf("bad branch line %q", l)
			}
			continue
		}
		if strings.HasPrefix(l, "call") || strings.HasPrefix(l, "function") || strings.HasPrefix(l, "unconditional") {
			continue
		}
		p := strings.SplitN(l, ":", 3)
		if len(p) < 3 {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(p[1]))
		if err != nil || n == 0 {
			continue
		}
		cur = n
		cnt := strings.TrimSpace(p[0])
		if cnt == "-" {
			continue
		}
		f.lines[n] = cnt != "#####" && cnt != "====="
	}
	return f, nil
}

// measure flushes the counters and reads gcov; it returns branches taken at least once, branches in
// total, lines executed and lines in total. Any failure, or a result without a single branch or line, is an error.
func (c *sdCover) measure(d *scandiff.Driver) (hit, tot, lines, ltot int, err error) {
	if rc := d.GcovFlush(); rc != 0 {
		return 0, 0, 0, 0, fmt.Errorf("gcov flush failed: %d", rc)
	}
	cmd := exec.Command("gcov", "-b", "-c", "-o", c.objDir, c.scanner)
	cmd.Dir = c.objDir
	o, err := cmd.CombinedOutput()
	if err != nil {
		return 0, 0, 0, 0, fmt.Errorf("gcov: %v %s", err, o)
	}
	c.files = map[string]*sdGcovFile{}
	for _, m := range regexp.MustCompile(`File '([^']+)'`).FindAllStringSubmatch(string(o), -1) {
		path := m[1]
		// the scanner and the project headers it includes (also above the source folder, as typescript's do)
		if !strings.HasPrefix(path, c.repoRoot) || strings.Contains(path, "/tree_sitter/") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(c.objDir, filepath.Base(path)+".gcov"))
		if err != nil {
			return 0, 0, 0, 0, fmt.Errorf("gcov output for %s: %v", path, err)
		}
		f, err := sdParseGcov(string(b))
		if err != nil {
			return 0, 0, 0, 0, fmt.Errorf("%s: %v", path, err)
		}
		c.files[path] = f
	}
	for _, f := range c.files {
		for _, v := range f.lines {
			ltot++
			if v {
				lines++
			}
		}
		for _, v := range f.branches {
			tot++
			if v {
				hit++
			}
		}
	}
	if ltot == 0 {
		return 0, 0, 0, 0, fmt.Errorf("gcov reported no executable line of %s", c.scanner)
	}
	return
}

func (c *sdCover) writeUncovered() error {
	if c.out == "" {
		return nil
	}
	var sb strings.Builder
	var names []string
	for n := range c.files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		f := c.files[n]
		fmt.Fprintf(&sb, "file %s\n", strings.TrimPrefix(n, c.repoRoot+"/"))
		var ls []int
		for l, v := range f.lines {
			if !v {
				ls = append(ls, l)
			}
		}
		sort.Ints(ls)
		fmt.Fprintf(&sb, "  lines never executed: %v\n", ls)
		set := map[int]bool{}
		for k, v := range f.branches {
			if !v {
				l, _ := strconv.Atoi(strings.SplitN(k, ":", 2)[0])
				set[l] = true
			}
		}
		var bs []int
		for l := range set {
			bs = append(bs, l)
		}
		sort.Ints(bs)
		fmt.Fprintf(&sb, "  lines with a branch never taken: %v\n", bs)
	}
	return os.WriteFile(filepath.Join(c.out, "cov-"+c.lang+"-uncovered.txt"), []byte(sb.String()), 0o644)
}

// sdLiterals reads the string and character constants of a C or C++ source.
func sdLiterals(path string) [][]byte {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out [][]byte
	add := func(b []byte) {
		if len(b) == 0 || len(b) > 40 || seen[string(b)] {
			return
		}
		seen[string(b)] = true
		out = append(out, b)
	}
	i := 0
	for i < len(src) {
		switch {
		case bytes.HasPrefix(src[i:], []byte("//")):
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case bytes.HasPrefix(src[i:], []byte("/*")):
			j := bytes.Index(src[i+2:], []byte("*/"))
			if j < 0 {
				i = len(src)
			} else {
				i += j + 4
			}
		case src[i] == '#' && bytes.HasPrefix(bytes.TrimLeft(src[i+1:], " \t"), []byte("include")):
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case src[i] == '"' || src[i] == '\'':
			q := src[i]
			i++
			var b []byte
			for i < len(src) && src[i] != q && src[i] != '\n' {
				if src[i] == '\\' && i+1 < len(src) {
					i++
					switch src[i] {
					case 'n':
						b = append(b, '\n')
					case 't':
						b = append(b, '\t')
					case 'r':
						b = append(b, '\r')
					case '0':
						b = append(b, 0)
					case 'x':
						j := i + 1
						for j < len(src) && j < i+3 && strings.IndexByte("0123456789abcdefABCDEF", src[j]) >= 0 {
							j++
						}
						if v, err := strconv.ParseUint(string(src[i+1:j]), 16, 8); err == nil {
							b = append(b, byte(v))
						}
						i = j - 1
					case 'u':
						if i+4 < len(src) {
							if v, err := strconv.ParseUint(string(src[i+1:i+5]), 16, 32); err == nil {
								b = utf8.AppendRune(b, rune(v))
							}
							i += 4
						}
					default:
						b = append(b, src[i])
					}
				} else {
					b = append(b, src[i])
				}
				i++
			}
			i++
			add(b)
		default:
			i++
		}
	}
	return out
}

// sdPlateauAllowed says whether branch counts may be used to stop a run: a file with no branch at all has
// no branch coverage, so there is nothing to reach a plateau on ("branch coverage unavailable").
func sdPlateauAllowed(branchTotal int) bool {
	if sdMut("zerobranch") {
		return true // the earlier behaviour: 0/0 counted as a plateau
	}
	return branchTotal > 0
}

// sdBranchText prints branch coverage, or says it is unavailable.
func sdBranchText(hit, tot int) string {
	if tot == 0 {
		return "unavailable"
	}
	return fmt.Sprintf("%d/%d", hit, tot)
}
