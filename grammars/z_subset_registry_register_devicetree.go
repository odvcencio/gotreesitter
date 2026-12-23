//go:build grammar_subset && grammar_subset_devicetree

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "devicetree",
		Extensions:     []string{".dts", ".dtsi"},
		Language:       DevicetreeLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Devicetree,
	})
}
