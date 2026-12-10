package grammars

import (
	"strings"
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter"
)

func TestDropQueryPatternsUnterminatedElement(t *testing.T) {
	for _, q := range []string{
		``,
		`"abc`,
		`"abc\`,
		`(foo "unterminated`,
		`(a (b) @x`,
		`((((`,
		`) ] "`,
		"(keep) @k\n\"open",
	} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("dropQueryPatterns(%q) panicked: %v", q, r)
				}
			}()
			_ = dropQueryPatterns(q, []string{"module_name"})
			_ = endOfQueryPattern(q, 0)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("dropQueryPatterns(%q) did not finish", q)
		}
	}
	if got := dropQueryPatterns(`(a module_name) (b "x`, []string{"module_name"}); !strings.Contains(got, `(b "x`) {
		t.Errorf("kept pattern lost: %q", got)
	}
}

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
