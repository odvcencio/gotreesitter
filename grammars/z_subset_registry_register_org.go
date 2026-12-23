//go:build grammar_subset && grammar_subset_org

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "org",
		Extensions:     []string{".org"},
		Language:       OrgLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Org,
	})
}
