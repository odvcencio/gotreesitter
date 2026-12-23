//go:build grammar_subset && grammar_subset_ssh_config

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "ssh_config",
		Language:       SshConfigLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Ssh_config,
	})
}
