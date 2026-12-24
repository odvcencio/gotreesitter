package query

import (
	"slices"
	"sync"
	"testing"

	"github.com/odvcencio/gotreesitter/internal/ccore"
)

const analysisTestQuery = `
(array (number)+ @n (string)? @s)
(pair !key val: (value/number) @v (#eq? @v "1"))
(document (array (_) . (string) @last))
((number) . (string) @s)
[(array (pair (string) @k)) (pair (number) @k)]
`

// TestAnalysisRunsOnDemand wants a query that is not checked for impossible patterns to
// be compiled without an analysis, and the results to be independent of the order in
// which its patterns are analysed.
func TestAnalysisRunsOnDemand(t *testing.T) {
	compile := func() *Query {
		q, err := CompileWithOptions(minimalTestLanguage(), analysisTestQuery, CompileOptions{AllowImpossiblePatterns: true})
		if err != nil {
			t.Fatal(err)
		}
		return q
	}
	if n := compile().AnalyzedPatterns(); n != 0 {
		t.Fatalf("compiling the query analysed %d patterns", n)
	}
	strict, err := Compile(minimalTestLanguage(), analysisTestQuery)
	if err != nil {
		t.Fatal(err)
	}
	if n := strict.AnalyzedPatterns(); n != int(strict.PatternCount()) {
		t.Fatalf("the strict query has %d of %d patterns analysed", n, strict.PatternCount())
	}
	want := strict.AnalysisRecords()
	for _, order := range [][]uint16{{0, 1, 2, 3, 4}, {4, 2, 0, 3, 1}, {3}} {
		q := compile()
		for i, pattern := range order {
			q.ensurePattern(pattern)
			if n := q.AnalyzedPatterns(); n != i+1 {
				t.Fatalf("after %d patterns, %d are analysed", i+1, n)
			}
		}
		if got := q.AnalysisRecords(); !slices.Equal(got, want) {
			t.Errorf("order %v: got\n%v\nwant\n%v", order, got, want)
		}
	}
}

// TestAnalysisKeepsDisabledParts disables a capture and a pattern before the analysis:
// neither may change what it finds.
func TestAnalysisKeepsDisabledParts(t *testing.T) {
	want, err := Compile(minimalTestLanguage(), analysisTestQuery)
	if err != nil {
		t.Fatal(err)
	}
	got, err := CompileWithOptions(minimalTestLanguage(), analysisTestQuery, CompileOptions{AllowImpossiblePatterns: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []*Query{want, got} {
		q.DisableCapture("v")
		q.DisablePattern(3)
	}
	if got, want := got.AnalysisRecords(), want.AnalysisRecords(); !slices.Equal(got, want) {
		t.Errorf("got\n%v\nwant\n%v", got, want)
	}
}

// TestConcurrentAnalysisOnDemand lets the race detector see several goroutines that need
// the analysis of one query at the same time.
func TestConcurrentAnalysisOnDemand(t *testing.T) {
	want, err := Compile(minimalTestLanguage(), analysisTestQuery)
	if err != nil {
		t.Fatal(err)
	}
	records := want.AnalysisRecords()
	for range 20 {
		q, err := CompileWithOptions(minimalTestLanguage(), analysisTestQuery, CompileOptions{AllowImpossiblePatterns: true})
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for g := range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range q.steps {
					pattern := uint16((i + g) % len(q.patterns))
					from, to := q.patternSteps(int(pattern))
					for step := from; step < to; step++ {
						q.rootGuaranteed(pattern, uint16(step))
						q.stepIsFallible(pattern, uint16(step))
					}
					q.repeatsRootless(uint16(i))
					q.IsPatternNonLocal(uint32(pattern))
					q.PredicatesForPattern(uint32(pattern))
				}
				if got := q.AnalysisRecords(); !slices.Equal(got, records) {
					t.Errorf("got\n%v\nwant\n%v", got, records)
				}
			}()
		}
		wg.Wait()
	}
}

func analysisTestLanguageWithTables() *Language {
	lang := minimalTestLanguage()
	meta := make([]ccore.SymbolMeta, len(lang.SymbolMetadata))
	for i, m := range lang.SymbolMetadata {
		meta[i] = ccore.SymbolMeta{Visible: m.Visible, Named: m.Named}
	}
	dense := make([][]uint16, 4)
	for i := range dense {
		dense[i] = make([]uint16, len(lang.SymbolNames))
	}
	dense[1][1] = 1
	dense[1][6] = 3
	dense[2][0] = 2
	dense[3][0] = 3
	tables := &ccore.Tables{
		TokenCount:   lang.TokenCount,
		StateCount:   4,
		InitialState: 1,
		DenseLimit:   4,
		Dense:        dense,
		Actions: []ccore.ActionEntry{
			{},
			{Reusable: true, Actions: []ccore.Action{{Type: ccore.ActionShift, State: 2}}},
			{Reusable: true, Actions: []ccore.Action{{Type: ccore.ActionReduce, Symbol: 6, ChildCount: 1}}},
			{Reusable: false, Actions: []ccore.Action{{Type: ccore.ActionAccept}}},
		},
		LexModes: []ccore.LexMode{{Index: 0}, {Index: 0}, {Index: 0}, {Index: 0}},
		Meta:     meta,
		Names:    lang.SymbolNames,
	}
	lang.StateCount = 4
	lang.Tables = tables
	return lang
}

func TestAnalysisSkipsCacheWhenUnneeded(t *testing.T) {
	lang := analysisTestLanguageWithTables()
	q, err := CompileWithOptions(lang, `(number) @n`, CompileOptions{AllowImpossiblePatterns: true})
	if err != nil {
		t.Fatal(err)
	}
	if !q.analysis.rootless.Load() {
		t.Fatal("query with no rootless starts should mark rootless analysis done")
	}
	q.repeatsRootless(0)
	if lang.analysisCache != nil {
		t.Fatal("repeatsRootless built analysis cache for query with no rootless starts")
	}
	q.ensurePattern(0)
	if lang.analysisCache != nil {
		t.Fatal("ensurePattern built analysis cache for leaf-only pattern")
	}
	q.analyzeRootless(nil, new(queryAnalysis))
	if lang.analysisCache != nil {
		t.Fatal("analyzeRootless built analysis cache for empty starts")
	}

	parentQ, err := CompileWithOptions(lang, `(document (number) @n)`, CompileOptions{AllowImpossiblePatterns: true})
	if err != nil {
		t.Fatal(err)
	}
	parentQ.ensurePattern(0)
	if lang.analysisCache == nil {
		t.Fatal("ensurePattern did not build analysis cache for parent-child pattern")
	}
	strictQ, err := Compile(analysisTestLanguageWithTables(), `(document (number) @n)`)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := parentQ.AnalysisRecords(), strictQ.AnalysisRecords(); !slices.Equal(got, want) {
		t.Errorf("parent-child pattern mismatch:\ngot  %v\nwant %v", got, want)
	}
}

// Two symbols can have the same name, and an alias can stand for the second of them. A query
// names the first, so the analysis has to know the alias by that one.
func TestAnalysisOfAliasForSecondSymbolOfName(t *testing.T) {
	lang := analysisTestLanguageWithTables()
	document, alias := uint16(6), uint16(len(lang.SymbolNames)+1)
	lang.SymbolNames = append(slices.Clone(lang.SymbolNames), "copy", "copy")
	lang.SymbolMetadata = append(slices.Clone(lang.SymbolMetadata),
		SymbolMetadata{Visible: true, Named: true}, SymbolMetadata{Visible: true, Named: true})
	lang.NonTerminalAliasMap = make([][]uint16, len(lang.SymbolNames))
	lang.NonTerminalAliasMap[document] = []uint16{document, alias}
	for _, source := range []string{`(document (number) @n)`, `(copy (number) @n)`} {
		if _, err := Compile(lang, source); err != nil {
			t.Errorf("%s: %v", source, err)
		}
	}
	if _, err := Compile(lang, `(copy (string) @s)`); err == nil {
		t.Error("the analysis accepts a child that no production has")
	}
}
