//go:build grammar_subset && grammar_subset_proto

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "proto",
		Extensions:     []string{".proto"},
		Language:       ProtoLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Proto,
	})
}
