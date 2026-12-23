//go:build grammar_subset && grammar_subset_caddy && !gotreesitter_no_copyleft

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "caddy",
		Language:       CaddyLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Caddy,
	})
}
