//go:build grammar_subset && grammar_subset_starlark

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "starlark",
		Extensions:     []string{".star", ".bzl"},
		Language:       StarlarkLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Starlark,
	})
}
