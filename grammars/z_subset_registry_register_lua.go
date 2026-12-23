//go:build grammar_subset && grammar_subset_lua

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "lua",
		Extensions:     []string{".lua"},
		Language:       LuaLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Lua,
	})
}
