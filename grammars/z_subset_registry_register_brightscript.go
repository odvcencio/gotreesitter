//go:build grammar_subset && grammar_subset_brightscript

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "brightscript",
		Extensions:     []string{".brs"},
		Language:       BrightscriptLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Brightscript,
	})
}
