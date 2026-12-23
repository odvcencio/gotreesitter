//go:build grammar_subset && grammar_subset_godot_resource

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "godot_resource",
		Extensions:     []string{".tres", ".tscn"},
		Language:       GodotResourceLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Godot_resource,
	})
}
