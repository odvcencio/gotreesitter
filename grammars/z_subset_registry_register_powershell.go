//go:build grammar_subset && grammar_subset_powershell

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "powershell",
		Extensions:     []string{".ps1", ".psm1", ".psd1"},
		Language:       PowershellLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Powershell,
	})
}
