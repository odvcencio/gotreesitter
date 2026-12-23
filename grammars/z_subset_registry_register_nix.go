//go:build grammar_subset && grammar_subset_nix

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "nix",
		Extensions:     []string{".nix"},
		Language:       NixLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Nix,
	})
}
