//go:build grammar_subset && grammar_subset_erlang

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "erlang",
		Extensions:     []string{".erl", ".hrl"},
		Language:       ErlangLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Erlang,
	})
}
