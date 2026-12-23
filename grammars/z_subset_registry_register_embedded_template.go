//go:build grammar_subset && grammar_subset_embedded_template

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "embedded_template",
		Extensions:     []string{".erb", ".ejs"},
		Language:       EmbeddedTemplateLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Embedded_template,
	})
}
