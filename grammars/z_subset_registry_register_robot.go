//go:build grammar_subset && grammar_subset_robot

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "robot",
		Extensions:     []string{".robot"},
		Language:       RobotLanguage,
		GrammarSource:  GrammarSourceGrammargenBlob,
		HighlightQuery: highlightqueries.Robot,
	})
}
