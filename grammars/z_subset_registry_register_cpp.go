//go:build grammar_subset && grammar_subset_cpp

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "cpp",
		Extensions:     []string{".cc", ".cpp", ".cxx", ".hpp", ".hh", ".hxx", ".h"},
		Language:       CppLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Cpp,
	})
}
