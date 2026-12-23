//go:build grammar_subset && grammar_subset_facility

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "facility",
		Extensions:     []string{".fac"},
		Language:       FacilityLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Facility,
	})
}
