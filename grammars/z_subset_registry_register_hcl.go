//go:build grammar_subset && grammar_subset_hcl

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "hcl",
		Extensions:     []string{".hcl", ".tf", ".tfvars"},
		Language:       HclLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Hcl,
	})
}
