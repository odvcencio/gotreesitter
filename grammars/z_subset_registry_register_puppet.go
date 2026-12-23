//go:build grammar_subset && grammar_subset_puppet

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "puppet",
		Extensions:     []string{".pp"},
		Language:       PuppetLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Puppet,
	})
}
