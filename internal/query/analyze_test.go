package query

import (
	"slices"
	"sync"
	"testing"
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
