//go:build grammar_subset && grammar_subset_prisma

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "prisma",
		Extensions:     []string{".prisma"},
		Language:       PrismaLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Prisma,
	})
}
