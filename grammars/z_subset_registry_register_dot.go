//go:build grammar_subset && grammar_subset_dot

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "dot",
		Extensions:     []string{".dot", ".gv"},
		Language:       DotLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Dot,
	})
}
