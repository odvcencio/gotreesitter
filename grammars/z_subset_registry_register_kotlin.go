//go:build grammar_subset && grammar_subset_kotlin

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "kotlin",
		Extensions:     []string{".kt", ".kts"},
		Language:       KotlinLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Kotlin,
	})
}
