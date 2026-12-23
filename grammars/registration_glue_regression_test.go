package grammars

import (
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func TestInferredTagsQueryDoesNotCacheMissingLanguage(t *testing.T) {
	const name = "sweep2-infer-nil-language"
	defer inferredTagsQueryCache.Delete(name)
	inferredTagsQueryCache.Delete(name)

	if got := inferredTagsQuery(LangEntry{Name: name}); got != "" {
		t.Fatalf("nil Language query = %q, want empty", got)
	}
	if got := inferredTagsQuery(LangEntry{Name: name, Language: func() *gotreesitter.Language { return nil }}); got != "" {
		t.Fatalf("nil result query = %q, want empty", got)
	}
	if _, ok := inferredTagsQueryCache.Load(name); ok {
		t.Fatal("a missing language was cached")
	}
	goEntry := DetectLanguage("x.go")
	if goEntry == nil {
		t.Skip("go grammar not registered")
	}
	if got := inferredTagsQuery(LangEntry{Name: name, Language: goEntry.Language}); got == "" {
		t.Fatal("query stayed empty after a language was supplied")
	}
}
