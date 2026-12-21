package admission_test

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

// compactT3RouteEqualityWitnessManifestPath holds the committed C-oracle
// witness manifest used to seed the fuzz corpus alongside real-corpus fixtures.
const compactT3RouteEqualityWitnessManifestPath = "cgo_harness/testdata/compact_t3_oracle_witnesses_v2.json"

type routeEqualityWitnessManifest struct {
	Witnesses []routeEqualityWitness `json:"witnesses"`
}

type routeEqualityWitness struct {
	ID         string `json:"id"`
	Language   string `json:"language"`
	SourceUTF8 string `json:"source_utf8"`
}

func loadRouteEqualityWitnesses(t testing.TB) map[string]routeEqualityWitness {
	t.Helper()
	raw, err := os.ReadFile(repoRootPath(filepath.FromSlash(compactT3RouteEqualityWitnessManifestPath)))
	if err != nil {
		t.Fatalf("read witness manifest: %v", err)
	}
	var manifest routeEqualityWitnessManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("decode witness manifest: %v", err)
	}
	byID := make(map[string]routeEqualityWitness, len(manifest.Witnesses))
	for _, w := range manifest.Witnesses {
		byID[w.ID] = w
	}
	return byID
}

// routeEqualityFuzzLanguages is the curated language set this fuzzer drives.
// The fuzz language-selector byte indexes into this slice (modulo its
// length), so its order is part of the corpus contract: changing it changes
// which language a committed seed exercises. The Docker harness uses this
// exact list to prewarm grammars.
//
//go:embed testdata/route_equality_languages.txt
var routeEqualityFuzzLanguagesText string

var routeEqualityFuzzLanguages = strings.Fields(routeEqualityFuzzLanguagesText)

// admissionRouteEqualityLanguage bundles one curated language with a reusable
// default Parser (matching FuzzGoParseDoesNotPanic's convention in
// roottest/parse/fuzz_parser_test.go).
type admissionRouteEqualityLanguage struct {
	name   string
	lang   *gts.Language
	parser *gts.Parser
}

// routeEqualityFuzzMaxInputBytes bounds every fuzz input to stay well below
// multi-second wrong-grammar GLR blowups that could trigger Go's fuzz hang
// detector.
const routeEqualityFuzzMaxInputBytes = 4096

// FuzzAdmissionRouteEquality enforces the v1 parser invariants across curated
// grammars seeded with canonical fixtures and committed C-oracle witnesses.
// When the certified core serves a parse (read from bind.RouteCounters), it
// enforces the full v1 invariant gate: no panic, root covers input or stop
// reason explains the gap, an ERROR root implies HasError(), and an
// incremental reparse after one deterministic edit equals a fresh parse.
// D8 (docs/v1-design.md) lets the two differ on an error tree only where
// pinned C's incremental and fresh results differ. Live fuzzing can check
// this against the pinned C harness. Without it, only committed, replayed
// inputs in admissionCSplitWitnesses can differ.
// For grammars not yet served by the certified core (or when the core
// declines), it enforces the no-panic, ERROR=>HasError, and root-coverage
// invariants on the default route.
func FuzzAdmissionRouteEquality(f *testing.F) {
	f.Cleanup(func() { grammars.PurgeEmbeddedLanguageCache() })
	if len(routeEqualityFuzzLanguages) == 0 {
		f.Fatal("route-equality fuzz language list is empty")
	}

	languages := make([]admissionRouteEqualityLanguage, len(routeEqualityFuzzLanguages))
	for i, name := range routeEqualityFuzzLanguages {
		entry := grammars.DetectLanguageByName(name)
		if entry == nil {
			f.Fatalf("curated route-equality language %q is not registered", name)
		}
		lang := entry.Language()
		if lang == nil {
			f.Fatalf("curated route-equality language %q resolved a nil Language", name)
		}
		if support := grammars.EvaluateParseSupport(*entry, lang); support.Backend != grammars.ParseBackendDFA {
			f.Fatalf("curated route-equality language %q is not DFA-routable (backend=%s reason=%s); Parser.Parse cannot serve it",
				name, support.Backend, support.Reason)
		}

		languages[i] = admissionRouteEqualityLanguage{
			name:   name,
			lang:   lang,
			parser: gts.NewParser(lang),
		}
	}

	seedAdmissionRouteEqualityCorpus(f, languages)

	f.Fuzz(func(t *testing.T, src []byte, langSel byte) {
		if len(src) >= routeEqualityFuzzMaxInputBytes {
			t.Skip("input at or above the fuzz latency safety cap")
		}
		lp := languages[int(langSel)%len(languages)]
		exerciseAdmissionRouteEquality(t, lp, src)
	})
}

// FuzzJavaScriptAdmissionRouteEquality keeps live recovery and incremental
// invariant mutations on JavaScript, served by the certified core.
func FuzzJavaScriptAdmissionRouteEquality(f *testing.F) {
	f.Cleanup(func() { grammars.PurgeEmbeddedLanguageCache() })
	entry := grammars.DetectLanguageByName("javascript")
	if entry == nil {
		f.Fatal("JavaScript is not registered")
	}
	lang := entry.Language()
	if lang == nil {
		f.Fatal("JavaScript resolved a nil Language")
	}
	if support := grammars.EvaluateParseSupport(*entry, lang); support.Backend != grammars.ParseBackendDFA {
		f.Fatalf("JavaScript is not DFA-routable: backend=%s reason=%s", support.Backend, support.Reason)
	}
	lp := admissionRouteEqualityLanguage{
		name:   "javascript",
		lang:   lang,
		parser: gts.NewParser(lang),
	}

	f.Add([]byte(grammars.ParseSmokeSample("javascript")))
	witnesses := loadRouteEqualityWitnesses(f)
	ids := make([]string, 0, len(witnesses))
	for id, witness := range witnesses {
		if witness.Language == "javascript" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		f.Add([]byte(witnesses[id].SourceUTF8))
	}
	f.Add([]byte("function A(){A000000} # 0"))
	f.Add([]byte("a; # ; b"))
	f.Add([]byte("function f(, b) { return a + b; }"))
	f.Add([]byte("const x = a ? b :;c;"))
	// Nightly input of 27 Nov 2026 (#1800): the core follows pinned C.
	f.Add([]byte("function A!0{A"))

	requireAdmissionCSplitWitnessList(f)
	for _, w := range admissionCSplitWitnesses {
		if w.language == lp.name {
			f.Add([]byte(w.source))
		}
	}
	if os.Getenv("GTS_ADMISSION_C_ORACLE") != "" {
		f.Add([]byte(admissionLiveSplitSeed))
	}

	f.Fuzz(func(t *testing.T, src []byte) {
		if len(src) >= routeEqualityFuzzMaxInputBytes {
			t.Skip("input at or above the fuzz latency safety cap")
		}
		exerciseAdmissionRouteEquality(t, lp, src)
	})
}

func exerciseAdmissionRouteEquality(t *testing.T, lp admissionRouteEqualityLanguage, src []byte) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("panic during invariant fuzz (lang=%s bytes=%d): %v\ninput=%s",
				lp.name, len(src), r, previewRouteEqualityInput(src))
		}
	}()

	_, coreBefore, _ := bind.RouteCounters()
	tree, err := lp.parser.Parse(src)
	if err != nil {
		t.Fatalf("lang=%s Parse: %v (input=%s)", lp.name, err, previewRouteEqualityInput(src))
	}
	if tree == nil {
		t.Fatalf("lang=%s Parse returned a nil tree with no error (input=%s)", lp.name, previewRouteEqualityInput(src))
	}
	defer tree.Release()

	if _, coreAfter, _ := bind.RouteCounters(); coreAfter > coreBefore {
		assertCoreServedInvariants(t, lp, src, tree)
		return
	}

	if _, listed := admissionCSplitWitnessFor(admissionCSplitWitnesses, lp.name, src); listed {
		t.Fatalf("lang=%s listed pinned-C split witness was not served by the certified core, so its edit step did not run (input=%s)", lp.name, previewRouteEqualityInput(src))
	}
	assertBasicTreeInvariants(t, lp, src, tree)
}

func assertBasicTreeInvariants(t *testing.T, lp admissionRouteEqualityLanguage, src []byte, tree *gts.Tree) {
	t.Helper()
	root := tree.RootNode()
	if root == nil {
		if len(src) != 0 {
			t.Fatalf("lang=%s bytes=%d returned a nil root for non-empty input (input=%s)", lp.name, len(src), previewRouteEqualityInput(src))
		}
		return
	}
	// No StartByte()==0 check: C's root starts at its padding
	// (C/tree.c:55, ts_tree_root_node), so leading skipped bytes
	// legitimately shift the root start. Incremental/fresh start
	// equality is enforced by routeEqualityFirstDivergence's span
	// comparison on edited steps.
	if root.IsError() && !root.HasError() {
		t.Fatalf("lang=%s bytes=%d ERROR root without HasError (input=%s)", lp.name, len(src), previewRouteEqualityInput(src))
	}
	if int(root.EndByte()) != len(src) && !coreStopExplainsGap(tree) {
		t.Fatalf("lang=%s bytes=%d root ends at byte %d with stop reason %s, which does not explain the gap (input=%s)",
			lp.name, len(src), root.EndByte(), tree.ParseStopReason(), previewRouteEqualityInput(src))
	}
}

// admissionCSplitWitness names one committed input for which a pinned-C
// replay records that C's incremental result and C's fresh result differ
// after routeEqualityDeterministicEdit. D8 (docs/v1-design.md) lets the
// core's two results differ only then.
type admissionCSplitWitness struct {
	language string // an entry of routeEqualityFuzzLanguages
	source   string // the input before the deterministic edit
	// fixtureID is the entry id in the committed replay fixture
	// cgo_harness/testdata/admission_split_witnesses.json, which binds
	// this language and source (and the deterministic edit of it) to
	// cgoReplay. The replay test must read that fixture entry by this
	// id; a declared test that merely exists in cgo_harness is not
	// enough, so an unrelated test cannot satisfy this entry.
	fixtureID string
	// cgoReplay is the top-level cgo_harness test function that backs this
	// entry and no other entry. The replay must parse through the default
	// public route with the committed certificate (NewParser, Parse,
	// ParseIncremental), as this lane does, and must not install a test
	// certificate (bindtest.CertifyForTests). It replays
	// routeEqualityDeterministicEdit on source against pinned C and requires
	// Go fresh == C fresh and Go incremental == C incremental (compareNodes
	// reports no difference and the record hashes match).
	//
	// It must also show a split that this lane's comparison can see:
	// compareNodes of the Go incremental root against the C fresh root
	// reports at least one difference. compareNodes takes a Go node and a C
	// node, so with Go equal to C on both sides this compares C's two
	// results. A record-hash difference alone is not enough: it can leave
	// routeEqualityFirstDivergence empty, and the entry then fails here as
	// stale.
	//
	// TestCcoreD8BashCleanOldPos2113MatchesPinnedC
	// (cgo_harness/ccore_d8_error_split_c_test.go) is the nearest model, but
	// it installs a test certificate and detects the split by record hash
	// and root HasError, so a replay for this list differs on both points.
	// The replay must read its admissionCSplitFixture entry (by
	// fixtureID) from cgo_harness/testdata/admission_split_witnesses.json
	// rather than hard-coding an unrelated input.
	//
	// CI must run the replay from the "label|test|tags" witness list in
	// .github/workflows/ci.yml (step "Witnesses of superseded issues against
	// locked C"), which fails unless the test prints its own PASS line. A
	// -run alternation or a subtest of another test does not count.
	cgoReplay string
}

// admissionCSplitWitnesses lists the only inputs whose edit step may differ
// without a live C replay. Add an entry only with its cgo_harness replay and
// that test's line in the CI witness list (see cgoReplay). Each entry is also
// a seed of the fuzz targets, and the seed fails when the entry stops
// diverging.
var admissionCSplitWitnesses = []admissionCSplitWitness{
	{
		language:  "javascript",
		source:    "fu%#X17c,,xX20270X()%{X0027710012}\nconst AA= () =>ZB2%0020",
		fixtureID: "js-issue2079-error-split",
		cgoReplay: "TestAdmissionSplitJS2079MatchesPinnedC",
	},
	{
		language:  "javascript",
		source:    "7%),71%{}\n0",
		fixtureID: "js-issue2079-d12ba56bc6bd394e",
		cgoReplay: "TestAdmissionSplitJS2079SequenceMatchesPinnedC",
	},
	{
		language:  "javascript",
		source:    "8%77+()%{B2}\nconst A",
		fixtureID: "js-issue2079-ed2ddbccad41466f",
		cgoReplay: "TestAdmissionSplitJS2079OperatorMatchesPinnedC",
	},
	{
		language:  "swift",
		source:    "00A8A00109()Z{ 00X0070000}.0",
		fixtureID: "swift-call-2d2632a6f1e90b03",
		cgoReplay: "TestAdmissionSplitSwiftCallMatchesPinnedC",
	},
	{
		language:  "python",
		source:    "7%),71%{}\n0",
		fixtureID: "python-tuple-d53a7b624213ccd4",
		cgoReplay: "TestAdmissionSplitPythonTupleMatchesPinnedC",
	},
}

// admissionCSplitFixturePath is the committed replay fixture path,
// relative to the cgo_harness directory. Each split witness must be
// bound to one entry by id, holding its language, source and the
// source after routeEqualityDeterministicEdit, plus the replay test
// that reads the entry.
const admissionCSplitFixturePath = "testdata/admission_split_witnesses.json"

type admissionCSplitFixture struct {
	ID           string `json:"id"`
	Language     string `json:"language"`
	Source       string `json:"source"`
	EditedSource string `json:"edited_source"`
	ReplayTest   string `json:"replay_test"`
}

type admissionCSplitFixtureManifest struct {
	Witnesses []admissionCSplitFixture `json:"witnesses"`
}

// admissionCSplitFixtureFor returns the fixture entry with id from
// <cgoHarnessDir>/testdata/admission_split_witnesses.json.
func admissionCSplitFixtureFor(cgoHarnessDir, id string) (admissionCSplitFixture, bool, error) {
	path := filepath.Join(cgoHarnessDir, filepath.FromSlash(admissionCSplitFixturePath))
	raw, err := os.ReadFile(path)
	if err != nil {
		return admissionCSplitFixture{}, false, err
	}
	var manifest admissionCSplitFixtureManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return admissionCSplitFixture{}, false, err
	}
	for _, fx := range manifest.Witnesses {
		if fx.ID == id {
			return fx, true, nil
		}
	}
	return admissionCSplitFixture{}, false, nil
}

// admissionCgoHarnessReplayReadsFixture reports whether the named
// top-level test's body calls replayAdmissionSplitFixture(t, "<fixtureID>"),
// i.e. the replay reads its fixture entry by id rather than testing an
// unrelated input. A mention of the quoted id elsewhere in the file (a
// comment, a const, or another function) does not count.
func admissionCgoHarnessReplayReadsFixture(dir, name, fixtureID string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, 0)
		if err != nil {
			return false, err
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Name.Name != name || fn.Body == nil {
				continue
			}
			found := false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if found {
					return false
				}
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				isLoader := false
				switch fun := call.Fun.(type) {
				case *ast.Ident:
					isLoader = fun.Name == "replayAdmissionSplitFixture"
				case *ast.SelectorExpr:
					isLoader = fun.Sel.Name == "replayAdmissionSplitFixture"
				}
				if !isLoader {
					return true
				}
				for _, arg := range call.Args {
					lit, ok := arg.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					v, err := strconv.Unquote(lit.Value)
					if err == nil && v == fixtureID {
						found = true
						return false
					}
				}
				return true
			})
			if found {
				return true, nil
			}
		}
	}
	return false, nil
}

// admissionCSplitWitnessFor returns the entry of list for language and src.
func admissionCSplitWitnessFor(list []admissionCSplitWitness, language string, src []byte) (admissionCSplitWitness, bool) {
	for _, w := range list {
		if w.language == language && w.source == string(src) {
			return w, true
		}
	}
	return admissionCSplitWitness{}, false
}

// admissionCgoHarnessDeclaresTest reports whether a _test.go file directly in
// dir declares the top-level test function name. It reads text only and does
// not check build tags; admissionCIWitnessStepRuns covers that.
func admissionCgoHarnessDeclaresTest(dir, name string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	needle := []byte("\nfunc " + name + "(t *testing.T)")
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return false, err
		}
		if bytes.Contains(raw, needle) {
			return true, nil
		}
	}
	return false, nil
}

// admissionCIWitnessStepRuns reports whether the workflow file at path lists
// name in a "label|test|tags" witness list with tags exactly
// "cgo treesitter_c_parity". Only active, non-comment entries inside a
// "witnesses=(" array count; a commented entry or a mention elsewhere in
// the file does not. The CI step that reads such a list runs each test
// alone and fails unless the output has the test's own PASS line, so a
// replay that its tags do not compile, or that skips, fails CI. A name
// inside a -run alternation ("...|TestA|TestB|...") does not match,
// because no tag list follows it. Requiring the third field to equal the
// exact tag list rejects entries carrying extra tags such as
// gts_ccore_test_certify (which install a test certificate instead of
// using the committed one).
func admissionCIWitnessStepRuns(path, name string) (bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	inWitnesses := false
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !inWitnesses {
			i := strings.Index(trimmed, "witnesses=(")
			if i < 0 {
				continue
			}
			inWitnesses = true
			trimmed = strings.TrimSpace(trimmed[i+len("witnesses=("):])
			if trimmed == "" {
				continue
			}
		}
		if strings.HasPrefix(trimmed, ")") {
			inWitnesses = false
			continue
		}
		start := strings.Index(trimmed, "\"")
		if start < 0 {
			continue
		}
		rest := trimmed[start+1:]
		end := strings.Index(rest, "\"")
		if end < 0 {
			continue
		}
		fields := strings.Split(rest[:end], "|")
		if len(fields) == 3 && fields[1] == name && fields[2] == "cgo treesitter_c_parity" {
			return true, nil
		}
	}
	return false, nil
}

// admissionCSplitWitnessListProblems returns one line for each defect in
// list; an empty result means every entry is usable. cgoHarnessDir is the
// directory whose _test.go files must declare each entry's replay test, and
// ciWorkflowPath is the workflow file whose witness list must run it.
func admissionCSplitWitnessListProblems(list []admissionCSplitWitness, cgoHarnessDir, ciWorkflowPath string) []string {
	var problems []string
	seen := make(map[string]bool, len(list))
	replayOwner := make(map[string]int, len(list))
	fixtureOwner := make(map[string]int, len(list))
	for i, w := range list {
		id := fmt.Sprintf("entry %d (language=%q source=%q)", i, w.language, w.source)
		curated := false
		for _, name := range routeEqualityFuzzLanguages {
			if name == w.language {
				curated = true
			}
		}
		if !curated {
			problems = append(problems, id+": language is not in routeEqualityFuzzLanguages")
		}
		if w.source == "" || len(w.source) >= routeEqualityFuzzMaxInputBytes {
			problems = append(problems, id+": source is empty or at or above the fuzz size cap, so its edit step never runs")
		}
		key := w.language + "\x00" + w.source
		if seen[key] {
			problems = append(problems, id+": duplicate entry")
		}
		seen[key] = true
		if w.cgoReplay == "" {
			problems = append(problems, id+": no cgo_harness replay test is named")
			continue
		}
		if prev, used := replayOwner[w.cgoReplay]; used {
			problems = append(problems, fmt.Sprintf("%s: replay test %s is already used by entry %d; each entry needs its own top-level replay test", id, w.cgoReplay, prev))
		} else {
			replayOwner[w.cgoReplay] = i
		}
		declared, err := admissionCgoHarnessDeclaresTest(cgoHarnessDir, w.cgoReplay)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: cannot read %s: %v", id, cgoHarnessDir, err))
		} else if !declared {
			problems = append(problems, fmt.Sprintf("%s: no _test.go file in %s declares func %s(t *testing.T)", id, cgoHarnessDir, w.cgoReplay))
		}
		inCI, err := admissionCIWitnessStepRuns(ciWorkflowPath, w.cgoReplay)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: cannot read %s: %v", id, ciWorkflowPath, err))
		} else if !inCI {
			problems = append(problems, fmt.Sprintf("%s: %s does not list %s in a PASS-checked witness list (an entry of the form \"label|%s|cgo treesitter_c_parity\" with exactly those tags)", id, ciWorkflowPath, w.cgoReplay, w.cgoReplay))
		}
		if w.fixtureID == "" {
			problems = append(problems, id+": no replay fixture entry id is named (fixtureID)")
			continue
		}
		if prev, used := fixtureOwner[w.fixtureID]; used {
			problems = append(problems, fmt.Sprintf("%s: fixture entry %q is already used by entry %d; each entry needs its own fixture entry", id, w.fixtureID, prev))
		} else {
			fixtureOwner[w.fixtureID] = i
		}
		fixturePath := filepath.Join(cgoHarnessDir, filepath.FromSlash(admissionCSplitFixturePath))
		fixture, found, err := admissionCSplitFixtureFor(cgoHarnessDir, w.fixtureID)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: cannot read fixture %s: %v", id, fixturePath, err))
			continue
		}
		if !found {
			problems = append(problems, fmt.Sprintf("%s: fixture %s has no entry with id %q", id, fixturePath, w.fixtureID))
			continue
		}
		if fixture.Language != w.language || fixture.Source != w.source || fixture.ReplayTest != w.cgoReplay {
			problems = append(problems, fmt.Sprintf("%s: fixture entry %q (language=%q source=%q replay_test=%q) does not match this witness (language=%q source=%q replay=%q)", id, w.fixtureID, fixture.Language, fixture.Source, fixture.ReplayTest, w.language, w.source, w.cgoReplay))
		}
		edited, _ := routeEqualityDeterministicEdit([]byte(w.source))
		if fixture.EditedSource != string(edited) {
			problems = append(problems, fmt.Sprintf("%s: fixture entry %q edited_source does not match the deterministic edit of the source", id, w.fixtureID))
		}
		reads, err := admissionCgoHarnessReplayReadsFixture(cgoHarnessDir, w.cgoReplay, w.fixtureID)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: cannot read %s: %v", id, cgoHarnessDir, err))
		} else if !reads {
			problems = append(problems, fmt.Sprintf("%s: replay test %s does not read fixture entry %q from %s (its test body must call replayAdmissionSplitFixture with the quoted fixture id)", id, w.cgoReplay, w.fixtureID, fixturePath))
		}
	}
	return problems
}

// requireAdmissionCSplitWitnessList fails when the committed list has an
// entry that no cgo_harness replay backs or that CI does not run.
func requireAdmissionCSplitWitnessList(tb testing.TB) {
	tb.Helper()
	problems := admissionCSplitWitnessListProblems(admissionCSplitWitnesses, repoRootPath("cgo_harness"), repoRootPath(".github", "workflows", "ci.yml"))
	if len(problems) > 0 {
		tb.Fatalf("admissionCSplitWitnesses is invalid:\n%s", strings.Join(problems, "\n"))
	}
}

// admissionEditedFacts captures the independently checked validity facts
// about the two edited trees (incremental and fresh), their structural
// divergence, and whether a committed or live pinned-C replay proves a
// split on this input (cSplitWitness), so the D8 verdict can be
// exercised synthetically.
type admissionEditedFacts struct {
	incrNilRoot                   bool
	freshNilRoot                  bool
	incrErrorRootWithoutHasError  bool
	freshErrorRootWithoutHasError bool
	incrCoversOrStopExplains      bool
	freshCoversOrStopExplains     bool
	incrHasError                  bool
	freshHasError                 bool
	divergence                    string
	errReuse                      bool
	incrHasErrorNode              bool
	incrFullSpan                  bool
	cSplitWitness                 bool
}

// admissionEditedTreeVerdict judges one edited step. The deterministic edit
// inserts a byte, so the edited source is never empty and a nil root on
// either side is invalid, never a success. Both edited trees must be
// independently valid, and the incremental tree must equal the fresh tree.
// D8 (docs/v1-design.md) lets the two differ on an error tree only where
// pinned C's incremental and fresh results differ. A divergence is a
// problem unless a replay proves the split (f.cSplitWitness) and
// incrGateAllowD8ErrorSplit also allows it (ErrReuse
// certified, an error in the old tree or either result, no hidden
// incremental error node, full incremental span). An error in the
// incremental result alone never excuses a divergence without a witness. A
// listed input that no longer diverges is a problem too: this lane and the
// entry's replay then disagree, and the message says what to check before
// the list changes. Root starts are not required to be 0: C's root starts
// at its padding (C/tree.c:55), so a shared nonzero start is accepted and a
// differing start surfaces as a divergence from the span comparison.
//
// It returns invariantOnly=true only for an accepted witnessed split, and
// problem="" exactly when the step is accepted.
func admissionEditedTreeVerdict(oldErr bool, f admissionEditedFacts) (invariantOnly bool, problem string) {
	if f.incrNilRoot || f.freshNilRoot {
		return false, fmt.Sprintf("nil edited root (incremental nil=%t fresh nil=%t)", f.incrNilRoot, f.freshNilRoot)
	}
	if f.incrErrorRootWithoutHasError || f.freshErrorRootWithoutHasError {
		return false, fmt.Sprintf("ERROR root without HasError (incremental=%t fresh=%t)", f.incrErrorRootWithoutHasError, f.freshErrorRootWithoutHasError)
	}
	if !f.incrCoversOrStopExplains || !f.freshCoversOrStopExplains {
		return false, fmt.Sprintf("edited root does not cover the input and its stop reason does not explain the gap (incremental ok=%t fresh ok=%t)", f.incrCoversOrStopExplains, f.freshCoversOrStopExplains)
	}
	if f.divergence == "" {
		if f.cSplitWitness {
			return false, "stale pinned-C split witness: the listed input no longer diverges. Run its cgo_harness replay before changing admissionCSplitWitnesses. If the replay still passes, pinned C still splits and this lane's incremental or fresh result no longer matches the replay's: investigate, and do not remove the entry. Remove the entry, together with its replay and its CI line, only when the replay shows that pinned C no longer splits."
		}
		return false, ""
	}
	if f.cSplitWitness && f.allowsErrorSplit(oldErr) {
		return true, ""
	}
	return false, f.divergence
}

func (f admissionEditedFacts) allowsErrorSplit(oldErr bool) bool {
	return incrGateAllowD8ErrorSplit(f.errReuse, oldErr, f.freshHasError, f.incrHasErrorNode, f.incrHasError, f.incrFullSpan, f.incrErrorRootWithoutHasError)
}

// TestAdmissionEditedTreeVerdict pins the verdict for edited trees: a
// deterministic one-byte insertion always yields a non-empty edited source,
// so absent or partial edited roots are invalid; every divergence is a
// problem unless the input has a pinned-C split witness and the D8 split
// helper allows the split; a witnessed split is invariant-only coverage and
// must never be reported as verified equality; a listed witness that no
// longer diverges is a problem. A shared root start after leading padding
// is accepted (C/tree.c:55); differing starts diverge.
func TestAdmissionEditedTreeVerdict(t *testing.T) {
	valid := admissionEditedFacts{
		errReuse: true, incrFullSpan: true,
		incrCoversOrStopExplains: true, freshCoversOrStopExplains: true,
	}
	mut := func(f func(*admissionEditedFacts)) admissionEditedFacts { c := valid; f(&c); return c }
	cases := []struct {
		name           string
		oldErr         bool
		facts          admissionEditedFacts
		wantProblem    bool
		wantInvariant  bool
		wantProblemSub string
	}{
		{name: "clean equal", facts: valid},
		{name: "paired nil roots", facts: mut(func(f *admissionEditedFacts) { f.incrNilRoot, f.freshNilRoot = true, true }), wantProblem: true, wantProblemSub: "nil"},
		{name: "partial nil fresh root", facts: mut(func(f *admissionEditedFacts) { f.freshNilRoot = true }), wantProblem: true, wantProblemSub: "nil"},
		{name: "partial nil incremental root", facts: mut(func(f *admissionEditedFacts) { f.incrNilRoot = true }), wantProblem: true, wantProblemSub: "nil"},
		{name: "missing error flag incremental", facts: mut(func(f *admissionEditedFacts) { f.incrErrorRootWithoutHasError = true }), wantProblem: true, wantProblemSub: "HasError"},
		{name: "missing error flag fresh", facts: mut(func(f *admissionEditedFacts) { f.freshErrorRootWithoutHasError = true }), wantProblem: true, wantProblemSub: "HasError"},
		{name: "partial accepted root fresh", facts: mut(func(f *admissionEditedFacts) { f.freshCoversOrStopExplains = false }), wantProblem: true},
		{name: "partial accepted root incremental", facts: mut(func(f *admissionEditedFacts) { f.incrCoversOrStopExplains = false }), wantProblem: true},
		{name: "shared nonzero root start from leading padding is accepted", facts: valid},
		{name: "differing root starts diverge", facts: mut(func(f *admissionEditedFacts) { f.divergence = "root [0:4]!=[3:4]" }), wantProblem: true, wantProblemSub: "root"},
		{name: "clean structural difference", facts: mut(func(f *admissionEditedFacts) { f.divergence = "root type differs" }), wantProblem: true, wantProblemSub: "root type differs"},
		{name: "incremental-only error without C witness is a problem", facts: mut(func(f *admissionEditedFacts) {
			f.incrHasError = true
			f.incrHasErrorNode = true
			f.divergence = "root has_error left=true right=false"
		}), wantProblem: true, wantProblemSub: "has_error"},
		{name: "old error history difference without C witness is a problem", oldErr: true, facts: mut(func(f *admissionEditedFacts) { f.divergence = "root type differs" }), wantProblem: true, wantProblemSub: "root type differs"},
		{name: "result error history difference without C witness is a problem", facts: mut(func(f *admissionEditedFacts) { f.freshHasError = true; f.divergence = "root type differs" }), wantProblem: true, wantProblemSub: "root type differs"},
		{name: "old error history difference with C witness is invariant only", oldErr: true, facts: mut(func(f *admissionEditedFacts) { f.cSplitWitness = true; f.divergence = "root type differs" }), wantInvariant: true},
		{name: "result error history difference with C witness is invariant only", facts: mut(func(f *admissionEditedFacts) {
			f.cSplitWitness = true
			f.freshHasError = true
			f.divergence = "root type differs"
		}), wantInvariant: true},
		{name: "incremental-only error with C witness is invariant only", facts: mut(func(f *admissionEditedFacts) {
			f.cSplitWitness = true
			f.incrHasError = true
			f.incrHasErrorNode = true
			f.divergence = "root has_error left=true right=false"
		}), wantInvariant: true},
		{name: "clean structural difference with C witness is still a problem", facts: mut(func(f *admissionEditedFacts) { f.cSplitWitness = true; f.divergence = "root type differs" }), wantProblem: true, wantProblemSub: "root type differs"},
		{name: "listed C witness that no longer diverges is a problem", oldErr: true, facts: mut(func(f *admissionEditedFacts) { f.cSplitWitness = true }), wantProblem: true, wantProblemSub: "stale"},
		{name: "hidden incremental error node is a problem", facts: mut(func(f *admissionEditedFacts) {
			f.cSplitWitness = true
			f.freshHasError = true
			f.incrHasErrorNode = true
			f.incrHasError = false
			f.divergence = "root type differs"
		}), wantProblem: true},
		{name: "errreuse off error history difference is a problem", oldErr: true, facts: mut(func(f *admissionEditedFacts) {
			f.cSplitWitness = true
			f.errReuse = false
			f.divergence = "root type differs"
		}), wantProblem: true},
		{name: "error step without full incremental span is a problem", oldErr: true, facts: mut(func(f *admissionEditedFacts) {
			f.cSplitWitness = true
			f.incrFullSpan = false
			f.divergence = "root type differs"
		}), wantProblem: true},
		{name: "paired nil roots on error history still invalid", oldErr: true, facts: mut(func(f *admissionEditedFacts) { f.incrNilRoot, f.freshNilRoot = true, true }), wantProblem: true, wantProblemSub: "nil"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			invariantOnly, problem := admissionEditedTreeVerdict(tc.oldErr, tc.facts)
			if tc.wantProblem {
				if problem == "" {
					t.Fatalf("verdict accepted, want problem (invariantOnly=%t)", invariantOnly)
				}
				if tc.wantProblemSub != "" && !strings.Contains(problem, tc.wantProblemSub) {
					t.Fatalf("problem %q does not contain %q", problem, tc.wantProblemSub)
				}
				if invariantOnly {
					t.Fatalf("invalid verdict also marked invariant-only")
				}
				return
			}
			if problem != "" {
				t.Fatalf("problem=%q, want accepted", problem)
			}
			if invariantOnly != tc.wantInvariant {
				t.Fatalf("invariantOnly=%t, want %t", invariantOnly, tc.wantInvariant)
			}
		})
	}
}

// TestAdmissionCSplitWitnessList checks the committed list and pins the
// rules for an entry: a declared top-level cgo_harness replay test of its
// own, and a line for that test in a PASS-checked CI witness list.
func TestAdmissionCSplitWitnessList(t *testing.T) {
	requireAdmissionCSplitWitnessList(t)

	dir := t.TempDir()
	replay := "package cgoharness\n\nimport \"testing\"\n\nfunc TestAdmissionSplitReplay(t *testing.T) { replayAdmissionSplitFixture(t, \"admission-split-js-1\") }\n\nfunc TestAdmissionSplitReplayRunListOnly(t *testing.T) {}\n"
	if err := os.WriteFile(filepath.Join(dir, "admission_split_replay_test.go"), []byte(replay), 0o644); err != nil {
		t.Fatal(err)
	}
	ciPath := filepath.Join(dir, "ci.yml")
	ci := "          witnesses=(\n" +
		"            \"admission-split|TestAdmissionSplitReplay|cgo treesitter_c_parity\"\n" +
		"          )\n" +
		"          go test . -tags 'cgo treesitter_c_parity' -run '^(TestOther|TestAdmissionSplitReplayRunListOnly|TestLast)$'\n"
	if err := os.WriteFile(ciPath, []byte(ci), 0o644); err != nil {
		t.Fatal(err)
	}

	// An unrelated certified-core C++ replay that installs a test
	// certificate, declared and listed with the exact parity tags, must
	// not satisfy a JavaScript witness: it is not bound to the witness
	// by a replay fixture.
	cppDir := filepath.Join(dir, "cpp-harness")
	if err := os.MkdirAll(cppDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cppReplay := "package cgoharness\n\nimport \"testing\"\n\nfunc TestCcoreCppConstevalAndSkippedBytesMatchPinnedC(t *testing.T) {}\n"
	if err := os.WriteFile(filepath.Join(cppDir, "cpp_replay_test.go"), []byte(cppReplay), 0o644); err != nil {
		t.Fatal(err)
	}
	cppCIPath := filepath.Join(dir, "ci-cpp.yml")
	cppCI := "          witnesses=(\n" +
		"            \"cpp-certified-core|TestCcoreCppConstevalAndSkippedBytesMatchPinnedC|cgo treesitter_c_parity\"\n" +
		"          )\n"
	if err := os.WriteFile(cppCIPath, []byte(cppCI), 0o644); err != nil {
		t.Fatal(err)
	}
	writeFixture := func(harnessDir, replayTest string) {
		edited, _ := routeEqualityDeterministicEdit([]byte("a; # ; b"))
		raw, err := json.Marshal(admissionCSplitFixtureManifest{Witnesses: []admissionCSplitFixture{{
			ID:           "admission-split-js-1",
			Language:     "javascript",
			Source:       "a; # ; b",
			EditedSource: string(edited),
			ReplayTest:   replayTest,
		}}})
		if err != nil {
			t.Fatal(err)
		}
		fixturePath := filepath.Join(harnessDir, filepath.FromSlash(admissionCSplitFixturePath))
		if err := os.MkdirAll(filepath.Dir(fixturePath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fixturePath, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFixture(dir, "TestAdmissionSplitReplay")
	writeFixture(cppDir, "TestCcoreCppConstevalAndSkippedBytesMatchPinnedC")
	// The same good replay listed with an extra certify tag must not
	// satisfy the exact-tags requirement.
	certCIPath := filepath.Join(dir, "ci-certify.yml")
	certCI := "          witnesses=(\n" +
		"            \"admission-split|TestAdmissionSplitReplay|cgo treesitter_c_parity gts_ccore_test_certify\"\n" +
		"          )\n"
	if err := os.WriteFile(certCIPath, []byte(certCI), 0o644); err != nil {
		t.Fatal(err)
	}

	// A replay that only mentions the fixture id (in a const the test
	// blanks) without calling the fixture loader must not pass.
	mentionDir := filepath.Join(dir, "mention-harness")
	if err := os.MkdirAll(mentionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mentionReplay := "package cgoharness\n\nimport \"testing\"\n\nconst admissionSplitFixtureID = \"admission-split-js-1\"\n\nfunc TestAdmissionSplitReplay(t *testing.T) { _ = admissionSplitFixtureID }\n\nfunc TestAdmissionSplitReplayRunListOnly(t *testing.T) {}\n"
	if err := os.WriteFile(filepath.Join(mentionDir, "mention_replay_test.go"), []byte(mentionReplay), 0o644); err != nil {
		t.Fatal(err)
	}
	mentionCIPath := filepath.Join(dir, "ci-mention.yml")
	mentionCI := "          witnesses=(\n" +
		"            \"admission-split|TestAdmissionSplitReplay|cgo treesitter_c_parity\"\n" +
		"          )\n"
	if err := os.WriteFile(mentionCIPath, []byte(mentionCI), 0o644); err != nil {
		t.Fatal(err)
	}
	writeFixture(mentionDir, "TestAdmissionSplitReplay")

	commentedCIPath := filepath.Join(dir, "ci-commented.yml")
	commentedCI := "          witnesses=(\n" +
		"            # \"admission-split|TestAdmissionSplitReplay|cgo treesitter_c_parity\"\n" +
		"          )\n"
	if err := os.WriteFile(commentedCIPath, []byte(commentedCI), 0o644); err != nil {
		t.Fatal(err)
	}

	good := admissionCSplitWitness{language: "javascript", source: "a; # ; b", fixtureID: "admission-split-js-1", cgoReplay: "TestAdmissionSplitReplay"}
	edit := func(f func(*admissionCSplitWitness)) admissionCSplitWitness { c := good; f(&c); return c }
	cases := []struct {
		name    string
		list    []admissionCSplitWitness
		dir     string // "" means dir
		ci      string // "" means ciPath
		wantSub string // "" means no problem
	}{
		{name: "empty list"},
		{name: "backed entry", list: []admissionCSplitWitness{good}},
		{name: "no replay named", list: []admissionCSplitWitness{edit(func(w *admissionCSplitWitness) { w.cgoReplay = "" })}, wantSub: "no cgo_harness replay test is named"},
		{name: "replay not declared", list: []admissionCSplitWitness{edit(func(w *admissionCSplitWitness) { w.cgoReplay = "TestAdmissionSplitReplayMissing" })}, wantSub: "declares func TestAdmissionSplitReplayMissing"},
		{name: "subtest name is not a top-level test", list: []admissionCSplitWitness{edit(func(w *admissionCSplitWitness) { w.cgoReplay = "TestAdmissionSplitReplay/sub" })}, wantSub: "declares func TestAdmissionSplitReplay/sub"},
		{name: "replay named only in a -run alternation", list: []admissionCSplitWitness{edit(func(w *admissionCSplitWitness) { w.cgoReplay = "TestAdmissionSplitReplayRunListOnly" })}, wantSub: "PASS-checked witness list"},
		{name: "unreadable workflow file", list: []admissionCSplitWitness{good}, ci: filepath.Join(dir, "absent-ci.yml"), wantSub: "absent-ci.yml"},
		{name: "language outside the curated set", list: []admissionCSplitWitness{edit(func(w *admissionCSplitWitness) { w.language = "cobol" })}, wantSub: "routeEqualityFuzzLanguages"},
		{name: "empty source", list: []admissionCSplitWitness{edit(func(w *admissionCSplitWitness) { w.source = "" })}, wantSub: "source is empty"},
		{name: "duplicate entry", list: []admissionCSplitWitness{good, good}, wantSub: "duplicate entry"},
		{name: "two entries share one replay", list: []admissionCSplitWitness{good, edit(func(w *admissionCSplitWitness) { w.source = "b; # ; c" })}, wantSub: "is already used by entry 0"},
		{name: "unreadable harness directory", list: []admissionCSplitWitness{good}, dir: filepath.Join(dir, "absent-harness"), wantSub: "absent-harness"},
		{name: "unrelated cpp replay is not bound by a fixture", list: []admissionCSplitWitness{{language: "javascript", source: "a; # ; b", fixtureID: "admission-split-js-1", cgoReplay: "TestCcoreCppConstevalAndSkippedBytesMatchPinnedC"}}, dir: cppDir, ci: cppCIPath, wantSub: "fixture"},
		{name: "replay listed with certify tag", list: []admissionCSplitWitness{good}, ci: certCIPath, wantSub: "PASS-checked witness list"},
		{name: "replay only mentions fixture id without calling fixture loader", list: []admissionCSplitWitness{good}, dir: mentionDir, ci: mentionCIPath, wantSub: "does not read fixture entry \"admission-split-js-1\""},
		{name: "replay only in commented witness entry", list: []admissionCSplitWitness{good}, ci: commentedCIPath, wantSub: "PASS-checked witness list"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			harnessDir, workflow := tc.dir, tc.ci
			if harnessDir == "" {
				harnessDir = dir
			}
			if workflow == "" {
				workflow = ciPath
			}
			problems := strings.Join(admissionCSplitWitnessListProblems(tc.list, harnessDir, workflow), "\n")
			if tc.wantSub == "" {
				if problems != "" {
					t.Fatalf("problems=%q, want none", problems)
				}
				return
			}
			if !strings.Contains(problems, tc.wantSub) {
				t.Fatalf("problems=%q, want one containing %q", problems, tc.wantSub)
			}
		})
	}

	list := []admissionCSplitWitness{good}
	if w, ok := admissionCSplitWitnessFor(list, "javascript", []byte("a; # ; b")); !ok || w.cgoReplay != good.cgoReplay {
		t.Fatalf("lookup of a listed input: ok=%t entry=%+v", ok, w)
	}
	if _, ok := admissionCSplitWitnessFor(list, "bash", []byte("a; # ; b")); ok {
		t.Fatal("lookup matched the same source under another language")
	}
	if _, ok := admissionCSplitWitnessFor(list, "javascript", []byte("a; # ; b ")); ok {
		t.Fatal("lookup matched a different source")
	}
	if _, ok := admissionCSplitWitnessFor(nil, "javascript", []byte("a; # ; b")); ok {
		t.Fatal("lookup matched in an empty list")
	}
}

// assertCoreServedInvariants checks the v1 invariants (docs/v1-design.md,
// invariant gate) on a parse that the certified core served:
//
//  1. the root covers the input, or the stop reason explains the gap;
//  2. an ERROR root implies HasError();
//  3. an incremental reparse after one deterministic edit equals a fresh
//     parse of the edited source, except for a split proved by a committed
//     or live pinned-C replay (D8).
//
// The caller has already established that Parse returned without a panic.
func assertCoreServedInvariants(t *testing.T, lp admissionRouteEqualityLanguage, src []byte, tree *gts.Tree) {
	t.Helper()
	assertBasicTreeInvariants(t, lp, src, tree)
	if tree.RootNode() == nil {
		return
	}

	// Snapshot the old error state before Edit mutates the old tree: it
	// selects which half of D8 applies to this step.
	oldRoot := tree.RootNode()
	oldErr := false
	if oldRoot != nil {
		oe, om := incrGateTreeStats(oldRoot)
		oldErr = oldRoot.HasError() || oe > 0 || om > 0
	}

	edited, edit := routeEqualityDeterministicEdit(src)
	tree.Edit(edit)
	incremental, err := lp.parser.ParseIncremental(edited, tree)
	if err != nil || incremental == nil {
		t.Fatalf("lang=%s incremental reparse: tree=%v err=%v (input=%s)", lp.name, incremental != nil, err, previewRouteEqualityInput(src))
	}
	defer incremental.Release()
	fresh, err := lp.parser.Parse(edited)
	if err != nil || fresh == nil {
		t.Fatalf("lang=%s fresh parse of edited source: tree=%v err=%v (input=%s)", lp.name, fresh != nil, err, previewRouteEqualityInput(src))
	}
	defer fresh.Release()

	// Each edited tree must pass the basic invariants on its own; neither
	// may borrow validity from the other.
	assertBasicTreeInvariants(t, lp, edited, incremental)
	assertBasicTreeInvariants(t, lp, edited, fresh)

	ir, fr := incremental.RootNode(), fresh.RootNode()
	facts := admissionEditedFacts{
		incrNilRoot:   ir == nil,
		freshNilRoot:  fr == nil,
		incrHasError:  ir != nil && ir.HasError(),
		freshHasError: fr != nil && fr.HasError(),
		divergence:    routeEqualityFirstDivergence(ir, fr, lp.lang, "root"),
	}
	facts.errReuse = incrGateErrReuseActive(lp.lang, incremental)
	witness, listed := admissionCSplitWitnessFor(admissionCSplitWitnesses, lp.name, src)
	facts.cSplitWitness = listed
	if ir != nil {
		facts.incrErrorRootWithoutHasError = ir.IsError() && !ir.HasError()
		ie, im := incrGateTreeStats(ir)
		facts.incrHasErrorNode = ie > 0 || im > 0
		facts.incrCoversOrStopExplains = int(ir.EndByte()) == len(edited) || coreStopExplainsGap(incremental)
		// Full span is judged against the edited length and the fresh
		// root's start (its padding), never StartByte()==0: C's root
		// starts at its padding (C/tree.c:55).
		if fr != nil {
			facts.incrFullSpan = int(ir.EndByte()) == len(edited) && ir.StartByte() == fr.StartByte()
		}
	}
	if fr != nil {
		facts.freshErrorRootWithoutHasError = fr.IsError() && !fr.HasError()
		facts.freshCoversOrStopExplains = int(fr.EndByte()) == len(edited) || coreStopExplainsGap(fresh)
	}
	// Check listed seeds too when the oracle is enabled. A failed live
	// comparison must never fall back to an earlier fixture's verdict.
	if bin := os.Getenv("GTS_ADMISSION_C_ORACLE"); bin != "" && facts.divergence != "" && facts.allowsErrorSplit(oldErr) {
		if err := replayAdmissionWithC(bin, lp, src, edit, fresh, incremental); err != nil {
			t.Fatalf("lang=%s edit %+v: %s (input=%s): %v", lp.name, edit, facts.divergence, previewRouteEqualityInput(src), err)
		}
		facts.cSplitWitness = true
		witness.cgoReplay = admissionLiveReplay
		if !listed && lp.name == "javascript" && string(src) == admissionLiveSplitSeed {
			t.Log("verified unlisted JavaScript seed against pinned C")
		}
	}
	invariantOnly, problem := admissionEditedTreeVerdict(oldErr, facts)
	if problem != "" {
		t.Fatalf("lang=%s edited-tree verdict after edit %+v: %s (input=%s)", lp.name, edit, problem, previewRouteEqualityInput(src))
	}
	if invariantOnly {
		// Witnessed D8 split: pinned C's incremental and fresh results differ
		// for this input, and the named cgo_harness replay holds the core to
		// both. This lane does not count the step as verified equality.
		t.Logf("lang=%s edit step differs from fresh as pinned C does (replay %s): %s (input=%s)", lp.name, witness.cgoReplay, facts.divergence, previewRouteEqualityInput(src))
	}
}

// coreStopExplainsGap reports whether the parse recorded a reason for ending
// before the end of the input.
func coreStopExplainsGap(tree *gts.Tree) bool {
	if tree.ParseStoppedEarly() || tree.ParseRuntime().Truncated {
		return true
	}
	switch tree.ParseStopReason() {
	case gts.ParseStopNone, gts.ParseStopAccepted:
		return false
	}
	return true
}

// routeEqualityDeterministicEdit inserts one byte, '0', at a position that
// depends only on the input, and returns the edited source with its edit.
func routeEqualityDeterministicEdit(src []byte) ([]byte, gts.InputEdit) {
	sum := 0
	for _, b := range src {
		sum += int(b)
	}
	pos := sum % (len(src) + 1)
	pointAt := func(b []byte, n int) gts.Point {
		var p gts.Point
		for _, c := range b[:n] {
			if c == '\n' {
				p.Row++
				p.Column = 0
			} else {
				p.Column++
			}
		}
		return p
	}
	start := pointAt(src, pos)
	edited := make([]byte, 0, len(src)+1)
	edited = append(edited, src[:pos]...)
	edited = append(edited, '0')
	edited = append(edited, src[pos:]...)
	return edited, gts.InputEdit{
		StartByte:   uint32(pos),
		OldEndByte:  uint32(pos),
		NewEndByte:  uint32(pos + 1),
		StartPoint:  start,
		OldEndPoint: start,
		NewEndPoint: pointAt(edited, pos+1),
	}
}

// seedAdmissionRouteEqualityCorpus seeds the corpus with the committed
// C-oracle witness manifest, the four canonical Go fixtures (trimmed below
// routeEqualityFuzzMaxInputBytes), one smoke snippet per curated language, an
// empty-source edge case, and pinned regression inputs.
func seedAdmissionRouteEqualityCorpus(f *testing.F, languages []admissionRouteEqualityLanguage) {
	f.Helper()

	langIndex := make(map[string]byte, len(languages))
	for i, lp := range languages {
		langIndex[lp.name] = byte(i)
	}

	// Empty source: Parse's documented nil-root edge case.
	f.Add([]byte{}, langIndex["go"])

	// One smoke snippet per curated language.
	for _, name := range routeEqualityFuzzLanguages {
		f.Add([]byte(grammars.ParseSmokeSample(name)), langIndex[name])
	}

	// The four canonical Go full-parse fixtures, heads trimmed below the
	// latency safety cap so every seed executes.
	fixtures, err := benchfixtures.LoadGoFullParseFixtures()
	if err != nil {
		f.Fatalf("load canonical Go fixtures: %v", err)
	}
	for _, lf := range fixtures {
		src := lf.Source
		if len(src) >= routeEqualityFuzzMaxInputBytes {
			src = append([]byte(nil), src[:routeEqualityFuzzMaxInputBytes-1]...)
		}
		f.Add(src, langIndex["go"])
	}

	// All 20 C-oracle adjudication witnesses (HTML, JavaScript, Swift).
	witnesses := loadRouteEqualityWitnesses(f)
	ids := make([]string, 0, len(witnesses))
	for id := range witnesses {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		w := witnesses[id]
		idx, ok := langIndex[w.Language]
		if !ok {
			f.Fatalf("witness %q language %q is outside the curated route-equality language set", id, w.Language)
		}
		f.Add([]byte(w.SourceUTF8), idx)
	}

	// Pinned regression witnesses across curated grammars.
	f.Add([]byte("function A(){A000000} # 0"), langIndex["javascript"])
	f.Add([]byte("a; # ; b"), langIndex["javascript"])
	f.Add([]byte("<html> & <body>Hello</body></html>"), langIndex["html"])
	f.Add([]byte("e \\ cho hi"), langIndex["bash"])
	f.Add([]byte(" 0%0>>"), langIndex["swift"])
	f.Add([]byte("0>>"), langIndex["swift"])
	f.Add([]byte("\na"), langIndex["javascript"])
	f.Add([]byte(" x; "), langIndex["javascript"])
	f.Add([]byte("000\"0A!A \"A\"=0:A0!)A\"0%0000"), langIndex["erlang"])
	f.Add([]byte("000\"0A!A \"A\"=0:A0!)A\"0%0000\n"), langIndex["erlang"])
	f.Add([]byte("0A"), langIndex["python"])
	f.Add([]byte("function A!0{A"), langIndex["javascript"])
	f.Add([]byte("0)0A"), langIndex["bash"])

	// Every listed pinned-C split witness is a seed, so the required seed
	// step runs it and fails when it stops diverging.
	requireAdmissionCSplitWitnessList(f)
	for _, w := range admissionCSplitWitnesses {
		f.Add([]byte(w.source), langIndex[w.language])
	}
	if os.Getenv("GTS_ADMISSION_C_ORACLE") != "" {
		f.Add([]byte(admissionLiveSplitSeed), langIndex["javascript"])
	}
}

// routeEqualityFirstDivergence walks two trees together in preorder and
// returns a description of the first mismatch in type, byte span, point span,
// field name, or flags -- or "" when every node agrees.
func routeEqualityFirstDivergence(a, b *gts.Node, lang *gts.Language, path string) string {
	if a == nil || b == nil {
		if a == nil && b == nil {
			return ""
		}
		return fmt.Sprintf("%s nil left=%t right=%t", path, a == nil, b == nil)
	}
	if a.Type(lang) != b.Type(lang) ||
		a.StartByte() != b.StartByte() ||
		a.EndByte() != b.EndByte() ||
		a.StartPoint() != b.StartPoint() ||
		a.EndPoint() != b.EndPoint() ||
		a.IsNamed() != b.IsNamed() ||
		a.IsExtra() != b.IsExtra() ||
		a.IsMissing() != b.IsMissing() ||
		a.IsError() != b.IsError() ||
		a.ChildCount() != b.ChildCount() {
		return fmt.Sprintf(
			"%s left=%s[%d:%d] named=%t extra=%t missing=%t error=%t children=%d right=%s[%d:%d] named=%t extra=%t missing=%t error=%t children=%d",
			path,
			a.Type(lang), a.StartByte(), a.EndByte(),
			a.IsNamed(), a.IsExtra(), a.IsMissing(), a.IsError(), a.ChildCount(),
			b.Type(lang), b.StartByte(), b.EndByte(),
			b.IsNamed(), b.IsExtra(), b.IsMissing(), b.IsError(), b.ChildCount(),
		)
	}
	if a.HasError() != b.HasError() {
		return fmt.Sprintf("%s has_error left=%t right=%t", path, a.HasError(), b.HasError())
	}
	for i := 0; i < a.ChildCount(); i++ {
		leftField := a.FieldNameForChild(i, lang)
		rightField := b.FieldNameForChild(i, lang)
		if leftField != rightField {
			return fmt.Sprintf("%s/%d field left=%q right=%q", path, i, leftField, rightField)
		}
		childPath := fmt.Sprintf("%s/%s[%d]", path, a.Child(i).Type(lang), i)
		if diff := routeEqualityFirstDivergence(a.Child(i), b.Child(i), lang, childPath); diff != "" {
			return diff
		}
	}
	return ""
}

// previewRouteEqualityInput renders a fuzz input as a bounded, safely quoted
// string for failure messages.
func previewRouteEqualityInput(src []byte) string {
	const maxPreviewBytes = 200
	if len(src) > maxPreviewBytes {
		src = src[:maxPreviewBytes]
	}
	return fmt.Sprintf("%q", src)
}
