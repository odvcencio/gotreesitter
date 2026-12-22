//go:build !grammar_subset

package grammars

import (
	"runtime"
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter"
)

func waitForFinalizer(t *testing.T, done <-chan struct{}, label string) {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		runtime.GC()
		select {
		case <-done:
			return
		case <-deadline.C:
			t.Fatalf("%s: Language.SymbolMetadata backing array was still retained after PurgeEmbeddedLanguageCache", label)
		case <-ticker.C:
		}
	}
}

//go:noinline
func highlightWithSentinel(t *testing.T, name, sample string, done chan<- struct{}) {
	t.Helper()
	entry := DetectLanguageByName(name)
	if entry == nil {
		t.Fatalf("language %q not found", name)
	}
	lang := entry.Language()
	if lang == nil || len(lang.SymbolMetadata) == 0 {
		t.Fatalf("language %q has no SymbolMetadata", name)
	}
	runtime.SetFinalizer(&lang.SymbolMetadata[0], func(*gotreesitter.SymbolMetadata) {
		close(done)
	})
	h, err := entry.NewHighlighter()
	if err != nil {
		t.Fatalf("%s NewHighlighter: %v", name, err)
	}
	if len(h.Highlight([]byte(sample))) == 0 {
		t.Fatalf("%s Highlight produced no ranges", name)
	}
	runtime.KeepAlive(lang)
	runtime.KeepAlive(h)
}

func TestPurgeEmbeddedLanguageCacheFreesHighlightedLanguages(t *testing.T) {
	cases := []struct {
		name   string
		sample string
	}{
		{"c", "#include <stdio.h>\nint main(void) { printf(\"hi\\n\"); return 0; }\n"},
		{"cpp", "#include <iostream>\nint main() { std::cout << \"hi\\n\"; return 0; }\n"},
		{"java", "class A { public static void main(String[] a) { System.out.println(\"hi\"); } }\n"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			PurgeEmbeddedLanguageCache()
			done := make(chan struct{})
			highlightWithSentinel(t, tc.name, tc.sample, done)
			PurgeEmbeddedLanguageCache()
			waitForFinalizer(t, done, tc.name)
		})
	}
}

//go:noinline
func tokenSourceWithSentinel(
	t *testing.T,
	name string,
	sample string,
	makeTS func([]byte, *gotreesitter.Language) (gotreesitter.TokenSource, error),
	done chan<- struct{},
) {
	t.Helper()
	entry := DetectLanguageByName(name)
	if entry == nil {
		t.Fatalf("language %q not found", name)
	}
	lang := entry.Language()
	if lang == nil || len(lang.SymbolMetadata) == 0 {
		t.Fatalf("language %q has no SymbolMetadata", name)
	}
	runtime.SetFinalizer(&lang.SymbolMetadata[0], func(*gotreesitter.SymbolMetadata) {
		close(done)
	})
	ts, err := makeTS([]byte(sample), lang)
	if err != nil {
		t.Fatalf("%s token source: %v", name, err)
	}
	_ = ts.Next()
	if closer, ok := ts.(interface{ Close() }); ok {
		closer.Close()
	}
	runtime.KeepAlive(lang)
	runtime.KeepAlive(ts)
}

func TestTokenSourceLexerTablesDoNotRetainLanguage(t *testing.T) {
	cases := []struct {
		name   string
		sample string
		makeTS func([]byte, *gotreesitter.Language) (gotreesitter.TokenSource, error)
	}{
		{
			name:   "c",
			sample: "int main(void) { return 0; }\n",
			makeTS: func(src []byte, lang *gotreesitter.Language) (gotreesitter.TokenSource, error) {
				return NewCTokenSource(src, lang)
			},
		},
		{
			name:   "cpp",
			sample: "int main() { return 0; }\n",
			makeTS: func(src []byte, lang *gotreesitter.Language) (gotreesitter.TokenSource, error) {
				return NewCTokenSource(src, lang)
			},
		},
		{
			name:   "java",
			sample: "class A { int x = 1; }\n",
			makeTS: func(src []byte, lang *gotreesitter.Language) (gotreesitter.TokenSource, error) {
				return NewJavaTokenSource(src, lang)
			},
		},
		{
			name:   "go",
			sample: "package main\nfunc main() {}\n",
			makeTS: func(src []byte, lang *gotreesitter.Language) (gotreesitter.TokenSource, error) {
				return NewGoTokenSource(src, lang)
			},
		},
		{
			name:   "lua",
			sample: "local x = 1\n",
			makeTS: func(src []byte, lang *gotreesitter.Language) (gotreesitter.TokenSource, error) {
				return NewLuaTokenSource(src, lang)
			},
		},
		{
			name:   "python",
			sample: "def f():\n    return 1\n",
			makeTS: func(src []byte, lang *gotreesitter.Language) (gotreesitter.TokenSource, error) {
				return NewGenericTokenSource(src, lang)
			},
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			PurgeEmbeddedLanguageCache()
			done := make(chan struct{})
			tokenSourceWithSentinel(t, tc.name, tc.sample, tc.makeTS, done)
			PurgeEmbeddedLanguageCache()
			waitForFinalizer(t, done, tc.name)
		})
	}
}
