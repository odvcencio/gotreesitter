//go:build grammar_subset && grammar_subset_markdown

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "markdown",
		Extensions:     []string{".md"},
		Language:       MarkdownLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Markdown,
	})
}
