//go:build !grammar_subset

package grammarruntime

import (
	"testing"

	"github.com/odvcencio/gotreesitter/internal/engine"
)

func TestGoLexerTablesCacheHitAcrossCalls(t *testing.T) {
	PurgeEmbeddedLanguageCache()
	lang := Language("go")
	if lang == nil {
		t.Fatal("failed to load go")
	}
	if _, ok := engine.LanguageCacheLoad(lang, goLexerTablesKey{}); ok {
		t.Fatal("cache unexpectedly populated before the first token source")
	}
	var first any
	for i := range 2 {
		if _, err := NewGoTokenSource([]byte("package main\nfunc main() {}\n"), lang); err != nil {
			t.Fatal(err)
		}
		tables, ok := engine.LanguageCacheLoad(lang, goLexerTablesKey{})
		if !ok || tables == nil {
			t.Fatal("cache missing after a token source")
		}
		if i == 0 {
			first = tables
		} else if tables != first {
			t.Fatalf("the second token source did not reuse the cached tables (%p != %p)", tables, first)
		}
	}
}
