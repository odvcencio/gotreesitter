//go:build cgo && treesitter_c_parity

package cgoharness

// TestGrammargenLadderRealCorpusParity is the regression gate that commit
// c088f6c4 ("fix(grammargen): Fix Swift optional binding vs trailing closure
// resolution", #542) shipped without. That commit added a shift/reduce
// conflict-resolution branch to grammargen/lr.go's resolveActionConflict
// ahead of the declared-conflict retention check, scoped to Swift's need. It
// also mis-resolved an ordinary, undeclared shift/reduce conflict in
// JavaScript's generated table (update_expression vs binary_expression),
// silently regressing every grammar whose tables share that ladder. Swift's
// own regression tests stayed green throughout because they never exercise
// another grammar's tables, and the existing generic
// TestGrammargenCGOParity gate stayed green too: its corpus comes from each
// grammar repository's own small test-corpus/example files, which happen
// not to exercise this ambiguity. Only large real-world source files (for
// example jQuery's source) trigger it.
//
// This test regenerates javascript and typescript directly from grammargen's
// native Go grammar definitions (no cloned grammar repo required) and
// compares the parse of real-world corpus files against the pinned C
// reference parser, node by node. Any conflict-resolution ladder change that
// silently regresses another grammar's precedence resolution — the exact
// failure mode of #542 — fails this test once real corpus is present.
//
// Real-world corpus files are intentionally not checked into the
// repository. Point GTS_GRAMMARGEN_LADDER_CORPUS_ROOT at a directory with
// <root>/javascript and <root>/typescript subdirectories (matching the
// corpus_manifest.json "javascript_real"/"typescript_real" layout;
// cgo_harness/corpus_real is the default — see cgo_harness/README.md and
// scripts/seed_real_corpus_from_lock.sh). The test skips per-language when
// no corpus is present so a bare checkout, and `go test ./...` without the
// cgo/treesitter_c_parity build tags, both stay green.
//
// testdata/grammargen_ladder_real_corpus_floors.json ratchets all four
// metrics (eligible/no_error/tree_parity/divergences), not divergences
// alone: a regression can also show up as a grammargen tree collapsing to
// HasError=true (one flat divergence) rather than many per-node structural
// mismatches, which unioned into a single tally can look numerically better
// than the previously-passing structural-mismatch shape even though the
// tree is more broken. The floor was captured with this fix applied against
// a fixed corpus; regenerate it (matching sample count and file identity)
// whenever the corpus source changes, exactly as
// testdata/grammargen_cgo_parity_floors.json already requires for
// TestGrammargenCGOParity.

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	sitter "github.com/tree-sitter/go-tree-sitter"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammargen"
	"github.com/odvcencio/gotreesitter/grammars"
)

const (
	grammargenLadderCorpusRootEnv = "GTS_GRAMMARGEN_LADDER_CORPUS_ROOT"
	grammargenLadderMaxFiles      = 5
	grammargenLadderMaxFileBytes  = 500_000
)

type grammargenLadderGrammar struct {
	name    string
	gram    func() *grammargen.Grammar
	refLang func() *gotreesitter.Language
	exts    []string
}

var grammargenLadderGrammars = []grammargenLadderGrammar{
	{name: "javascript", gram: grammargen.JavaScriptGrammar, refLang: grammars.JavascriptLanguage, exts: []string{".js", ".mjs", ".cjs"}},
	{name: "typescript", gram: grammargen.TypeScriptGrammar, refLang: grammars.TypescriptLanguage, exts: []string{".ts"}},
}

func TestGrammargenLadderRealCorpusParity(t *testing.T) {
	floorsPath := defaultGrammargenLadderFloorsPath()
	floors, foundFloors, err := loadGrammargenCGOFloors(floorsPath)
	if err != nil {
		t.Fatalf("load floor file %s: %v", floorsPath, err)
	}

	for _, g := range grammargenLadderGrammars {
		g := g
		t.Run(g.name, func(t *testing.T) {
			_, metrics, regressions, err := grammargenLadderRunTarget(g, floors, foundFloors, grammargenLadderRunDeps{
				listFiles: grammargenLadderCorpusFiles,
				loadC:     ParityCLanguage,
				generate:  grammargen.GenerateLanguage,
				logf:      t.Logf,
			})
			if errors.Is(err, errGrammargenLadderNoCorpus) {
				t.Skipf("no real corpus for %s under %s (set %s or run scripts/seed_real_corpus_from_lock.sh)",
					g.name, grammargenLadderCorpusRoot(), grammargenLadderCorpusRootEnv)
				return
			}
			if err != nil {
				t.Fatalf("%v", err)
			}
			for _, msg := range regressions {
				t.Error(msg)
			}
			t.Logf("grammargen-ladder real-corpus vs C: eligible=%d no_error=%d tree_parity=%d divergences=%d",
				metrics.Eligible, metrics.NoError, metrics.TreeParity, metrics.Divergences)
		})
	}
}

// errGrammargenLadderNoCorpus marks the bare-checkout case: no corpus files
// and no explicit corpus root, so the subtest skips. An existing folder
// that yields no usable files is an error from the lister instead
// (2032-4, FU-046).
var errGrammargenLadderNoCorpus = errors.New("no ladder corpus files")

type grammargenLadderRunDeps struct {
	listFiles func(grammargenLadderGrammar) ([]string, error)
	loadC     func(name string) (*sitter.Language, error)
	generate  func(*grammargen.Grammar) (*gotreesitter.Language, error)
	logf      func(format string, args ...any)
}

// grammargenLadderRunTarget is the production per-target ladder flow
// (2032-2): corpus discovery, then the FINDING-003 floor requirement, then
// the C oracle load, then generation and the per-file comparison. Ordering
// lives here so tests can inject the lister and oracle loader and prove a
// missing floor fails before the oracle is consulted, and that a corpus
// whose files all have C errors is not a pass. It returns the required
// floor, the observed metrics, and the ratchet regressions verdict
// (FU-042); the caller reports the verdict.
func grammargenLadderRunTarget(g grammargenLadderGrammar, floors grammargenCGOFloorFile, foundFloors bool, deps grammargenLadderRunDeps) (grammargenCGOFloorEntry, grammargenCGOFloorEntry, []string, error) {
	if deps.listFiles == nil {
		deps.listFiles = grammargenLadderCorpusFiles
	}
	if deps.loadC == nil {
		deps.loadC = ParityCLanguage
	}
	if deps.generate == nil {
		deps.generate = grammargen.GenerateLanguage
	}
	logf := deps.logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	files, err := deps.listFiles(g)
	if err != nil {
		return grammargenCGOFloorEntry{}, grammargenCGOFloorEntry{}, nil, err
	}
	if len(files) == 0 {
		return grammargenCGOFloorEntry{}, grammargenCGOFloorEntry{}, nil, errGrammargenLadderNoCorpus
	}
	// FINDING-003: a corpus-present target requires a valid floor before
	// an unavailable oracle or zero eligible samples can mask it.
	floor, _, err := grammargenLadderRequireFloorForCorpus(files, floors, foundFloors, g.name)
	if err != nil {
		return grammargenCGOFloorEntry{}, grammargenCGOFloorEntry{}, nil, fmt.Errorf("unverified grammargen ladder target %s: %w", g.name, err)
	}
	cLang, err := deps.loadC(g.name)
	if err != nil {
		// FINDING-003: corpus is present (floor already required above),
		// so an unavailable C oracle fails instead of skipping.
		return floor, grammargenCGOFloorEntry{}, nil, grammargenLadderCReferenceError(err)
	}
	cParser := sitter.NewParser()
	defer cParser.Close()
	if err := cParser.SetLanguage(cLang); err != nil {
		return floor, grammargenCGOFloorEntry{}, nil, fmt.Errorf("C parser SetLanguage: %w", err)
	}
	genLang, err := deps.generate(g.gram())
	if err != nil {
		return floor, grammargenCGOFloorEntry{}, nil, fmt.Errorf("GenerateLanguage(%s): %w", g.name, err)
	}
	refLang := g.refLang()
	adaptGrammargenCGOExternalScanner(g.name, refLang, genLang)
	genParser := gotreesitter.NewParser(genLang)

	metrics := grammargenCGOFloorEntry{}
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			return floor, metrics, nil, fmt.Errorf("read %s: %w", path, err)
		}
		cTree := cParser.Parse(src, nil)
		if cTree == nil || cTree.RootNode() == nil {
			if cTree != nil {
				cTree.Close()
			}
			return floor, metrics, nil, fmt.Errorf("C parser returned nil tree for %s sample %s", g.name, path)
		}
		cRoot := cTree.RootNode()
		if cRoot.HasError() {
			// Not usable as a reference; does not count toward
			// eligible samples either direction.
			cTree.Close()
			continue
		}
		metrics.Eligible++
		genTree, err := genParser.Parse(src)
		if err != nil {
			cTree.Close()
			if genTree != nil {
				genTree.Release()
			}
			return floor, metrics, nil, fmt.Errorf("gen parse %s: %w", path, err)
		}
		genRoot := genTree.RootNode()
		if genRoot.HasError() {
			metrics.Divergences++
			logf("%s: grammargen tree has an ERROR, C reference is clean", path)
			cTree.Close()
			genTree.Release()
			continue
		}
		metrics.NoError++
		var errs []grammargenCGODivergence
		compareGrammargenVsC(genRoot, genLang, cRoot, "root", &errs)
		if len(errs) == 0 {
			metrics.TreeParity++
		} else {
			metrics.Divergences += len(errs)
			shown := errs
			if len(shown) > 5 {
				shown = shown[:5]
			}
			for _, e := range shown {
				logf("%s: DIVERGENCE %s", path, e.String())
			}
		}
		cTree.Close()
		genTree.Release()
	}
	// FINDING-003: zero eligible samples in a populated corpus fails.
	if err := grammargenLadderEligibleError(metrics.Eligible); err != nil {
		return floor, metrics, nil, err
	}
	return floor, metrics, grammargenCGORatchetRegressions(g.name, floor, metrics), nil
}

// grammargenLadderRequireFloorForCorpus enforces the mandatory floor
// immediately after corpus discovery (FINDING-003): no files preserves
// the bare-checkout skip (present=false, no error); any file present
// requires a valid floor entry before oracle or eligibility checks.
func grammargenLadderRequireFloorForCorpus(files []string, floors grammargenCGOFloorFile, found bool, name string) (grammargenCGOFloorEntry, bool, error) {
	if len(files) == 0 {
		return grammargenCGOFloorEntry{}, false, nil
	}
	floor, err := requireGrammargenCGOFloor(floors, found, name)
	if err != nil {
		return grammargenCGOFloorEntry{}, true, err
	}
	return floor, true, nil
}

// grammargenLadderCReferenceError turns a C-oracle load failure into a
// failure for a corpus-present ladder target (FINDING-003), including
// errors parityReferenceSkipReason classes as skippable elsewhere.
func grammargenLadderCReferenceError(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("C reference unavailable for corpus-present ladder target: %w", err)
}

// grammargenLadderEligibleError fails a corpus-present ladder target
// with no clean C-reference samples (FINDING-003).
func grammargenLadderEligibleError(eligible int) error {
	if eligible > 0 {
		return nil
	}
	return errors.New("no clean C-reference samples in corpus for corpus-present ladder target")
}

func grammargenLadderCorpusRoot() string {
	if raw := strings.TrimSpace(os.Getenv(grammargenLadderCorpusRootEnv)); raw != "" {
		return raw
	}
	return "corpus_real"
}

// grammargenLadderCorpusRootExplicit reports whether the corpus root was
// set explicitly via the environment (2032-4).
func grammargenLadderCorpusRootExplicit() bool {
	return strings.TrimSpace(os.Getenv(grammargenLadderCorpusRootEnv)) != ""
}

// grammargenLadderCorpusFiles returns up to grammargenLadderMaxFiles files
// for the language under the configured corpus root. Read/import errors
// other than a missing default folder are returned, not swallowed into a
// bare-checkout skip (2032-4); a missing explicit root, or an existing
// folder (explicit or default) that yields zero usable candidates, is an
// error naming how many files the size filter removed (FU-046).
func grammargenLadderCorpusFiles(g grammargenLadderGrammar) ([]string, error) {
	return grammargenLadderCorpusFilesAt(grammargenLadderCorpusRoot(), grammargenLadderCorpusRootExplicit(), g)
}

func grammargenLadderCorpusFilesAt(root string, explicit bool, g grammargenLadderGrammar) ([]string, error) {
	dir := filepath.Join(root, g.name)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if explicit {
				return nil, fmt.Errorf("explicit ladder corpus root %s: language folder %s is missing (0 files removed by size filter): %w", root, dir, err)
			}
			return nil, nil
		}
		return nil, fmt.Errorf("read ladder corpus dir %s: %w", dir, err)
	}
	type sized struct {
		path string
		size int64
	}
	var candidates []sized
	filtered := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if !grammargenLadderHasExt(entry.Name(), g.exts) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				filtered++
				continue
			}
			return nil, fmt.Errorf("stat ladder corpus file %s: %w", filepath.Join(dir, entry.Name()), err)
		}
		if info.Size() == 0 || info.Size() > grammargenLadderMaxFileBytes {
			filtered++
			continue
		}
		candidates = append(candidates, sized{path: filepath.Join(dir, entry.Name()), size: info.Size()})
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].size > candidates[j].size })
	if len(candidates) > grammargenLadderMaxFiles {
		candidates = candidates[:grammargenLadderMaxFiles]
	}
	out := make([]string, 0, len(candidates))
	for _, c := range candidates {
		out = append(out, c.path)
	}
	if len(out) == 0 {
		if explicit {
			return nil, fmt.Errorf("explicit ladder corpus root %s: language folder %s yielded zero usable %s files (%d removed by size filter: empty or over %d bytes)", root, dir, strings.Join(g.exts, "/"), filtered, grammargenLadderMaxFileBytes)
		}
		return nil, fmt.Errorf("ladder corpus root %s: language folder %s yielded zero usable %s files (%d removed by size filter: empty or over %d bytes)", root, dir, strings.Join(g.exts, "/"), filtered, grammargenLadderMaxFileBytes)
	}
	return out, nil
}

func grammargenLadderHasExt(name string, exts []string) bool {
	lower := strings.ToLower(name)
	for _, ext := range exts {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

func defaultGrammargenLadderFloorsPath() string {
	return filepath.Join("testdata", "grammargen_ladder_real_corpus_floors.json")
}

func TestGrammargenLadderCorpusPresentGate(t *testing.T) {
	valid := grammargenCGOFloorEntry{Eligible: 5, NoError: 5, TreeParity: 5}
	floorsWith := grammargenCGOFloorFile{Metrics: map[string]grammargenCGOFloorEntry{"javascript": valid}}
	emptyFloors := grammargenCGOFloorFile{Metrics: map[string]grammargenCGOFloorEntry{}}

	// Bare checkout: no files -> no floor required (skip preserved), no error.
	if _, present, err := grammargenLadderRequireFloorForCorpus(nil, emptyFloors, false, "javascript"); present || err != nil {
		t.Fatalf("no corpus: present=%v err=%v, want false/nil", present, err)
	}
	// Corpus-present with missing floor file/entry must fail immediately.
	if _, present, err := grammargenLadderRequireFloorForCorpus([]string{"a.js"}, emptyFloors, false, "javascript"); !present || err == nil {
		t.Fatalf("corpus present, missing floor file: present=%v err=%v, want true/error", present, err)
	}
	if _, present, err := grammargenLadderRequireFloorForCorpus([]string{"a.js"}, emptyFloors, true, "javascript"); !present || err == nil {
		t.Fatalf("corpus present, missing entry: present=%v err=%v, want true/error", present, err)
	}
	if floor, present, err := grammargenLadderRequireFloorForCorpus([]string{"a.js"}, floorsWith, true, "javascript"); !present || err != nil || floor != valid {
		t.Fatalf("corpus present, valid floor: present=%v err=%v floor=%+v, want true/nil/%+v", present, err, floor, valid)
	}

	// Oracle unavailable for a corpus-present target is a failure, even
	// for errors parityReferenceSkipReason would otherwise classify as
	// skippable in exploratory tests.
	for _, msg := range []string{"undefined symbol: ts_language_javascript", "Incompatible language version 15", "boom"} {
		if err := grammargenLadderCReferenceError(errors.New(msg)); err == nil {
			t.Errorf("C reference error %q accepted, want failure for corpus-present target", msg)
		}
		if reason := parityReferenceSkipReason(errors.New(msg)); reason == "" && msg != "boom" {
			t.Fatalf("fixture %q not skip-classified; test premise broken", msg)
		}
	}
	if err := grammargenLadderCReferenceError(nil); err != nil {
		t.Errorf("nil C reference error = %v, want nil", err)
	}

	// Zero eligible samples (all C-error inputs) fails; positive passes.
	if err := grammargenLadderEligibleError(0); err == nil {
		t.Error("zero eligible samples accepted, want failure for corpus-present target")
	}
	if err := grammargenLadderEligibleError(3); err != nil {
		t.Errorf("positive eligible = %v, want nil", err)
	}
}

// TestGrammargenLadderRunTargetOrdering is the 2032-2 production-flow
// regression test: it exercises grammargenLadderRunTarget (the function
// TestGrammargenLadderRealCorpusParity runs) with injected lister/oracle,
// proving the floor lookup happens before the oracle load and that an
// all-C-error corpus fails instead of passing with zero comparisons.
func TestGrammargenLadderRunTargetOrdering(t *testing.T) {
	g := grammargenLadderGrammars[0] // javascript
	valid := grammargenCGOFloorEntry{Eligible: 5, NoError: 5, TreeParity: 5}
	floorsWith := grammargenCGOFloorFile{Metrics: map[string]grammargenCGOFloorEntry{"javascript": valid}}
	floorsEmpty := grammargenCGOFloorFile{Metrics: map[string]grammargenCGOFloorEntry{}}
	oneFile := func(grammargenLadderGrammar) ([]string, error) { return []string{"a.js"}, nil }

	// Missing floor must fail before the C oracle is consulted.
	oracleCalled := false
	_, _, _, err := grammargenLadderRunTarget(g, floorsEmpty, true, grammargenLadderRunDeps{
		listFiles: oneFile,
		loadC: func(string) (*sitter.Language, error) {
			oracleCalled = true
			return nil, errors.New("oracle boom")
		},
		generate: func(*grammargen.Grammar) (*gotreesitter.Language, error) { return grammars.JavascriptLanguage(), nil },
	})
	if err == nil {
		t.Fatal("missing floor with corpus present accepted, want error")
	}
	if oracleCalled {
		t.Fatal("C oracle consulted before floor requirement (FINDING-003 ordering lost)")
	}
	if !strings.Contains(err.Error(), "unverified") {
		t.Fatalf("missing-floor error %q does not mention unverified", err)
	}

	// With a valid floor, an oracle error fails (never skips).
	_, _, _, err = grammargenLadderRunTarget(g, floorsWith, true, grammargenLadderRunDeps{
		listFiles: oneFile,
		loadC:     func(string) (*sitter.Language, error) { return nil, errors.New("oracle boom") },
		generate:  func(*grammargen.Grammar) (*gotreesitter.Language, error) { return grammars.JavascriptLanguage(), nil },
	})
	if err == nil || !strings.Contains(err.Error(), "C reference unavailable") {
		t.Fatalf("oracle error with corpus present = %v, want C reference unavailable failure", err)
	}

	// No corpus at all is the bare-checkout sentinel, oracle untouched.
	oracleCalled = false
	_, _, _, err = grammargenLadderRunTarget(g, floorsEmpty, false, grammargenLadderRunDeps{
		listFiles: func(grammargenLadderGrammar) ([]string, error) { return nil, nil },
		loadC: func(string) (*sitter.Language, error) {
			oracleCalled = true
			return nil, errors.New("oracle boom")
		},
	})
	if !errors.Is(err, errGrammargenLadderNoCorpus) || oracleCalled {
		t.Fatalf("no corpus: err=%v oracleCalled=%v, want no-corpus sentinel and no oracle call", err, oracleCalled)
	}

	// A corpus whose only file has C errors yields zero eligible samples
	// and must fail, not pass with zero comparisons.
	cLang, err := ParityCLanguage("javascript")
	if err != nil {
		t.Fatalf("C javascript unavailable for all-C-error case: %v", err)
	}
	badFile := filepath.Join(t.TempDir(), "bad.js")
	if err := os.WriteFile(badFile, []byte("??? not javascript !!!\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	floor, metrics, _, err := grammargenLadderRunTarget(g, floorsWith, true, grammargenLadderRunDeps{
		listFiles: func(grammargenLadderGrammar) ([]string, error) { return []string{badFile}, nil },
		loadC:     func(string) (*sitter.Language, error) { return cLang, nil },
		generate:  func(*grammargen.Grammar) (*gotreesitter.Language, error) { return grammars.JavascriptLanguage(), nil },
	})
	if err == nil || !strings.Contains(err.Error(), "no clean C-reference") {
		t.Fatalf("all-C-error corpus = %v (metrics %+v), want no-clean-C-reference failure", err, metrics)
	}
	if metrics.Eligible != 0 {
		t.Fatalf("all-C-error corpus eligible = %d, want 0", metrics.Eligible)
	}
	if floor != valid {
		t.Fatalf("floor = %+v, want %+v", floor, valid)
	}

	// FU-042: a clean corpus below the floor returns a non-empty ratchet
	// verdict from grammargenLadderRunTarget itself.
	cleanFile := filepath.Join(t.TempDir(), "clean.js")
	if err := os.WriteFile(cleanFile, []byte("let x = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, cleanMetrics, regressions, err := grammargenLadderRunTarget(g, floorsWith, true, grammargenLadderRunDeps{
		listFiles: func(grammargenLadderGrammar) ([]string, error) { return []string{cleanFile}, nil },
		loadC:     func(string) (*sitter.Language, error) { return cLang, nil },
		generate:  func(*grammargen.Grammar) (*gotreesitter.Language, error) { return grammars.JavascriptLanguage(), nil },
	})
	if err != nil {
		t.Fatalf("clean below-floor corpus: %v (metrics %+v)", err, cleanMetrics)
	}
	if len(regressions) == 0 {
		t.Fatal("clean below-floor corpus produced no ratchet regressions verdict")
	}
	foundEligible := false
	for _, msg := range regressions {
		if strings.Contains(msg, "eligible") {
			foundEligible = true
		}
	}
	if !foundEligible {
		t.Fatalf("regressions %v do not mention eligible", regressions)
	}
}

// TestGrammargenLadderCorpusFilesExplicitRoot is the 2032-4 regression
// test: an explicit corpus root that is missing or yields only oversized
// files is an error, while a missing default root stays a bare-checkout
// skip (nil files, nil error).
func TestGrammargenLadderCorpusFilesExplicitRoot(t *testing.T) {
	g := grammargenLadderGrammars[0] // javascript, .js

	// Explicit root, folder missing: error, not a skip.
	missingRoot := filepath.Join(t.TempDir(), "missing")
	if _, err := grammargenLadderCorpusFilesAt(missingRoot, true, g); err == nil {
		t.Fatal("explicit missing corpus root accepted, want error")
	} else if !strings.Contains(err.Error(), "explicit") {
		t.Fatalf("explicit missing error %q does not say explicit", err)
	}

	// Explicit root via env var, folder missing: error through the
	// configured-root entry point the production test uses.
	t.Setenv(grammargenLadderCorpusRootEnv, missingRoot)
	if _, err := grammargenLadderCorpusFiles(g); err == nil {
		t.Fatal("env-explicit missing corpus root accepted, want error")
	}

	// Explicit root whose only .js file exceeds the size filter: error
	// naming how many files the filter removed.
	bigRoot := t.TempDir()
	jsDir := filepath.Join(bigRoot, "javascript")
	if err := os.MkdirAll(jsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	big := bytes.Repeat([]byte("a"), grammargenLadderMaxFileBytes+1)
	if err := os.WriteFile(filepath.Join(jsDir, "big.js"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := grammargenLadderCorpusFilesAt(bigRoot, true, g); err == nil {
		t.Fatal("explicit oversize-only corpus accepted, want error")
	} else if !strings.Contains(err.Error(), "1 removed by size filter") {
		t.Fatalf("oversize-only error %q does not report 1 removed by size filter", err)
	}

	// FU-046: same oversize-only folder under the default root is also
	// an error (ReadDir succeeded), not a bare-checkout skip.
	if _, err := grammargenLadderCorpusFilesAt(bigRoot, false, g); err == nil {
		t.Fatal("default oversize-only corpus accepted, want error")
	} else if !strings.Contains(err.Error(), "yielded zero usable") || !strings.Contains(err.Error(), "1 removed by size filter") {
		t.Fatalf("default oversize-only error %q does not report zero usable / 1 removed", err)
	}

	// Explicit root with one usable file: listed.
	if err := os.WriteFile(filepath.Join(jsDir, "ok.js"), []byte("let x = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	files, err := grammargenLadderCorpusFilesAt(bigRoot, true, g)
	if err != nil || len(files) != 1 || !strings.HasSuffix(files[0], "ok.js") {
		t.Fatalf("explicit usable corpus = %v err=%v, want only ok.js", files, err)
	}

	// Default (non-explicit) root absent: bare-checkout skip shape.
	files, err = grammargenLadderCorpusFilesAt(missingRoot, false, g)
	if err != nil || len(files) != 0 {
		t.Fatalf("default missing corpus = %v err=%v, want empty/nil (skip)", files, err)
	}
}
