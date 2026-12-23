//go:build grammar_subset && grammar_subset_blade

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "blade",
		Extensions:     []string{".blade.php"},
		Language:       BladeLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Blade,
	})
}
