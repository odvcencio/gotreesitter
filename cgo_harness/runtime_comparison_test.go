//go:build linux && cgo && treesitter_c_parity

package cgoharness

import (
	"fmt"
	"math/rand"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	"github.com/odvcencio/gotreesitter/internal/benchorder"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// runtimeTimes holds the median time of one operation in each of three runtimes.
// A ratio is gotreesitter's time divided by the other runtime's time, so a ratio
// below 1 means that gotreesitter is faster.
type runtimeTimes struct {
	GotreesitterNS int64   `json:"gotreesitter_ns"`
	CGoBindingNS   int64   `json:"cgo_binding_ns"`
	PlainCNS       int64   `json:"plain_c_ns"`
	OverCGoBinding float64 `json:"over_cgo_binding"`
	OverPlainC     float64 `json:"over_plain_c"`
}

// runtimeComparison compares gotreesitter with the C runtime, both through the
// official CGo binding and in a C program (see plainC).
type runtimeComparison struct {
	// Parse is a fresh parse of the whole fixture and the release of its tree.
	Parse runtimeTimes `json:"parse"`
	// Edit and HighlightQuery are the halves of a keystroke (see compareRuntimes).
	// Edit is a one-byte replacement at EditAt, the reparse, and the release of the
	// old tree. HighlightQuery is the first run of the grammar's highlight query,
	// without its text predicates, over the new tree.
	Edit              runtimeTimes `json:"edit"`
	EditAt            int          `json:"edit_at"`
	HighlightQuery    runtimeTimes `json:"highlight_query"`
	HighlightMatches  int          `json:"highlight_matches"`
	HighlightCaptures int          `json:"highlight_captures"`
}

// comparedOperation is one operation in gotreesitter, through the CGo binding
// and in plain C, in the order of comparedRuntimes. Each function runs the
// operation count times and returns the total time of each part of it: a parse
// has one part, a keystroke has two.
type comparedOperation [3]func(count int) []time.Duration

var comparedRuntimes = [3]string{"gotreesitter", "cgo-binding", "plain-c"}

func total(parts []time.Duration) (sum time.Duration) {
	for _, part := range parts {
		sum += part
	}
	return sum
}

// minSampleTime is the least time that a sample takes in plain C. A shorter
// sample would mostly time caches and a processor that wake up.
const minSampleTime = 2 * time.Millisecond

// operationsPerSample returns how many operations make a sample. The first call
// of each runtime stays out of the samples, because it can build tables.
func operationsPerSample(operation comparedOperation) int {
	for _, run := range operation {
		run(1)
	}
	plain := max(total(operation[2](1)), 1)
	return int((minSampleTime + plain - 1) / plain)
}

func medianDuration(values []time.Duration) int64 {
	if len(values) == 0 {
		return 0
	}
	sorted := slices.Sorted(slices.Values(values))
	middle := len(sorted) / 2
	if len(sorted)%2 == 0 {
		low, high := sorted[middle-1].Nanoseconds(), sorted[middle].Nanoseconds()
		return low + (high-low)/2
	}
	return sorted[middle].Nanoseconds()
}

func safeRatio(numerator, denominator int64) float64 {
	if denominator == 0 {
		return 0
	}
	return float64(numerator) / float64(denominator)
}

// timeRuntimes takes two samples of each runtime per round and returns the times
// of each part of the operation. A round runs the runtimes in a random order and
// then in the reverse order, so a slow drift of the host hits every runtime alike.
func timeRuntimes(random *rand.Rand, rounds, count int, operation comparedOperation) []runtimeTimes {
	var samples [3][][]time.Duration // by runtime and part
	for range rounds {
		order := random.Perm(3)
		for _, runtime := range [6]int{order[0], order[1], order[2], order[2], order[1], order[0]} {
			for part, elapsed := range operation[runtime](count) {
				if part == len(samples[runtime]) {
					samples[runtime] = append(samples[runtime], nil)
				}
				samples[runtime][part] = append(samples[runtime][part], elapsed/time.Duration(count))
			}
		}
	}
	times := make([]runtimeTimes, len(samples[0]))
	for part := range times {
		var median [3]int64
		for runtime := range samples {
			median[runtime] = medianDuration(samples[runtime][part])
		}
		times[part] = runtimeTimes{
			GotreesitterNS: median[0], CGoBindingNS: median[1], PlainCNS: median[2],
			OverCGoBinding: safeRatio(median[0], median[1]),
			OverPlainC:     safeRatio(median[0], median[2]),
		}
	}
	return times
}

// comparedInput is a source in one grammar, for all three runtimes.
type comparedInput struct {
	grammar    string
	goLanguage *gts.Language
	cLanguage  *sitter.Language
	source     []byte
	highlights string
	// parse is gotreesitter's fresh parse of source.
	parse func(*gts.Parser) (*gts.Tree, error)
	// parseIncremental is gotreesitter's incremental reparse of text from old.
	// When nil, compareRuntimes calls parser.ParseIncremental.
	parseIncremental func(*gts.Parser, []byte, *gts.Tree) (*gts.Tree, error)
}

// comparedWork describes the work that the runtimes agreed on.
type comparedWork struct{ editAt, matches, captures int }

// compareRuntimes passes two operations to measure.
//
// A "parse" is a fresh parse and the release of its tree.
//
// A "keystroke" is what an editor does after each key: it edits the tree that the
// last highlight query read, reparses, releases the old tree, and runs the highlight
// query on the new tree. The edit and the query are timed apart, but only in this
// order. gotreesitter builds a node the first time that a query returns it, and
// Tree.Edit updates the built nodes that the edit changes or shifts. C does neither,
// so edits of a tree that nobody read and repeated queries of one tree would leave
// out work.
//
// compareRuntimes stops the test when the runtimes disagree on a node or a match,
// because times of different work compare nothing.
func compareRuntimes(tb testing.TB, input comparedInput, measure func(name string, operation comparedOperation)) comparedWork {
	tb.Helper()
	repeat := func(run func()) func(int) []time.Duration {
		return func(count int) []time.Duration {
			start := time.Now()
			for range count {
				run()
			}
			return []time.Duration{time.Since(start)}
		}
	}
	source := input.source
	goParser := gts.NewParser(input.goLanguage)
	cParser := sitter.NewParser()
	defer cParser.Close()
	if err := cParser.SetLanguage(input.cLanguage); err != nil {
		tb.Fatal(err)
	}
	step := middleEdit(tb, cParser, source)
	texts := [2][]byte{source, step.Source}
	plain := startPlainC(tb, input.grammar, texts)

	measure("parse", comparedOperation{repeat(func() {
		tree, err := input.parse(goParser)
		if err != nil || tree == nil || tree.ParseStoppedEarly() {
			tb.Fatalf("gotreesitter did not finish a parse: %v", err)
		}
		tree.Release()
	}), repeat(func() {
		tree := cParser.Parse(source, nil)
		if tree == nil {
			tb.Fatal("the CGo binding returned no tree")
		}
		tree.Close()
	}), func(count int) []time.Duration {
		return []time.Duration{plain.parse(count)}
	}})

	query := withoutPredicates(input.highlights)
	goQuery, err := gts.NewQuery(query, input.goLanguage)
	if err != nil {
		tb.Fatal(err)
	}
	cQuery, queryErr := sitter.NewQuery(input.cLanguage, query)
	if queryErr != nil {
		tb.Fatal(queryErr)
	}
	defer cQuery.Close()
	if err := plain.query(query); err != nil {
		tb.Fatal(err)
	}

	goTree, err := input.parse(goParser)
	if err != nil {
		tb.Fatal(err)
	}
	defer func() { goTree.Release() }()
	cTree := cParser.Parse(source, nil)
	defer func() { cTree.Close() }()
	plain.open()

	// Each keystroke switches between two texts that differ in one byte, so all
	// keystrokes do the same work and each runtime reparses its own last tree. The
	// replacement has the same length, so one edit fits both ways.
	cEdit := realCorpusCInputEdit(step.Edit)
	var held [3]int           // the text that each runtime's tree describes
	var found [3]comparedWork // what each runtime's last query found
	keystrokes := func(edit, query func()) func(int) []time.Duration {
		return func(count int) []time.Duration {
			parts := make([]time.Duration, 2)
			for range count {
				start := time.Now()
				edit()
				edited := time.Now()
				query()
				parts[0] += edited.Sub(start)
				parts[1] += time.Since(edited)
			}
			return parts
		}
	}
	parseIncremental := input.parseIncremental
	if parseIncremental == nil {
		parseIncremental = func(parser *gts.Parser, text []byte, old *gts.Tree) (*gts.Tree, error) {
			return parser.ParseIncremental(text, old)
		}
	}
	keystroke := comparedOperation{keystrokes(func() {
		held[0] ^= 1
		goTree.Edit(step.Edit)
		next, err := parseIncremental(goParser, texts[held[0]], goTree)
		if err != nil {
			tb.Fatal(err)
		}
		goTree.Release()
		goTree = next
	}, func() {
		work := comparedWork{editAt: int(step.Edit.StartByte)}
		cursor := goQuery.Exec(goTree.RootNode(), input.goLanguage, texts[held[0]])
		for match, ok := cursor.NextMatch(); ok; match, ok = cursor.NextMatch() {
			work.matches++
			work.captures += len(match.Captures)
		}
		found[0] = work
	}), keystrokes(func() {
		held[1] ^= 1
		cTree.Edit(&cEdit)
		next := cParser.Parse(texts[held[1]], cTree)
		cTree.Close()
		cTree = next
	}, func() {
		work := comparedWork{editAt: int(step.Edit.StartByte)}
		cursor := sitter.NewQueryCursor()
		matches := cursor.Matches(cQuery, cTree.RootNode(), texts[held[1]])
		for match := matches.Next(); match != nil; match = matches.Next() {
			work.matches++
			work.captures += len(match.Captures)
		}
		cursor.Close()
		found[1] = work
	}), func(count int) []time.Duration {
		held[2] = (held[2] + count) % 2
		edits, queries, matches, captures := plain.keystrokes(count, step.Edit)
		found[2] = comparedWork{int(step.Edit.StartByte), matches, captures}
		return []time.Duration{edits, queries}
	}}
	measure("keystroke", keystroke)

	for text := range texts {
		// End on a keystroke that switches to this text, also when a benchmark filter
		// skipped the timed ones.
		for runtime, run := range keystroke {
			if held[runtime] == text {
				run(1)
			}
			run(1)
		}
		when := fmt.Sprintf("after keystrokes at byte %d, on text %d", step.Edit.StartByte, text+1)
		goNodes, err := benchfixtures.InspectGoTree(goTree.RootNode(), input.goLanguage)
		if err != nil {
			tb.Fatal(err)
		}
		cNodes, err := canonicalCTreeInspection(cTree.RootNode())
		if err != nil {
			tb.Fatal(err)
		}
		if goNodes.SHA256 != cNodes.SHA256 {
			tb.Fatalf("%s, gotreesitter and the CGo binding have different trees", when)
		}
		if plain.tree() != digest(bindingNodes(cTree)) {
			tb.Fatalf("%s, plain C and the CGo binding have different trees", when)
		}
		goMatches := gotreesitterMatches(goQuery, goTree, input.goLanguage, texts[text])
		cMatches := bindingMatches(cQuery, cTree, texts[text])
		if goMatches != cMatches {
			tb.Fatalf("%s, the matches of gotreesitter and the CGo binding differ: %s", when, firstDifference(goMatches, cMatches))
		}
		if plain.matches() != digest(cMatches) {
			tb.Fatalf("%s, plain C and the CGo binding have different matches", when)
		}
		if found[0] != found[1] || found[1] != found[2] || found[0].matches == 0 {
			tb.Fatalf("%s, the timed queries found %+v in gotreesitter, %+v with the CGo binding and %+v in plain C", when, found[0], found[1], found[2])
		}
	}
	return found[0]
}

// BenchmarkRuntimes times the operations of the cliff report one runtime at a
// time. GTS_CLIFF_LANGUAGE names the fixture, as in TestCliffReport. Use it with
// scripts/run_randomized_benchmarks.sh, then compare the runtimes with
// benchstat -col /runtime. The B/op and allocs/op of plain C count only the Go
// code that drives it.
func BenchmarkRuntimes(b *testing.B) {
	selected := os.Getenv("GTS_CLIFF_LANGUAGE")
	if selected == "" {
		b.Skip("set GTS_CLIFF_LANGUAGE to one fixture name")
	}
	inputs := cliffInputs()
	at := slices.IndexFunc(inputs, func(input cliffInput) bool { return input.Name == selected })
	if at < 0 {
		b.Fatalf("unknown GTS_CLIFF_LANGUAGE %q", selected)
	}
	source := loadCliffInput(b, inputs[at])
	goEntry := grammars.DetectLanguageByName(inputs[at].Grammar)
	if goEntry == nil {
		b.Fatalf("Go grammar %q unavailable", inputs[at].Grammar)
	}
	goLanguage, cLanguage := ccoreLanguages(b, inputs[at].Grammar)
	parse := func(parser *gts.Parser) (*gts.Tree, error) { return parser.Parse(source) }
	var parseIncremental func(*gts.Parser, []byte, *gts.Tree) (*gts.Tree, error)
	switch tokenSource := os.Getenv("GTS_CLIFF_TOKEN_SOURCE"); tokenSource {
	case "":
	case "registered":
		if goEntry.TokenSourceFactory == nil {
			b.Fatalf("%s has no registered token source", inputs[at].Grammar)
		}
		parse = func(parser *gts.Parser) (*gts.Tree, error) {
			return parser.ParseWithTokenSource(source, goEntry.TokenSourceFactory(source, goLanguage))
		}
		parseIncremental = func(parser *gts.Parser, text []byte, old *gts.Tree) (*gts.Tree, error) {
			return parser.ParseIncrementalWithTokenSource(text, old, goEntry.TokenSourceFactory(text, goLanguage))
		}
	default:
		b.Fatalf("unknown GTS_CLIFF_TOKEN_SOURCE %q", tokenSource)
	}
	compareRuntimes(b, comparedInput{
		grammar: inputs[at].Grammar, goLanguage: goLanguage, cLanguage: cLanguage, source: source,
		highlights:       goEntry.HighlightQuery,
		parse:            parse,
		parseIncremental: parseIncremental,
	}, func(name string, operation comparedOperation) {
		var cases []benchorder.Case
		for i, runtime := range comparedRuntimes {
			cases = append(cases, benchorder.Case{Label: "runtime=" + runtime, Run: func(b *testing.B) {
				b.ReportAllocs()
				parts := operation[i](b.N)
				// Plain C runs in another process, so the time comes from the operation.
				perOperation := func(elapsed time.Duration) float64 { return float64(elapsed.Nanoseconds()) / float64(b.N) }
				b.ReportMetric(perOperation(total(parts)), "ns/op")
				if name == "keystroke" {
					b.ReportMetric(perOperation(parts[0]), "edit-ns/op")
					b.ReportMetric(perOperation(parts[1]), "highlight-query-ns/op")
				}
			}})
		}
		b.Run("op="+name, func(b *testing.B) { benchorder.Run(b, cases, ccoreBenchSeed(b)) })
	})
}

// comparedFixture is one row group of the comparison table. Problem says why a
// fixture has no Comparison.
type comparedFixture struct {
	Name       string
	Bytes      int
	Generated  bool
	Comparison *runtimeComparison
	Problem    string
}

// runtimeTable prints a Markdown table of every comparison, after a table of
// median ratios. Generated files have their own medians, because their results do
// not stand for real code. A fixture without a comparison is listed with the
// reason, so that nobody takes the medians for those of all fixtures.
func runtimeTable(all []comparedFixture) string {
	var fixtures []comparedFixture
	var problems strings.Builder
	for _, fixture := range all {
		if fixture.Comparison != nil {
			fixtures = append(fixtures, fixture)
		} else {
			fmt.Fprintf(&problems, "- `%s`: %s\n", fixture.Name, strings.ReplaceAll(fixture.Problem, "\n", " "))
		}
	}
	operations := []struct {
		name string
		of   func(runtimeComparison) runtimeTimes
	}{
		{"parse", func(c runtimeComparison) runtimeTimes { return c.Parse }},
		{"edit", func(c runtimeComparison) runtimeTimes { return c.Edit }},
		{"highlight query", func(c runtimeComparison) runtimeTimes { return c.HighlightQuery }},
	}
	var out strings.Builder
	out.WriteString("## gotreesitter next to the CGo binding and plain C\n\n")
	if problems.Len() > 0 {
		fmt.Fprintf(&out, "**%d of %d files have no comparison, and the medians leave them out:**\n\n%s\n", len(all)-len(fixtures), len(all), problems.String())
	}
	if len(fixtures) == 0 {
		out.WriteString("No report has a comparison.\n")
		return out.String()
	}
	out.WriteString("A ratio is gotreesitter's time divided by the other runtime's time, so a ratio below 1 means that gotreesitter is faster. " +
		"An edit replaces one byte of a tree that a highlight query has read, and reparses. The highlight query is the first on the new tree.\n\n" +
		"| Files | Count | Operation | Median vs CGo binding | Median vs plain C |\n| --- | ---: | --- | ---: | ---: |\n")
	for _, group := range []struct {
		name      string
		generated bool
	}{{"Real files", false}, {"Generated files", true}} {
		for _, operation := range operations {
			var cgoBinding, plain []float64
			for _, fixture := range fixtures {
				if fixture.Generated == group.generated {
					times := operation.of(*fixture.Comparison)
					cgoBinding = append(cgoBinding, times.OverCGoBinding)
					plain = append(plain, times.OverPlainC)
				}
			}
			if len(plain) > 0 {
				fmt.Fprintf(&out, "| %s | %d | %s | %.2fx | %.2fx |\n", group.name, len(plain), operation.name, medianRatio(cgoBinding), medianRatio(plain))
			}
		}
	}
	out.WriteString("\n| Fixture | Bytes | Operation | gotreesitter | CGo binding | Plain C | vs CGo binding | vs plain C |\n" +
		"| --- | ---: | --- | ---: | ---: | ---: | ---: | ---: |\n")
	ms := func(ns int64) float64 { return float64(ns) / 1e6 }
	for _, fixture := range fixtures {
		for _, operation := range operations {
			times := operation.of(*fixture.Comparison)
			fmt.Fprintf(&out, "| %s | %d | %s | %.3f ms | %.3f ms | %.3f ms | %.2fx | %.2fx |\n", fixture.Name, fixture.Bytes, operation.name,
				ms(times.GotreesitterNS), ms(times.CGoBindingNS), ms(times.PlainCNS), times.OverCGoBinding, times.OverPlainC)
		}
	}
	return out.String()
}

func medianRatio(values []float64) float64 {
	sorted := slices.Sorted(slices.Values(values))
	middle := len(sorted) / 2
	if len(sorted)%2 == 0 {
		return (sorted[middle-1] + sorted[middle]) / 2
	}
	return sorted[middle]
}

// bindingNodes lists every node of a tree from the CGo binding: its depth, type
// and byte range. plain_c.c hashes the same text.
func bindingNodes(tree *sitter.Tree) string {
	var out strings.Builder
	cursor := tree.Walk()
	defer cursor.Close()
	for depth := 0; ; {
		node := cursor.Node()
		fmt.Fprintf(&out, "%d %s %d %d\n", depth, node.Kind(), node.StartByte(), node.EndByte())
		if cursor.GotoFirstChild() {
			depth++
			continue
		}
		for !cursor.GotoNextSibling() {
			if !cursor.GotoParent() {
				return out.String()
			}
			depth--
		}
	}
}

// bindingMatches lists every match of a query with the CGo binding: its pattern,
// then the name and byte range of each capture. plain_c.c hashes the same text.
func bindingMatches(query *sitter.Query, tree *sitter.Tree, source []byte) string {
	var out strings.Builder
	cursor := sitter.NewQueryCursor()
	defer cursor.Close()
	names := query.CaptureNames()
	matches := cursor.Matches(query, tree.RootNode(), source)
	for match := matches.Next(); match != nil; match = matches.Next() {
		fmt.Fprintf(&out, "%d", match.PatternIndex)
		for _, capture := range match.Captures {
			fmt.Fprintf(&out, " %s %d %d", names[capture.Index], capture.Node.StartByte(), capture.Node.EndByte())
		}
		out.WriteByte('\n')
	}
	return out.String()
}

// gotreesitterMatches lists the matches of a query as bindingMatches does.
func gotreesitterMatches(query *gts.Query, tree *gts.Tree, language *gts.Language, source []byte) string {
	var out strings.Builder
	cursor := query.Exec(tree.RootNode(), language, source)
	for match, ok := cursor.NextMatch(); ok; match, ok = cursor.NextMatch() {
		fmt.Fprintf(&out, "%d", match.PatternIndex)
		for _, capture := range match.Captures {
			fmt.Fprintf(&out, " %s %d %d", capture.Name, capture.Node.StartByte(), capture.Node.EndByte())
		}
		out.WriteByte('\n')
	}
	return out.String()
}

// firstDifference describes the first line in which two listings differ.
func firstDifference(got, want string) string {
	wanted := strings.Split(want, "\n")
	gotLines := strings.Split(got, "\n")
	for i, line := range gotLines {
		if i >= len(wanted) {
			return fmt.Sprintf("line %d is %q, want no more lines", i+1, line)
		}
		if line != wanted[i] {
			return fmt.Sprintf("line %d is %q, want %q", i+1, line, wanted[i])
		}
	}
	if len(gotLines) < len(wanted) {
		return fmt.Sprintf("line %d is missing, want %q", len(gotLines)+1, wanted[len(gotLines)])
	}
	return "one listing ends early"
}

// middleEdit returns the one-byte replacement nearest to the middle of source
// that keeps the shape of the tree.
func middleEdit(tb testing.TB, parser *sitter.Parser, source []byte) benchfixtures.EditStep {
	tb.Helper()
	shape := func(text []byte) string {
		tree := parser.Parse(text, nil)
		defer tree.Close()
		return tree.RootNode().ToSexp()
	}
	want := shape(source)
	generator := &benchfixtures.CleanEditGenerator{}
	candidates := generator.Candidates(source, "same", len(source), 0)
	distance := func(c benchfixtures.CleanCandidate) int { return max(c.At-len(source)/2, len(source)/2-c.At) }
	slices.SortStableFunc(candidates, func(a, b benchfixtures.CleanCandidate) int { return distance(a) - distance(b) })
	for _, candidate := range candidates[:min(len(candidates), 64)] {
		step, err := generator.Apply(source, candidate)
		if err != nil {
			tb.Fatal(err)
		}
		if shape(step.Source) == want {
			return step
		}
	}
	tb.Fatal("found no one-byte replacement near the middle that keeps the tree's shape")
	return benchfixtures.EditStep{}
}

// withoutPredicates removes the (#...) clauses of a query. gotreesitter and the
// CGo binding evaluate text predicates such as #eq?, and the C library only hands
// them to its caller, so a query that has them gives plain C less work.
func withoutPredicates(query string) string {
	// skip returns the index after the comment, string or byte at i.
	skip := func(i int) int {
		switch query[i] {
		case ';':
			if end := strings.IndexByte(query[i:], '\n'); end >= 0 {
				return i + end
			}
			return len(query)
		case '"':
			for i++; i < len(query) && query[i] != '"'; i++ {
				if query[i] == '\\' {
					i++
				}
			}
		}
		return min(i+1, len(query))
	}
	var out strings.Builder
	for i := 0; i < len(query); {
		start := i
		if !strings.HasPrefix(query[i:], "(#") {
			i = skip(i)
			out.WriteString(query[start:i])
			continue
		}
		for depth := 0; i < len(query); {
			switch query[i] {
			case '(':
				depth++
			case ')':
				depth--
			}
			i = skip(i)
			if depth == 0 {
				break
			}
		}
	}
	return out.String()
}

func TestWithoutPredicates(t *testing.T) {
	for _, tc := range []struct{ name, query, want string }{
		{"no predicate", "(comment) @comment", "(comment) @comment"},
		{"one predicate", `((identifier) @constant (#match? @constant "^[A-Z]"))`, `((identifier) @constant )`},
		{"parentheses and quotes in a string", `((a) @x (#match? @x "^(\"|\\()$")) (b) @y`, `((a) @x ) (b) @y`},
		{"directive", "((a) @x (#set! priority 10))\n(b) @y", "((a) @x )\n(b) @y"},
		{"a string that looks like a predicate", `["(#" "b"] @x`, `["(#" "b"] @x`},
		{"a comment that looks like a predicate", "; (#eq? @a\n(b) @y", "; (#eq? @a\n(b) @y"},
	} {
		if got := withoutPredicates(tc.query); got != tc.want {
			t.Errorf("%s: withoutPredicates(%q) = %q, want %q", tc.name, tc.query, got, tc.want)
		}
	}
}

func TestTimeRuntimesReportsMediansAndRatios(t *testing.T) {
	type call struct {
		runtime string
		count   int
	}
	var calls []call
	// Each fake operation takes count times the next of its times, and its second
	// part takes three times as long.
	fake := func(name string, times ...time.Duration) func(int) []time.Duration {
		next := 0
		return func(count int) []time.Duration {
			calls = append(calls, call{name, count})
			next++
			elapsed := time.Duration(count) * times[(next-1)%len(times)]
			return []time.Duration{elapsed, 3 * elapsed}
		}
	}
	got := timeRuntimes(rand.New(rand.NewSource(1)), 3, 7,
		comparedOperation{fake("go", 10, 900, 10), fake("cgo", 20, 20, 900), fake("c", 5, 5, 5)})
	want := []runtimeTimes{
		{GotreesitterNS: 10, CGoBindingNS: 20, PlainCNS: 5, OverCGoBinding: 0.5, OverPlainC: 2},
		{GotreesitterNS: 30, CGoBindingNS: 60, PlainCNS: 15, OverCGoBinding: 0.5, OverPlainC: 2},
	}
	if !slices.Equal(got, want) {
		t.Errorf("timeRuntimes() = %+v, want %+v", got, want)
	}
	if len(calls) != 18 {
		t.Fatalf("made %d timed calls, want 18: 3 rounds, 3 runtimes, twice each", len(calls))
	}
	// Each round runs an order and then its reverse, so a slow drift of the host
	// hits every runtime alike.
	for start := 0; start < len(calls); start += 6 {
		round := calls[start : start+6]
		for i := range round {
			if round[i] != round[5-i] || round[i].count != 7 {
				t.Errorf("a round ran %v, want an order and its reverse with 7 operations each", round)
				break
			}
		}
	}
}

func TestOperationsPerSample(t *testing.T) {
	for _, tc := range []struct {
		plain time.Duration
		want  int
	}{
		{time.Microsecond, int(minSampleTime / time.Microsecond)},
		{minSampleTime - 1, 2},
		{minSampleTime, 1},
		{time.Second, 1},
	} {
		// The first call is slow, as it is when a runtime builds a table on first use.
		var calls [3]int
		slowStart := func(runtime int, usual time.Duration) func(int) []time.Duration {
			return func(count int) []time.Duration {
				calls[runtime]++
				if calls[runtime] == 1 {
					return []time.Duration{time.Minute}
				}
				// Both parts count towards the length of a sample.
				return []time.Duration{time.Duration(count) * (usual - usual/4), time.Duration(count) * (usual / 4)}
			}
		}
		got := operationsPerSample(comparedOperation{slowStart(0, time.Hour), slowStart(1, time.Hour), slowStart(2, tc.plain)})
		if got != tc.want {
			t.Errorf("operationsPerSample() = %d for a %v operation, want %d", got, tc.plain, tc.want)
		}
		if calls[0] == 0 || calls[1] == 0 {
			t.Error("a runtime had no call before its samples")
		}
	}
}

func TestRuntimeTable(t *testing.T) {
	times := func(goNS, cgoNS, plainNS int64) runtimeTimes {
		return runtimeTimes{
			GotreesitterNS: goNS, CGoBindingNS: cgoNS, PlainCNS: plainNS,
			OverCGoBinding: float64(goNS) / float64(cgoNS), OverPlainC: float64(goNS) / float64(plainNS),
		}
	}
	got := runtimeTable([]comparedFixture{
		{Name: "html", Bytes: 27268, Problem: "the trees\ndiffer"},
		{Name: "json_sample", Bytes: 2026, Comparison: &runtimeComparison{
			Parse: times(50_000, 100_000, 80_000), Edit: times(4_000, 8_000, 4_000), HighlightQuery: times(90_000, 300_000, 30_000),
		}},
		{Name: "go_generated_32k", Bytes: 32_768, Generated: true, Comparison: &runtimeComparison{
			Parse: times(3_000_000, 2_000_000, 1_000_000), Edit: times(20_000, 10_000, 10_000), HighlightQuery: times(2_000_000, 4_000_000, 1_000_000),
		}},
	})
	for _, want := range []string{
		// The medians cover two of the three files, and the table says so.
		"**1 of 3 files have no comparison, and the medians leave them out:**\n\n- `html`: the trees differ",
		"| Fixture | Bytes | Operation | gotreesitter | CGo binding | Plain C | vs CGo binding | vs plain C |",
		"| json_sample | 2026 | parse | 0.050 ms | 0.100 ms | 0.080 ms | 0.50x | 0.62x |",
		"| json_sample | 2026 | edit | 0.004 ms | 0.008 ms | 0.004 ms | 0.50x | 1.00x |",
		"| json_sample | 2026 | highlight query | 0.090 ms | 0.300 ms | 0.030 ms | 0.30x | 3.00x |",
		// Generated files never blend into the medians of real code.
		"| Real files | 1 | parse | 0.50x | 0.62x |",
		"| Generated files | 1 | parse | 1.50x | 3.00x |",
	} {
		if !strings.Contains(got, want+"\n") {
			t.Errorf("table lacks the line\n%s\ngot\n%s", want, got)
		}
	}
	got = runtimeTable([]comparedFixture{{Name: "html", Problem: "no report"}})
	if !strings.Contains(got, "- `html`: no report\n") || !strings.Contains(got, "No report has a comparison.") {
		t.Errorf("a table without a comparison says %q", got)
	}
}

func TestFirstDifference(t *testing.T) {
	for _, tc := range []struct{ got, want, description string }{
		{"0 a 1 2\n1 b 3 4\n", "0 a 1 2\n1 c 3 4\n", `line 2 is "1 b 3 4", want "1 c 3 4"`},
		{"0 a 1 2\n", "0 a 1 2\n1 c 3 4\n", `line 2 is "", want "1 c 3 4"`},
		{"0 a 1 2\n1 b 3 4\n", "0 a 1 2\n", `line 2 is "1 b 3 4", want ""`},
		{"0 a 1 2", "0 a 1 2\n1 c 3 4", `line 2 is missing, want "1 c 3 4"`},
	} {
		if description := firstDifference(tc.got, tc.want); description != tc.description {
			t.Errorf("firstDifference(%q, %q) = %q, want %q", tc.got, tc.want, description, tc.description)
		}
	}
}

func TestMedianDurationAndSafeRatio(t *testing.T) {
	if got := medianDuration(nil); got != 0 {
		t.Errorf("medianDuration(nil) = %d, want 0", got)
	}
	if got := medianDuration([]time.Duration{30, 10, 20}); got != 20 {
		t.Errorf("medianDuration(odd) = %d, want 20", got)
	}
	if got := medianDuration([]time.Duration{40, 10, 30, 20}); got != 25 {
		t.Errorf("medianDuration(even) = %d, want 25", got)
	}
	if got := safeRatio(10, 0); got != 0 {
		t.Errorf("safeRatio(10, 0) = %v, want 0", got)
	}
	if got := safeRatio(10, 4); got != 2.5 {
		t.Errorf("safeRatio(10, 4) = %v, want 2.5", got)
	}
}
