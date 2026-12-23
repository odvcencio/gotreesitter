//go:build grammar_subset && grammar_subset_python

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "python",
		Extensions:     []string{".py"},
		Language:       PythonLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Python,
	})
}
