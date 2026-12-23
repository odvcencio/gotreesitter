//go:build grammar_subset && grammar_subset_gdscript

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "gdscript",
		Extensions:     []string{".gd"},
		Language:       GdscriptLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Gdscript,
	})
}
