//go:build grammar_subset && grammar_subset_commonlisp

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "commonlisp",
		Extensions:     []string{".cl", ".lisp", ".lsp"},
		Language:       CommonlispLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Commonlisp,
	})
}
