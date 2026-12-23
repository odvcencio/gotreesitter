//go:build grammar_subset && grammar_subset_desktop

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "desktop",
		Extensions:     []string{".desktop"},
		Language:       DesktopLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Desktop,
	})
}
