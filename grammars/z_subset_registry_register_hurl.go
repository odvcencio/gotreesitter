//go:build grammar_subset && grammar_subset_hurl

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "hurl",
		Extensions:     []string{".hurl"},
		Language:       HurlLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Hurl,
	})
}
