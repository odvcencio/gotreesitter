//go:build grammar_subset && grammar_subset_bass

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "bass",
		Extensions:     []string{".bass"},
		Language:       BassLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Bass,
	})
}
