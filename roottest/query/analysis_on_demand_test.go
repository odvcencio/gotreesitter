package query_test

import (
	"slices"
	"testing"

	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/query"
)

// TestShippedQueriesNeedLittleAnalysis runs each shipped query over a sample. The
// analysis of a query can take longer than parsing a file (247 ms for the highlight
// query of Swift), so at most 3 of its patterns may need it. What a run leaves out must
// come out as in a query that was analysed as a whole.
func TestShippedQueriesNeedLittleAnalysis(t *testing.T) {
	ran, compared := 0, 0
	for _, entry := range grammars.AllLanguages() {
		b, err := loadQueryLangBundle(entry.Name)
		if err != nil {
			t.Fatal(err)
		}
		tree, reader, err := parseCcoreTree(b, []byte(grammars.ParseSmokeSample(entry.Name)))
		if err != nil {
			t.Fatal(err)
		}
		defer tree.Release()
		root := reader.RootNode(tree.Root())
		cur := query.NewCursor()
		for kind, text := range map[string]string{"highlights": entry.HighlightQuery, "tags": grammars.ResolveTagsQuery(entry)} {
			if text == "" {
				continue
			}
			q, cerr := query.CompileWithOptions(b.qLang, text, query.CompileOptions{AllowImpossiblePatterns: true})
			if cerr != nil {
				t.Errorf("%s %s: %v", entry.Name, kind, cerr)
				continue
			}
			cur.Exec(q, reader, root)
			for more := true; more; {
				_, more = cur.NextMatch()
			}
			ran++
			if n := q.AnalyzedPatterns(); n > 3 {
				t.Errorf("%s %s: a run analysed %d of %d patterns", entry.Name, kind, n, q.PatternCount())
			}
			strict, cerr := query.Compile(b.qLang, text)
			if cerr != nil {
				continue // it has a pattern that cannot match
			}
			compared++
			if got, want := q.AnalysisRecords(), strict.AnalysisRecords(); !slices.Equal(got, want) {
				t.Errorf("%s %s: the analysis on demand differs from the whole one", entry.Name, kind)
			}
		}
	}
	t.Logf("%d queries ran, %d compared", ran, compared)
	if ran < 280 || compared < 200 {
		t.Fatalf("only %d queries ran and %d were compared", ran, compared)
	}
}
