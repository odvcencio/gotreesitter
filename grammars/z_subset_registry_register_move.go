//go:build grammar_subset && grammar_subset_move

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "move",
		Extensions:     []string{".move"},
		Language:       MoveLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Move,
	})
}
