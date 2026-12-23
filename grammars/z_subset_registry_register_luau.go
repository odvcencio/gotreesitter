//go:build grammar_subset && grammar_subset_luau

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "luau",
		Extensions:     []string{".luau"},
		Language:       LuauLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Luau,
	})
}
