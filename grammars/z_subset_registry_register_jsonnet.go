//go:build grammar_subset && grammar_subset_jsonnet

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "jsonnet",
		Extensions:     []string{".jsonnet", ".libsonnet"},
		Language:       JsonnetLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Jsonnet,
	})
}
