//go:build grammar_subset && grammar_subset_xml

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "xml",
		Extensions:     []string{".xml"},
		Language:       XmlLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Xml,
	})
}
