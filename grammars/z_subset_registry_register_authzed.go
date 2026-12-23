//go:build grammar_subset && grammar_subset_authzed

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "authzed",
		Extensions:     []string{".zed"},
		Language:       AuthzedLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Authzed,
	})
}
