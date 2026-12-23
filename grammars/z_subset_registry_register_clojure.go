//go:build grammar_subset && grammar_subset_clojure

package grammars

import "github.com/odvcencio/gotreesitter/grammars/internal/highlightqueries"

func init() {
	Register(LangEntry{
		Name:           "clojure",
		Extensions:     []string{".clj", ".cljs", ".cljc", ".edn"},
		Language:       ClojureLanguage,
		GrammarSource:  GrammarSourceTS2GoBlob,
		HighlightQuery: highlightqueries.Clojure,
	})
}
