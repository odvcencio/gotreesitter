//go:build grammar_subset && grammar_subset_corn

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "corn",
		Extensions:     []string{".corn"},
		Language:       CornLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Corn,
	})
}
