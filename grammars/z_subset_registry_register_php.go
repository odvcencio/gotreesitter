//go:build grammar_subset && grammar_subset_php

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "php",
		Extensions:     []string{".php"},
		Language:       PhpLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Php,
	})
}
