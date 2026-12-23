//go:build grammar_subset && grammar_subset_yaml

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "yaml",
		Extensions:     []string{".yaml", ".yml"},
		Language:       YamlLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Yaml,
	})
}
