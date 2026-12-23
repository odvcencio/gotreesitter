//go:build grammar_subset && grammar_subset_sql

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "sql",
		Extensions:     []string{".sql"},
		Language:       SqlLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Sql,
	})
}
