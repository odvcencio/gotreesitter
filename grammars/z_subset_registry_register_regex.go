//go:build grammar_subset && grammar_subset_regex

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "regex",
		Extensions:     []string{".regex"},
		Language:       RegexLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Regex,
	})
}
