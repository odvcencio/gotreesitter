//go:build grammar_subset && grammar_subset_markdown_inline

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "markdown_inline",
		Language:       MarkdownInlineLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Markdown_inline,
	})
}
