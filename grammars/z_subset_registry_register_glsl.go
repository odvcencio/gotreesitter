//go:build grammar_subset && grammar_subset_glsl

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "glsl",
		Extensions:     []string{".glsl", ".vert", ".frag"},
		Language:       GlslLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Glsl,
	})
}
