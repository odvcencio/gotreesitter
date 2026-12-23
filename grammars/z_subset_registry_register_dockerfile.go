//go:build grammar_subset && grammar_subset_dockerfile

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "dockerfile",
		Language:       DockerfileLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Dockerfile,
	})
}
