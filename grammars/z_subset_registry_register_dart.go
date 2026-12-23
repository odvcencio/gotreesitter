//go:build grammar_subset && grammar_subset_dart

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "dart",
		Extensions:     []string{".dart"},
		Language:       DartLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Dart,
	})
}
