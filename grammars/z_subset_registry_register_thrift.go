//go:build grammar_subset && grammar_subset_thrift

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "thrift",
		Extensions:     []string{".thrift"},
		Language:       ThriftLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Thrift,
	})
}
