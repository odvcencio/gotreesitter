//go:build grammar_subset && grammar_subset_arduino

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "arduino",
		Extensions:     []string{".ino"},
		Language:       ArduinoLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Arduino,
	})
}
