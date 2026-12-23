//go:build grammar_subset && grammar_subset_kconfig

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "kconfig",
		Language:       KconfigLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Kconfig,
	})
}
