//go:build grammar_subset && grammar_subset_textproto

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "textproto",
		Extensions:     []string{".textproto", ".txtpb", ".pbtxt"},
		Language:       TextprotoLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Textproto,
	})
}
