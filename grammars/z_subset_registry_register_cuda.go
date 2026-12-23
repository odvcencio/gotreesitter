//go:build grammar_subset && grammar_subset_cuda

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "cuda",
		Extensions:     []string{".cu", ".cuh"},
		Language:       CudaLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Cuda,
	})
}
