//go:build grammar_subset && grammar_subset_ini

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "ini",
		Extensions:     []string{".ini", ".cfg", ".conf"},
		Language:       IniLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Ini,
	})
}
