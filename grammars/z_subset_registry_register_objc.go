//go:build grammar_subset && grammar_subset_objc

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "objc",
		Extensions:     []string{".m"},
		Language:       ObjcLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Objc,
	})
}
