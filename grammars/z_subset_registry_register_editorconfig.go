//go:build grammar_subset && grammar_subset_editorconfig

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "editorconfig",
		Extensions:     []string{".editorconfig"},
		Language:       EditorconfigLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Editorconfig,
	})
}
