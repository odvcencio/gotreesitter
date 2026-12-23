//go:build grammar_subset && grammar_subset_sparql

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "sparql",
		Extensions:     []string{".rq", ".sparql"},
		Language:       SparqlLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Sparql,
	})
}
