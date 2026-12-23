//go:build grammar_subset && grammar_subset_haxe

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "haxe",
		Extensions:     []string{".hx"},
		Language:       HaxeLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Haxe,
	})
}
