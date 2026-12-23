//go:build grammar_subset && grammar_subset_toml

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "toml",
		Extensions:     []string{".toml"},
		Language:       TomlLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Toml,
	})
}
