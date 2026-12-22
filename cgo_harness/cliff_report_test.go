//go:build linux && cgo && treesitter_c_parity

package cgoharness

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

type cliffFixture struct {
	Name, Grammar, File, SHA256 string
}

var cliffFixtures = []cliffFixture{
	{"c_sharp", "c_sharp", "c_sharp_generated_32k.cs.gz", "b712fa3408c0d0c7d8ebd1c7919b47fe4a68281c0e61f5a7619a43004d6cdca9"},
	{"php", "php", "php_run-tests.php.gz", "f19d07587177c12822d604717f2474b91b57a7d7d3a4ca97227e824bc32a6084"},
	{"go", "go", "go_parser.go.gz", "ad0a0a8fce883ab86ec3d2bf1d8d8dcc1072534bff46ab26c0796795f7b3087a"},
	{"python", "python", "python_generated_32k.py.gz", "685ae2d152c1585e22fb875780b4831a5df6e162a0e5fdf55a3cd2dc7608d4f9"},
	{"elixir", "elixir", "elixir_generated_32k.ex.gz", "a8178ccc477384b9d71b6ab9df31fb12e306282abde68b7db1b5b32b494f76d8"},
	{"markdown", "markdown", "markdown_volumes.md.gz", "12f2cd6d66512b683ecd00d0b32cff41b70709068f691c063043e342c88ce193"},
	{"html", "html", "html_go_mem.html.gz", "561b50bca58e07455e993d68cf49281ed80df2150d09a38c77c906eabee36b7a"},
}

// cliffRoute is the shipped internal/ccore route on one fixture.
type cliffRoute struct {
	Route       string                      `json:"route"`
	TreeSource  string                      `json:"tree_source"`
	Accepted    bool                        `json:"accepted"`
	Stop        gts.ParseStopReason         `json:"stop"`
	HasError    bool                        `json:"has_error"`
	RootEnd     uint32                      `json:"root_end"`
	TreeSHA256  string                      `json:"tree_sha256"`
	MatchesC    bool                        `json:"matches_locked_c_tree"`
	Frontier    benchfixtures.CliffFrontier `json:"frontier"`
	Tokens      uint64                      `json:"tokens"`
	NewNodes    uint64                      `json:"new_nodes"`
	NSPerOp     int64                       `json:"ns_per_op"`
	AllocsPerOp float64                     `json:"allocs_per_op"`
	BPerOp      uint64                      `json:"b_per_op"`
	// GoC is the fresh-parse ratio to C through the CGo binding. The report's
	// Comparison also has the ratio to plain C.
	GoC      float64  `json:"go_c"`
	Failures []string `json:"failures,omitempty"`
}

type cliffC struct {
	PrimaryProcess          benchfixtures.CliffFrontier `json:"primary_process_frontier"`
	LexedTokens             uint64                      `json:"lexed_tokens"`
	MultiVersionLexedTokens uint64                      `json:"multi_version_lexed_tokens"`

	Frontier   benchfixtures.CliffFrontier `json:"frontier"`
	HasError   bool                        `json:"has_error"`
	RootEnd    uint32                      `json:"root_end"`
	TreeSHA256 string                      `json:"tree_sha256"`
	// NSPerOp and the allocation counts measure C through the CGo binding.
	NSPerOp     int64   `json:"ns_per_op"`
	AllocsPerOp float64 `json:"allocs_per_op"`
	BPerOp      uint64  `json:"b_per_op"`
}

// cliffReport is the JSON row for one fixture. SourceKind and Source name where
// the bytes come from (see cliffInput). Revision is the commit that
// actions/checkout measured: the main commit for a scheduled run, the merge
// commit for a pull request. Event is the workflow trigger. OnDefaultBranch
// says whether the run measured the default branch, which a manual run can
// choose. The workflow passes all three, so a copied report says whether it
// describes main. A local run passes none of them, and the report omits them.
type cliffReport struct {
	Fixture         string       `json:"fixture"`
	Grammar         string       `json:"grammar"`
	SourceKind      string       `json:"source_kind"`
	Source          string       `json:"source"`
	SHA256          string       `json:"sha256"`
	Bytes           int          `json:"bytes"`
	Revision        string       `json:"revision,omitempty"`
	Event           string       `json:"event,omitempty"`
	OnDefaultBranch *bool        `json:"on_default_branch,omitempty"`
	COracleCommit   string       `json:"c_oracle_commit"`
	TokenSource     string       `json:"token_source,omitempty"`
	Seeds           int          `json:"seeds"`
	MaxRSSKiB       int64        `json:"max_rss_kib"`
	C               cliffC       `json:"c"`
	Routes          []cliffRoute `json:"routes"`
	// Comparison times gotreesitter next to the CGo binding and plain C. A row
	// without one says in ComparisonError why the comparison stopped.
	Comparison      *runtimeComparison `json:"comparison,omitempty"`
	ComparisonError string             `json:"comparison_error,omitempty"`
}

// TestCliffReport is the report-only cliff detector of the performance gate in docs/v1-design.md.
// Run one fixture per process in the locked C-oracle Docker harness.
// Set GTS_CLIFF_TOKEN_SOURCE=registered to measure the grammar's registered source.
func TestCliffReport(t *testing.T) {
	selected := os.Getenv("GTS_CLIFF_LANGUAGE")
	if selected == "" {
		t.Skip("set GTS_CLIFF_LANGUAGE to one fixture name")
	}
	seeds := 20
	if raw := os.Getenv("GTS_CLIFF_SEEDS"); raw != "" {
		var err error
		seeds, err = strconv.Atoi(raw)
		if err != nil || seeds < 1 {
			t.Fatalf("invalid GTS_CLIFF_SEEDS %q", raw)
		}
	}
	var onDefaultBranch *bool
	if raw := os.Getenv("GTS_CLIFF_ON_DEFAULT_BRANCH"); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			t.Fatalf("invalid GTS_CLIFF_ON_DEFAULT_BRANCH %q", raw)
		}
		onDefaultBranch = &value
	}
	for _, fixture := range cliffInputs() {
		if fixture.Name != selected {
			continue
		}
		source := loadCliffInput(t, fixture)
		goEntry := grammars.DetectLanguageByName(fixture.Grammar)
		if goEntry == nil {
			t.Fatalf("Go grammar %q unavailable", fixture.Grammar)
		}
		goLanguage := goEntry.Language()
		if goLanguage == nil {
			t.Fatalf("Go grammar %q unavailable", fixture.Grammar)
		}
		cLanguage, err := COracleLanguage(fixture.Grammar)
		if err != nil {
			t.Fatalf("locked C grammar %q: %v", fixture.Grammar, err)
		}
		c := measureCliffC(t, cLanguage, source)
		row := cliffReport{
			Fixture: fixture.Name, Grammar: fixture.Grammar, SourceKind: string(fixture.Kind), Source: fixture.Source,
			SHA256: fixture.SHA256, Bytes: len(source), Revision: os.Getenv("GTS_CLIFF_REVISION"), Event: os.Getenv("GTS_CLIFF_EVENT"),
			OnDefaultBranch: onDefaultBranch, COracleCommit: COracleRuntimeCommit, Seeds: seeds, C: c,
		}
		parse := func(parser *gts.Parser) (*gts.Tree, error) { return parser.Parse(source) }
		var parseIncremental func(*gts.Parser, []byte, *gts.Tree) (*gts.Tree, error)
		switch row.TokenSource = os.Getenv("GTS_CLIFF_TOKEN_SOURCE"); row.TokenSource {
		case "":
		case "registered":
			if goEntry.TokenSourceFactory == nil {
				t.Fatalf("%s has no registered token source", fixture.Grammar)
			}
			parse = func(parser *gts.Parser) (*gts.Tree, error) {
				return parser.ParseWithTokenSource(source, goEntry.TokenSourceFactory(source, goLanguage))
			}
			parseIncremental = func(parser *gts.Parser, text []byte, old *gts.Tree) (*gts.Tree, error) {
				return parser.ParseIncrementalWithTokenSource(text, old, goEntry.TokenSourceFactory(text, goLanguage))
			}
		default:
			t.Fatalf("unknown GTS_CLIFF_TOKEN_SOURCE %q", row.TokenSource)
		}
		route := measureCliffGo(t, goLanguage, parse)
		route.MatchesC = route.TreeSHA256 == row.C.TreeSHA256
		route.Failures = benchfixtures.CliffFailures(route.Frontier, c.Frontier)
		row.Routes = []cliffRoute{route}
		// A failed comparison ends the subtest only, so the rest of the row survives.
		t.Run("runtimes", func(t *testing.T) {
			measureCliffTiming(failureRecorder{t, &row.ComparisonError}, &row, comparedInput{
				grammar: fixture.Grammar, goLanguage: goLanguage, cLanguage: cLanguage,
				source: source, highlights: goEntry.HighlightQuery, parse: parse, parseIncremental: parseIncremental,
			}, seeds)
		})
		var usage syscall.Rusage
		if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
			t.Fatal(err)
		}
		row.MaxRSSKiB = usage.Maxrss
		encoded, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Printf("CLIFF_JSON %s\n", encoded)
		if path := os.Getenv("GTS_CLIFF_REPORT_PATH"); path != "" {
			if err := os.WriteFile(path, append(encoded, '\n'), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for _, r := range row.Routes {
			for _, failure := range r.Failures {
				t.Errorf("%s %s: %s", fixture.Name, r.Route, failure)
			}
		}
		return
	}
	t.Fatalf("unknown GTS_CLIFF_LANGUAGE %q", selected)
}

// TestCliffReportMeasuresCertifiedJSON exercises the checked-in JSON fixture
// through the real report entry point against pinned C and internal/ccore.
func TestCliffReportMeasuresCertifiedJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.json")
	t.Setenv("GTS_CLIFF_LANGUAGE", "json_sample")
	t.Setenv("GTS_CLIFF_TOKEN_SOURCE", "")
	t.Setenv("GTS_CLIFF_SEEDS", "1")
	t.Setenv("GTS_CLIFF_REPORT_PATH", path)

	TestCliffReport(t)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var report cliffReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Routes) != 1 || report.Routes[0].Route != "ccore" || report.Routes[0].TreeSource != "ccore" {
		t.Fatalf("JSON report did not record ccore route: %+v", report.Routes)
	}
	route := report.Routes[0]
	if !route.Accepted || !route.MatchesC || !route.Frontier.Measured || route.Tokens == 0 || route.NewNodes <= 1 || route.NSPerOp <= 0 {
		t.Fatalf("incomplete ccore report: %+v", route)
	}
	if report.Comparison == nil || report.ComparisonError != "" {
		t.Fatalf("the report has no comparison: %q", report.ComparisonError)
	}
	for name, times := range map[string]runtimeTimes{
		"parse": report.Comparison.Parse, "edit": report.Comparison.Edit, "highlight query": report.Comparison.HighlightQuery,
	} {
		if times.GotreesitterNS <= 0 || times.CGoBindingNS <= 0 || times.PlainCNS <= 0 || times.OverCGoBinding <= 0 || times.OverPlainC <= 0 {
			t.Errorf("%s comparison is incomplete: %+v", name, times)
		}
	}
	if report.Comparison.HighlightMatches == 0 {
		t.Error("the compared highlight query matched nothing")
	}
	// The older fields keep their meaning: C through the CGo binding.
	if route.GoC != report.Comparison.Parse.OverCGoBinding || report.C.NSPerOp != report.Comparison.Parse.CGoBindingNS {
		t.Errorf("go_c %v and c.ns_per_op %d differ from the CGo binding comparison %+v", route.GoC, report.C.NSPerOp, report.Comparison.Parse)
	}
}

// stoppedTest ends its goroutine on a failure, as a test does, but does not fail.
type stoppedTest struct{ testing.TB }

func (stoppedTest) Fatal(...any)          { runtime.Goexit() }
func (stoppedTest) Fatalf(string, ...any) { runtime.Goexit() }

// A comparison that stops must say why and leave the rest of the row alone.
func TestFailedComparisonKeepsTheRow(t *testing.T) {
	goLanguage, cLanguage := ccoreLanguages(t, "json")
	source := []byte(`{"a": [1, 2, {"b": null}]}`)
	row := cliffReport{Routes: make([]cliffRoute, 1)}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		measureCliffTiming(failureRecorder{stoppedTest{t}, &row.ComparisonError}, &row, comparedInput{
			grammar: "json", goLanguage: goLanguage, cLanguage: cLanguage, source: source, highlights: "(no_such_node) @x",
			parse: func(parser *gts.Parser) (*gts.Tree, error) { return parser.Parse(source) },
		}, 1)
	}()
	<-stopped
	if row.Comparison != nil || !strings.Contains(row.ComparisonError, "no_such_node") {
		t.Errorf("the row has the comparison %+v and the error %q, want no comparison and an error about no_such_node", row.Comparison, row.ComparisonError)
	}
	if row.Routes[0].NSPerOp <= 0 || row.C.NSPerOp <= 0 {
		t.Errorf("the row lost its parse times: Go %d ns, C %d ns", row.Routes[0].NSPerOp, row.C.NSPerOp)
	}
}

func loadCliffSource(t testing.TB, fixture cliffFixture) []byte {
	t.Helper()
	sourcePath := filepath.Join("..", "internal", "benchfixtures", "testdata", "cliffs", fixture.File)
	archive, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	source, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(source)
	if got := hex.EncodeToString(digest[:]); got != fixture.SHA256 {
		t.Fatalf("fixture %s digest %s, want %s", fixture.Name, got, fixture.SHA256)
	}
	return source
}

func measureCliffC(t *testing.T, language *sitter.Language, source []byte) cliffC {
	t.Helper()
	parser := sitter.NewParser()
	defer parser.Close()
	if err := parser.SetLanguage(language); err != nil {
		t.Fatal(err)
	}
	var max, primary, multiPrimary, lexed, multiLexed uint64
	var invalid bool
	parser.SetLogger(func(kind sitter.LogType, line string) {
		if kind != sitter.LogTypeParse {
			return
		}
		if strings.HasPrefix(line, "lexed_lookahead sym:") {
			width := parser.LogStackVersionCount()
			if width == 0 {
				invalid = true
				return
			}
			lexed++
			if width > 1 {
				multiLexed++
			}
			return
		}
		if !strings.HasPrefix(line, "process version:") {
			return
		}
		_, suffix, ok := strings.Cut(line, "version_count:")
		if !ok {
			invalid = true
			return
		}
		field, _, _ := strings.Cut(suffix, ",")
		count, err := strconv.ParseUint(field, 10, 64)
		if err != nil || count == 0 {
			invalid = true
			return
		}
		if count > max {
			max = count
		}
		if strings.HasPrefix(line, "process version:0,") {
			primary++
			if count > 1 {
				multiPrimary++
			}
		}
	})
	tree := parser.Parse(source, nil)
	if tree == nil || tree.RootNode() == nil {
		t.Fatal("C oracle returned no root")
	}
	root := tree.RootNode()
	defer tree.Close()
	if invalid || primary == 0 || max == 0 || lexed == 0 {
		t.Fatalf("incomplete C fresh frontier: invalid=%t primary=%d max=%d tokens=%d", invalid, primary, max, lexed)
	}
	inspection, err := canonicalCTreeInspection(root)
	if err != nil {
		t.Fatal(err)
	}
	row := cliffC{
		Frontier:       benchfixtures.CliffFrontier{MaxLive: max, Measured: true, MultiShare: float64(multiLexed) / float64(lexed)},
		PrimaryProcess: benchfixtures.CliffFrontier{MaxLive: max, Measured: true, MultiShare: float64(multiPrimary) / float64(primary)},
		LexedTokens:    lexed, MultiVersionLexedTokens: multiLexed,
		HasError: root.HasError(), RootEnd: uint32(root.EndByte()), TreeSHA256: inspection.SHA256,
	}
	return row
}

func measureCliffGo(t *testing.T, language *gts.Language, parse func(*gts.Parser) (*gts.Tree, error)) cliffRoute {
	t.Helper()
	parser := gts.NewParser(language)
	_, freshBefore, _ := bind.RouteCounters()
	recordsBefore := bind.CreatedRecords()
	tree, err := parse(parser)
	if err != nil || tree == nil || tree.RootNode() == nil {
		t.Fatalf("Go ccore route returned no root: %v", err)
	}
	defer tree.Release()
	_, freshAfter, _ := bind.RouteCounters()
	if coreServed := freshAfter - freshBefore; coreServed != 1 {
		t.Fatalf("ccore route served %d fresh parses, want 1", coreServed)
	}
	recordsCreated := bind.CreatedRecords() - recordsBefore
	if recordsCreated <= 0 {
		t.Fatalf("ccore route reported %d created records, want > 0", recordsCreated)
	}
	rt := tree.ParseRuntime()
	root := tree.RootNode()
	inspection, err := benchfixtures.InspectGoTree(root, language)
	if err != nil {
		t.Fatal(err)
	}
	row := cliffRoute{
		Route: "ccore", TreeSource: "ccore", Accepted: rt.StopReason == gts.ParseStopAccepted,
		Stop: rt.StopReason, HasError: root.HasError(), RootEnd: root.EndByte(), TreeSHA256: inspection.SHA256,
		Tokens: rt.TokensConsumed, NewNodes: uint64(recordsCreated),
	}
	if rt.MaxStacksSeen == 0 || row.Tokens == 0 {
		t.Fatal("ccore route omitted its frontier counters")
	}
	if rt.SingleStackTokens+rt.MultiStackTokens != row.Tokens {
		t.Fatalf("ccore frontier counts do not cover %d tokens: %d single, %d multi",
			row.Tokens, rt.SingleStackTokens, rt.MultiStackTokens)
	}
	row.Frontier = benchfixtures.CliffFrontier{
		MaxLive:    uint64(rt.MaxStacksSeen),
		Measured:   true,
		MultiShare: float64(rt.MultiStackTokens) / float64(row.Tokens),
	}
	return row
}

// failureRecorder keeps the message of the failure that ends a test.
type failureRecorder struct {
	testing.TB
	message *string
}

func (r failureRecorder) Fatal(arguments ...any) {
	r.Helper()
	*r.message = strings.TrimSpace(fmt.Sprintln(arguments...))
	r.TB.Fatal(arguments...)
}

func (r failureRecorder) Fatalf(format string, arguments ...any) {
	r.Helper()
	*r.message = fmt.Sprintf(format, arguments...)
	r.TB.Fatalf(format, arguments...)
}

func measureCliffTiming(t testing.TB, row *cliffReport, input comparedInput, seeds int) {
	t.Helper()
	parse := input.parse
	_, freshBefore, _ := bind.RouteCounters()
	var goCalls int64
	input.parse = func(parser *gts.Parser) (*gts.Tree, error) {
		goCalls++
		return parse(parser)
	}
	random := rand.New(rand.NewSource(1))
	var comparison runtimeComparison
	work := compareRuntimes(t, input, func(name string, operation comparedOperation) {
		if name == "parse" {
			row.Routes[0].AllocsPerOp, row.Routes[0].BPerOp = cliffAllocations(operation[0])
			row.C.AllocsPerOp, row.C.BPerOp = cliffAllocations(operation[1])
		}
		times := timeRuntimes(random, seeds, operationsPerSample(operation), operation)
		switch name {
		case "parse":
			comparison.Parse = times[0]
			row.Routes[0].NSPerOp, row.C.NSPerOp = times[0].GotreesitterNS, times[0].CGoBindingNS
			row.Routes[0].GoC = times[0].OverCGoBinding
			if _, freshAfter, _ := bind.RouteCounters(); freshAfter-freshBefore != goCalls {
				t.Fatalf("measured %d fresh ccore parses, want %d", freshAfter-freshBefore, goCalls)
			}
		case "keystroke":
			comparison.Edit, comparison.HighlightQuery = times[0], times[1]
		}
	})
	comparison.EditAt = work.editAt
	comparison.HighlightMatches, comparison.HighlightCaptures = work.matches, work.captures
	row.Comparison = &comparison
}

// cliffAllocations returns the Go heap allocations and bytes of one operation.
func cliffAllocations(run func(count int) []time.Duration) (allocs float64, bytes uint64) {
	allocs = testing.AllocsPerRun(1, func() { run(1) })
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	run(3)
	runtime.ReadMemStats(&after)
	return allocs, (after.TotalAlloc - before.TotalAlloc) / 3
}

func TestCliffCSuccessfulLexFrontier(t *testing.T) {
	ruby := []byte("message = <<~TEXT\n  hello #{name}\nTEXT\nputs message\n")
	cs, _, err := benchfixtures.GeneratedSource("c_sharp", 32<<10)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name         string
		src          []byte
		total, multi uint64
	}{{"c_sharp", cs, 10700, 382}, {"ruby", ruby, 15, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			language, err := ParityCLanguage(tc.name)
			if err != nil {
				t.Fatal(err)
			}
			row := measureCliffC(t, language, tc.src)
			if row.HasError || row.RootEnd != uint32(len(tc.src)) || !row.Frontier.Measured || row.LexedTokens != tc.total || row.MultiVersionLexedTokens != tc.multi || row.PrimaryProcess.MultiShare != 0 {
				t.Fatalf("C fresh frontier: %+v", row)
			}
		})
	}
}
