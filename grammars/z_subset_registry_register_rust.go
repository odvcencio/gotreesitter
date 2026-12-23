//go:build grammar_subset && grammar_subset_rust

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "rust",
		Extensions:     []string{".rs"},
		Language:       RustLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Rust,
	})
}
