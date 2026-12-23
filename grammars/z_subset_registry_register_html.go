//go:build grammar_subset && grammar_subset_html

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "html",
		Extensions:     []string{".html", ".htm"},
		Language:       HtmlLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Html,
	})
}
