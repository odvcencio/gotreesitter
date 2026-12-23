//go:build grammar_subset && grammar_subset_gitattributes

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "gitattributes",
		Extensions:     []string{".gitattributes"},
		Language:       GitattributesLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Gitattributes,
	})
}
