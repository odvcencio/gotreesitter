package main

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore/bind"
)

func parseTestTree(t *testing.T, source string) (*gotreesitter.Tree, *gotreesitter.Language) {
	t.Helper()
	entry := grammars.DetectLanguageByName("go")
	if entry == nil {
		t.Skip("Go is not included in this grammar subset")
	}
	lang := entry.Language()
	parser := gotreesitter.NewParser(lang)
	tree, err := parser.ParseUTF16(utf16.Encode([]rune(source)))
	if err != nil {
		t.Fatalf("parse test source: %v", err)
	}
	t.Cleanup(tree.Release)
	return tree, lang
}

func countTreeNodes(node *gotreesitter.Node) int {
	if node == nil {
		return 0
	}
	count := 1
	for i := 0; i < node.ChildCount(); i++ {
		count += countTreeNodes(node.Child(i))
	}
	return count
}

func countJSONNodes(node *jsonNode) int {
	if node == nil {
		return 0
	}
	count := 1
	for _, child := range node.Children {
		count += countJSONNodes(child)
	}
	return count
}

func TestBuildJSONTreeMarksOnlyOmittedNodesAsTruncated(t *testing.T) {
	tree, lang := parseTestTree(t, "package p\n\nfunc f() { println(1) }\n")
	root := tree.RootNode()
	nodeCount := countTreeNodes(root)
	if nodeCount < 2 {
		t.Fatalf("test tree has only %d node(s)", nodeCount)
	}

	exact, truncated := buildJSONTree(tree, lang, root, nodeCount)
	if truncated || exact.Truncated {
		t.Fatal("tree that exactly fits the node limit was marked truncated")
	}
	if got := countJSONNodes(exact); got != nodeCount {
		t.Fatalf("exact tree contains %d nodes, want %d", got, nodeCount)
	}

	over, truncated := buildJSONTree(tree, lang, root, nodeCount-1)
	if !truncated || !over.Truncated {
		t.Fatal("tree with an omitted node was not marked truncated")
	}
	if got := countJSONNodes(over); got != nodeCount-1 {
		t.Fatalf("truncated tree contains %d nodes, want %d", got, nodeCount-1)
	}
}

func TestBuildJSONParseResultHandlesEmptyTree(t *testing.T) {
	tree, lang := parseTestTree(t, "package p\n")
	result, err := buildJSONParseResult(tree, lang, nil, maxTreeNodes)
	if err != nil {
		t.Fatalf("build empty parse result: %v", err)
	}
	if result.SExpr != "" || result.HasError || result.Tree != "null" {
		t.Fatalf("empty parse result = %+v, want empty S-expression, no error, and null tree", result)
	}
}

// TestDocumentListsAndHighlightRange: a result can leave out its lists, and an editor can ask for
// the highlights of the visible text only. They are those of the whole document, cut at both ends.
func TestDocumentListsAndHighlightRange(t *testing.T) {
	const source = "package p\n\nfunc é() { fé(\"😀\") }\n"
	tree, lang := parseTestTree(t, source)
	loaded := runtimeLanguage{language: lang}
	var err error
	if loaded.highlighter, err = loaded.newHighlighter(`(identifier) @variable (interpreted_string_literal) @string`); err != nil {
		t.Fatal(err)
	}
	if loaded.tagger, err = loaded.newTagger(`(function_declaration name: (identifier) @name) @definition.function`); err != nil {
		t.Fatal(err)
	}
	document := &runtimeDocument{runtime: loaded, source: units(source), tree: tree, revision: 1}

	all := document.analysis(false, nil, analysisLists{highlights: true, tags: true})
	if len(all.Highlights) != 3 || len(all.Tags) != 1 {
		t.Fatalf("the whole document has highlights %v and tags %v, want 3 and 1", all.Highlights, all.Tags)
	}
	want := all
	want.Highlights, want.Tags = []jsonHighlight{}, []jsonTag{} // empty lists, not null
	if got := document.analysis(false, nil, analysisLists{}); !reflect.DeepEqual(got, want) {
		t.Errorf("without lists: got %+v, want %+v", got, want)
	}

	const line = 11 // all three highlights are in the line that starts here
	for start := uint32(0); start <= 33; start++ {
		for end := uint32(0); end <= 33; end++ {
			from, to := start, end
			if from == 27 { // the range includes both halves of the emoji
				from = 26
			}
			if to == 27 {
				to = 28
			}
			want := []jsonHighlight{}
			for _, h := range all.Highlights {
				h.Start16, h.End16 = max(h.Start16, from), min(h.End16, to)
				h.StartPoint.Column, h.EndPoint.Column = h.Start16-line, h.End16-line
				if start < end && h.Start16 < h.End16 {
					want = append(want, h)
				}
			}
			if got := document.highlightRange(start, end); !got.OK || !reflect.DeepEqual(got.Highlights, want) {
				t.Fatalf("range %d to %d: got %+v, want %+v", start, end, got.Highlights, want)
			}
		}
	}
}

func TestRuntimeBoundaryNilInputsStaySafe(t *testing.T) {
	if start16, end16 := spans16(nil, 7, 19); start16 != 7 || end16 != 19 {
		t.Fatalf("nil-tree UTF-16 fallback = (%d, %d), want (7, 19)", start16, end16)
	}

	if matches, truncated := executeQueryJSON(nil, nil, nil, maxQueryMatches); len(matches) != 0 || truncated {
		t.Fatalf("nil-input query = (%d matches, truncated=%v), want no matches and no truncation", len(matches), truncated)
	}
}

func TestExecuteQueryJSONHandlesEmptyRoot(t *testing.T) {
	entry := grammars.DetectLanguageByName("go")
	if entry == nil {
		t.Skip("Go is not included in this grammar subset")
	}
	lang := entry.Language()
	query, err := gotreesitter.NewQuery(`(identifier) @id`, lang)
	if err != nil {
		t.Fatalf("compile query: %v", err)
	}
	tree, err := gotreesitter.NewParser(lang).Parse([]byte("package p"))
	if err != nil {
		t.Fatal(err)
	}
	tree.Release() // a released tree has no root

	matches, truncated := executeQueryJSON(query, tree, lang, maxQueryMatches)
	if len(matches) != 0 || truncated {
		t.Fatalf("empty-root query = (%d matches, truncated=%v), want no matches and no truncation", len(matches), truncated)
	}
}

// TestExecuteQueryJSONReportsOffsetAdjustedRange proves executeQueryJSON
// reads the capture range accessors, so a query with a #offset! directive
// reports the adjusted range in Start/End, not the captured node's own
// unmodified range.
func TestExecuteQueryJSONReportsOffsetAdjustedRange(t *testing.T) {
	source := "package p\n\nfunc main() {}\n"
	tree, lang := parseTestTree(t, source)

	query, err := gotreesitter.NewQuery(`
((function_declaration name: (identifier) @id)
  (#offset! @id 0 1 0 -1))
`, lang)
	if err != nil {
		t.Fatalf("compile query: %v", err)
	}

	matches, truncated := executeQueryJSON(query, tree, lang, maxQueryMatches)
	if truncated {
		t.Fatal("query unexpectedly reported truncation")
	}
	if len(matches) != 1 || len(matches[0].Captures) != 1 {
		t.Fatalf("matches: got %+v, want exactly one match with one capture", matches)
	}
	capture := matches[0].Captures[0]

	// The identifier node itself still spans "main" (4 bytes); #offset!
	// shrinks the reported range by one byte at each end, to "ai".
	nameStart := uint32(strings.Index(source, "main"))
	wantStart, wantEnd := nameStart+1, nameStart+uint32(len("main"))-1
	if capture.Start != wantStart || capture.End != wantEnd {
		t.Fatalf("Start/End: got [%d,%d), want [%d,%d)", capture.Start, capture.End, wantStart, wantEnd)
	}
	if got, want := capture.Text, "ai"; got != want {
		t.Fatalf("Text: got %q, want %q", got, want)
	}
}

func goIdentifiersSource(variableCount int) string {
	var source strings.Builder
	source.WriteString("package p\n\nvar (\n")
	for i := 0; i < variableCount; i++ {
		fmt.Fprintf(&source, "v%03d int\n", i)
	}
	source.WriteString(")\n")
	return source.String()
}

func TestExecuteQueryJSONCapsWorkAndReportsTruncation(t *testing.T) {
	tests := []struct {
		name          string
		variableCount int
		wantTruncated bool
	}{
		{name: "exactly at cap", variableCount: maxQueryMatches, wantTruncated: false},
		{name: "one over cap", variableCount: maxQueryMatches + 1, wantTruncated: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			tree, lang := parseTestTree(t, goIdentifiersSource(test.variableCount))
			query, err := gotreesitter.NewQuery(`(identifier) @id`, lang)
			if err != nil {
				t.Fatalf("compile query: %v", err)
			}

			matches, truncated := executeQueryJSON(query, tree, lang, maxQueryMatches)
			if len(matches) != maxQueryMatches {
				t.Fatalf("got %d matches, want %d", len(matches), maxQueryMatches)
			}
			if truncated != test.wantTruncated {
				t.Fatalf("truncated = %v, want %v", truncated, test.wantTruncated)
			}
		})
	}
}

// The bridge parses fresh and then incrementally over UTF-16, and the incremental
// tree must equal a fresh parse of the edited source. The initial parse is served
// fresh and the edited parse is served incrementally.
func TestRuntimeLanguageIncrementalUTF16MatchesFresh(t *testing.T) {
	entry := grammars.DetectLanguageByName("c")
	if entry == nil {
		t.Skip("C is not included in this grammar subset")
	}
	loaded := runtimeLanguage{language: entry.Language()}
	newParser := func() *gotreesitter.Parser {
		return gotreesitter.NewParser(loaded.language)
	}
	parser := newParser()
	oldSource := units("char *s = \"gotreesitter\";\nint alpha = 1;\nint beta = 2;\nchar *t = \"untouched\";\n")
	newSource := units("char *s = \"treesitter\";\nint alpha = 1;\nint beta = 2;\nchar *t = \"untouched\";\n")
	counts0 := snapshotBridgeCoreCounts()
	oldTree, err := loaded.parseUTF16Units(parser, oldSource, nil)
	if err != nil {
		t.Fatalf("parse old source: %v", err)
	}
	if oldTree == nil {
		t.Fatal("parse old source returned no tree")
	}
	defer oldTree.Release()

	edit, changed := utf16EditBetween(oldSource, newSource)
	if !changed || !oldTree.EditUTF16(edit, newSource) {
		t.Fatalf("apply UTF-16 edit: changed=%v edit=%+v", changed, edit)
	}
	counts1 := snapshotBridgeCoreCounts()
	newTree, err := loaded.parseUTF16Units(parser, newSource, oldTree)
	if err != nil {
		t.Fatalf("incremental parse: %v", err)
	}
	if newTree == nil {
		t.Fatal("incremental parse returned no tree")
	}
	defer newTree.Release()
	counts2 := snapshotBridgeCoreCounts()
	if newTree.RootNode() == nil || newTree.RootNode().HasError() {
		t.Fatalf("incremental parse returned invalid tree: %v", newTree.RootNode())
	}
	// The initial parse must increase the fresh total alone, the edited parse the
	// incremental total alone.
	if verdict := bridgeCounterVerdict(counts0, counts1); verdict != "fresh" {
		t.Fatalf("core verdict for initial parse = %q (%+v -> %+v), want fresh alone", verdict, counts0, counts1)
	}
	if problem := initialFreshDeltaProblem(counts0, counts1); problem != "" {
		t.Fatalf("%s (%+v -> %+v)", problem, counts0, counts1)
	}
	if verdict := bridgeCounterVerdict(counts1, counts2); verdict != "incremental" || counts2.Incremental-counts1.Incremental != 1 {
		t.Fatalf("core verdict for edited parse = %q (%+v -> %+v), want one incremental parse; core incr fallbacks=%v", verdict, counts1, counts2, bind.IncrFallbacks())
	}
	fresh, err := loaded.parseUTF16Units(newParser(), newSource, nil)
	if err != nil {
		t.Fatalf("fresh parse: %v", err)
	}
	defer fresh.Release()
	gotJSON, gotTruncated := buildJSONTree(newTree, loaded.language, newTree.RootNode(), maxTreeNodes)
	wantJSON, wantTruncated := buildJSONTree(fresh, loaded.language, fresh.RootNode(), maxTreeNodes)
	if gotTruncated || wantTruncated || !reflect.DeepEqual(gotJSON, wantJSON) {
		t.Fatalf("incremental UTF-16 tree differs from fresh: got=%+v want=%+v", gotJSON, wantJSON)
	}
}

// bridgeCoreCounts returns the numbers of requests the certified core
// served fresh, served incrementally, and declined, since the process
// started. The three totals are kept separate: a fresh second parse must
// never be indistinguishable from incremental service.
func bridgeCoreCounts() (fresh, incremental, declined int64) {
	d, f, i := bind.RouteCounters()
	for _, v := range d {
		declined += v
	}
	return f, i, declined
}

type bridgeCoreCountSnapshot struct {
	Fresh       int64
	Incremental int64
	Declined    int64
}

func snapshotBridgeCoreCounts() bridgeCoreCountSnapshot {
	fresh, incremental, declined := bridgeCoreCounts()
	return bridgeCoreCountSnapshot{Fresh: fresh, Incremental: incremental, Declined: declined}
}

// initialFreshDeltaProblem reports a problem unless exactly one fresh
// parse was served between the snapshots. The verdict helper alone
// accepts any positive fresh delta, so the initial parse needs this
// exact-count check in addition to its verdict.
func initialFreshDeltaProblem(before, after bridgeCoreCountSnapshot) string {
	if d := after.Fresh - before.Fresh; d != 1 {
		return fmt.Sprintf("initial parse fresh delta = %d, want exactly 1", d)
	}
	return ""
}

// bridgeCounterVerdict classifies how the core counters moved between two
// snapshots: exactly one total increasing reads as that route ("fresh",
// "incremental", or "declined"); no movement is "none" and any other
// combination is "mixed".
func bridgeCounterVerdict(before, after bridgeCoreCountSnapshot) string {
	freshDelta := after.Fresh - before.Fresh
	incrDelta := after.Incremental - before.Incremental
	declineDelta := after.Declined - before.Declined
	switch {
	case freshDelta > 0 && incrDelta == 0 && declineDelta == 0:
		return "fresh"
	case incrDelta > 0 && freshDelta == 0 && declineDelta == 0:
		return "incremental"
	case declineDelta > 0 && freshDelta == 0 && incrDelta == 0:
		return "declined"
	case freshDelta == 0 && incrDelta == 0 && declineDelta == 0:
		return "none"
	default:
		return "mixed"
	}
}

// TestBridgeIncrementalCounterVerdict feeds fabricated counter deltas to
// the verdict helper: a fresh-only delta, a valid incremental delta, a
// decline, no movement, and a mixed movement must each classify correctly.
func TestBridgeIncrementalCounterVerdict(t *testing.T) {
	before := bridgeCoreCountSnapshot{Fresh: 10, Incremental: 20, Declined: 3}
	tests := []struct {
		name  string
		after bridgeCoreCountSnapshot
		want  string
	}{
		{name: "fresh only", after: bridgeCoreCountSnapshot{Fresh: 11, Incremental: 20, Declined: 3}, want: "fresh"},
		{name: "incremental", after: bridgeCoreCountSnapshot{Fresh: 10, Incremental: 21, Declined: 3}, want: "incremental"},
		{name: "declined", after: bridgeCoreCountSnapshot{Fresh: 10, Incremental: 20, Declined: 4}, want: "declined"},
		{name: "none", after: before, want: "none"},
		{name: "mixed fresh and incremental", after: bridgeCoreCountSnapshot{Fresh: 11, Incremental: 21, Declined: 3}, want: "mixed"},
		{name: "mixed incremental and decline", after: bridgeCoreCountSnapshot{Fresh: 10, Incremental: 21, Declined: 4}, want: "mixed"},
	}
	for _, test := range tests {
		if got := bridgeCounterVerdict(before, test.after); got != test.want {
			t.Errorf("%s: verdict = %q, want %q", test.name, got, test.want)
		}
	}
}

// TestBridgeRejectsStoppedTree proves the central postparse check in
// parseUTF16Units turns a parser safety stop (iteration limit, injected via
// the parser argument) into an error carrying the exact stop reason, instead
// of publishing the partial tree. Valid source and ordinary recoverable
// syntax errors (a completed parse whose root has an ERROR node) still
// return their trees.
func TestBridgeRejectsStoppedTree(t *testing.T) {
	source := "package p\nvar x = 1\n"

	entry := grammars.DetectLanguageByName("go")
	if entry == nil {
		t.Skip("Go is not included in this grammar subset")
	}
	loaded := runtimeLanguage{language: entry.Language()}

	stoppedParser := gotreesitter.NewParser(loaded.language)
	stoppedParser.SetParseWorkLimits(gotreesitter.ParseWorkLimits{IterationLimit: 1})
	tree, err := loaded.parseUTF16Units(stoppedParser, units(source), nil)
	if tree != nil {
		tree.Release()
	}
	var stoppedErr *gotreesitter.ParseStoppedEarlyError
	if !errors.As(err, &stoppedErr) {
		t.Fatalf("stopped DFA parse: err=%v, want ParseStoppedEarlyError", err)
	}
	if stoppedErr.Reason != gotreesitter.ParseStopIterationLimit {
		t.Fatalf("stopped DFA parse reason = %q, want %q", stoppedErr.Reason, gotreesitter.ParseStopIterationLimit)
	}
	if tree != nil {
		t.Fatal("stopped DFA parse returned a published tree, want nil")
	}

	// Valid source parses normally.
	validTree, err := loaded.parseUTF16Units(gotreesitter.NewParser(loaded.language), units(source), nil)
	if err != nil {
		t.Fatalf("valid parse: %v", err)
	}
	if validTree == nil || validTree.ParseStoppedEarly() || validTree.RootNode() == nil || validTree.RootNode().HasError() {
		t.Fatalf("valid parse tree = %v, want a completed tree without error", validTree)
	}
	validTree.Release()

	// An ordinary syntax error is a completed parse: tree, no error.
	badTree, err := loaded.parseUTF16Units(gotreesitter.NewParser(loaded.language), units("package p\nvar x = \n"), nil)
	if err != nil {
		t.Fatalf("syntax-error parse: %v", err)
	}
	if badTree == nil || badTree.ParseStoppedEarly() {
		t.Fatalf("syntax-error parse tree = %v, want a completed tree", badTree)
	}
	if badTree.RootNode() == nil || !badTree.RootNode().HasError() {
		badTree.Release()
		t.Fatal("syntax-error parse root does not report an error")
	}
	badTree.Release()
}

// TestBridgeAcceptsYAMLAcceptedPrefix proves a completed C-parity parse
// whose root ends before EOF (accepted_prefix, e.g. ordinary incomplete
// YAML) is published as a completed error tree, not rejected as a safety
// stop. Real stops (iteration limit) stay rejected in
// TestBridgeRejectsStoppedTree.
func TestBridgeAcceptsYAMLAcceptedPrefix(t *testing.T) {
	entry := grammars.DetectLanguageByName("yaml")
	if entry == nil {
		t.Skip("YAML is not included in this grammar subset")
	}
	loaded := runtimeLanguage{language: entry.Language()}
	tree, err := loaded.parseUTF16Units(nil, units("name: [\n"), nil)
	if err != nil {
		t.Fatalf("accepted_prefix parse: err=%v, want a completed tree", err)
	}
	if tree == nil {
		t.Fatal("accepted_prefix parse returned no tree")
	}
	defer tree.Release()
	if tree.RootNode() == nil || !tree.RootNode().HasError() {
		t.Fatalf("accepted_prefix tree root = %v, want a completed error tree", tree.RootNode())
	}
	if got := tree.ParseStopReason(); got != gotreesitter.ParseStopAcceptedPrefix {
		t.Fatalf("accepted_prefix parse stop reason = %q, want %q", got, gotreesitter.ParseStopAcceptedPrefix)
	}
}

// TestHighlightStrictAcceptedPrefixFallback proves the stateless highlight
// path returns ranges for a completed accepted_prefix parse instead of
// failing with its stop reason.
func TestHighlightStrictAcceptedPrefixFallback(t *testing.T) {
	entry := grammars.DetectLanguageByName("yaml")
	if entry == nil {
		t.Skip("YAML is not included in this grammar subset")
	}
	loaded := runtimeLanguage{language: entry.Language()}
	hl, err := loaded.newHighlighter(`(string_scalar) @string`)
	if err != nil {
		t.Fatalf("create YAML highlighter: %v", err)
	}
	ranges, tree, err := highlightStrictWithAcceptedPrefixFallback(hl, []byte("name: [\n"))
	if tree != nil {
		defer tree.Release()
	}
	if err != nil {
		t.Fatalf("accepted_prefix highlight: err=%v, want ranges", err)
	}
	if len(ranges) == 0 {
		t.Fatal("accepted_prefix highlight returned no ranges")
	}
}

// TestHighlightWithFallback pins the strict/fallback decision: only an
// accepted_prefix stop falls back; a real safety stop is returned as-is
// with no fallback call, and success passes through untouched.
func TestHighlightWithFallback(t *testing.T) {
	src := []byte("name: [\n")
	fallbackRanges := []gotreesitter.HighlightRange{{StartByte: 0, EndByte: 4, Capture: "fallback"}}

	t.Run("iteration limit stop does not fall back", func(t *testing.T) {
		stopErr := &gotreesitter.ParseStoppedEarlyError{Reason: gotreesitter.ParseStopIterationLimit}
		fallbackCalls := 0
		var strictSrc []byte
		strict := func(source []byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error) {
			strictSrc = source
			return nil, nil, stopErr
		}
		fallback := func(source []byte) []gotreesitter.HighlightRange {
			fallbackCalls++
			return fallbackRanges
		}
		ranges, tree, err := highlightWithFallback(strict, fallback, src)
		if err != stopErr {
			t.Fatalf("err = %v, want the strict stop error %v", err, stopErr)
		}
		if tree != nil {
			t.Fatalf("tree = %v, want nil", tree)
		}
		if ranges != nil {
			t.Fatalf("ranges = %v, want nil", ranges)
		}
		if fallbackCalls != 0 {
			t.Fatalf("fallback calls = %d, want 0 for a real safety stop", fallbackCalls)
		}
		if string(strictSrc) != string(src) {
			t.Fatalf("strict src = %q, want %q", strictSrc, src)
		}
	})

	t.Run("accepted prefix falls back once", func(t *testing.T) {
		strict := func(source []byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error) {
			return nil, nil, &gotreesitter.ParseStoppedEarlyError{Reason: gotreesitter.ParseStopAcceptedPrefix}
		}
		fallbackCalls := 0
		var fallbackSrc []byte
		fallback := func(source []byte) []gotreesitter.HighlightRange {
			fallbackCalls++
			fallbackSrc = source
			return fallbackRanges
		}
		ranges, tree, err := highlightWithFallback(strict, fallback, src)
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if tree != nil {
			t.Fatalf("tree = %v, want nil", tree)
		}
		if !reflect.DeepEqual(ranges, fallbackRanges) {
			t.Fatalf("ranges = %v, want fallback ranges %v", ranges, fallbackRanges)
		}
		if fallbackCalls != 1 {
			t.Fatalf("fallback calls = %d, want exactly 1", fallbackCalls)
		}
		if string(fallbackSrc) != string(src) {
			t.Fatalf("fallback src = %q, want %q", fallbackSrc, src)
		}
	})

	t.Run("success passes through", func(t *testing.T) {
		strictRanges := []gotreesitter.HighlightRange{{StartByte: 1, EndByte: 2, Capture: "strict"}}
		strict := func(source []byte) ([]gotreesitter.HighlightRange, *gotreesitter.Tree, error) {
			return strictRanges, nil, nil
		}
		fallback := func(source []byte) []gotreesitter.HighlightRange {
			t.Fatal("fallback must not be called on success")
			return nil
		}
		ranges, tree, err := highlightWithFallback(strict, fallback, src)
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if tree != nil {
			t.Fatalf("tree = %v, want nil", tree)
		}
		if !reflect.DeepEqual(ranges, strictRanges) {
			t.Fatalf("ranges = %v, want strict ranges %v", ranges, strictRanges)
		}
	})
}

// TestInitialFreshDeltaExactlyOne guards the exact-count assertion for
// the initial parse: a fresh delta of 2 must be reported, not accepted
// as the verdict-only "fresh" classification allows.
func TestInitialFreshDeltaExactlyOne(t *testing.T) {
	tests := []struct {
		name   string
		before bridgeCoreCountSnapshot
		after  bridgeCoreCountSnapshot
		want   string // substring of the problem; "" means no problem
	}{
		{name: "exactly one fresh", before: bridgeCoreCountSnapshot{Fresh: 0}, after: bridgeCoreCountSnapshot{Fresh: 1}, want: ""},
		{name: "two fresh", before: bridgeCoreCountSnapshot{Fresh: 0}, after: bridgeCoreCountSnapshot{Fresh: 2}, want: "initial parse fresh delta = 2, want exactly 1"},
		{name: "no fresh", before: bridgeCoreCountSnapshot{Fresh: 3}, after: bridgeCoreCountSnapshot{Fresh: 3}, want: "initial parse fresh delta = 0, want exactly 1"},
		{name: "fresh goes backwards", before: bridgeCoreCountSnapshot{Fresh: 5}, after: bridgeCoreCountSnapshot{Fresh: 4}, want: "initial parse fresh delta = -1, want exactly 1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			problem := initialFreshDeltaProblem(tc.before, tc.after)
			if tc.want == "" {
				if problem != "" {
					t.Fatalf("problem = %q, want none", problem)
				}
				return
			}
			if !strings.Contains(problem, tc.want) {
				t.Fatalf("problem = %q, want one containing %q", problem, tc.want)
			}
		})
	}
}
