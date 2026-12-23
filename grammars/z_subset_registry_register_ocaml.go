//go:build grammar_subset && grammar_subset_ocaml

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "ocaml",
		Extensions:     []string{".ml", ".mli"},
		Language:       OcamlLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Ocaml,
	})
}
