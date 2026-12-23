//go:build grammar_subset && grammar_subset_zig

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "zig",
		Extensions:     []string{".zig"},
		Language:       ZigLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Zig,
	})
}
