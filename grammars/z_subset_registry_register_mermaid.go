//go:build grammar_subset && grammar_subset_mermaid

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "mermaid",
		Extensions:     []string{".mmd", ".mermaid"},
		Language:       MermaidLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Mermaid,
	})
}
