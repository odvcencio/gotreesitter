//go:build !grammar_subset

package grammarruntime

import (
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/engine"
)

func TestLexerTablesCacheHitAcrossCalls(t *testing.T) {
	cases := []struct {
		name     string
		blobName string
		sample   string
		key      any
		makeTS   func([]byte, *gotreesitter.Language) (gotreesitter.TokenSource, error)
	}{
		{
			name:     "c",
			blobName: "c.bin",
			sample:   "int main(void) { return 0; }\n",
			key:      cLexerTablesKey{},
			makeTS: func(src []byte, lang *gotreesitter.Language) (gotreesitter.TokenSource, error) {
				return NewCTokenSource(src, lang)
			},
		},
		{
			name:     "java",
			blobName: "java.bin",
			sample:   "class A { int x = 1; }\n",
			key:      javaLexerTablesKey{},
			makeTS: func(src []byte, lang *gotreesitter.Language) (gotreesitter.TokenSource, error) {
				return NewJavaTokenSource(src, lang)
			},
		},
		{
			name:     "go",
			blobName: "go.bin",
			sample:   "package main\nfunc main() {}\n",
			key:      goLexerTablesKey{},
			makeTS: func(src []byte, lang *gotreesitter.Language) (gotreesitter.TokenSource, error) {
				return NewGoTokenSource(src, lang)
			},
		},
		{
			name:     "lua",
			blobName: "lua.bin",
			sample:   "local x = 1\n",
			key:      luaLexerTablesKey{},
			makeTS: func(src []byte, lang *gotreesitter.Language) (gotreesitter.TokenSource, error) {
				return NewLuaTokenSource(src, lang)
			},
		},
		{
			name:     "generic",
			blobName: "python.bin",
			sample:   "def f():\n    return 1\n",
			key:      genericLexerTablesKey{},
			makeTS: func(src []byte, lang *gotreesitter.Language) (gotreesitter.TokenSource, error) {
				return NewGenericTokenSource(src, lang)
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			PurgeEmbeddedLanguageCache()
			lang := Language(tc.blobName)
			if lang == nil {
				t.Fatalf("failed to load %s", tc.blobName)
			}
			if _, ok := engine.LanguageCacheLoad(lang, tc.key); ok {
				t.Fatalf("%s: cache unexpectedly populated before first token source", tc.name)
			}

			ts1, err := tc.makeTS([]byte(tc.sample), lang)
			if err != nil {
				t.Fatalf("%s first token source: %v", tc.name, err)
			}
			if closer, ok := ts1.(interface{ Close() }); ok {
				closer.Close()
			}
			first, ok := engine.LanguageCacheLoad(lang, tc.key)
			if !ok || first == nil {
				t.Fatalf("%s: cache missing after first token source", tc.name)
			}

			ts2, err := tc.makeTS([]byte(tc.sample), lang)
			if err != nil {
				t.Fatalf("%s second token source: %v", tc.name, err)
			}
			if closer, ok := ts2.(interface{ Close() }); ok {
				closer.Close()
			}
			second, ok := engine.LanguageCacheLoad(lang, tc.key)
			if !ok || second != first {
				t.Fatalf("%s: second token source did not reuse cached tables (%p != %p)", tc.name, second, first)
			}
		})
	}
}
