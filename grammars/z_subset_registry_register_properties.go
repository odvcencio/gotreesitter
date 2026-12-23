//go:build grammar_subset && grammar_subset_properties

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "properties",
		Extensions:     []string{".properties"},
		Language:       PropertiesLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Properties,
	})
}
