//go:build grammar_subset && grammar_subset_javascript

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "javascript",
		Extensions:     []string{".js", ".mjs", ".cjs"},
		Language:       JavascriptLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Javascript,
	})
}
