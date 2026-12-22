package grammars

import (
	"strings"

	"github.com/odvcencio/gotreesitter"
	grammarruntime "github.com/odvcencio/gotreesitter/grammars/runtime"
)

func init() {
	grammarruntime.RegisterCatalog(func(name string) ([]byte, func(), error) {
		// When this build leaves a language out, its standalone package supplies
		// the blob, if the program imports it.
		language := strings.TrimSuffix(name, ".bin")
		if !copyleftLanguageAllowed(language) {
			// An external blob folder can hold the table, but the build tag leaves
			// the grammar out, and its external scanner with it.
			return nil, nil, nil
		}
		blob, err := readGrammarBlob(name)
		if err != nil && !compileTimeLanguageEnabled(language) {
			return nil, nil, nil
		}
		return blob.data, blob.release, err
	}, func(name string) string {
		if entry := DetectLanguageByName(name); entry != nil {
			return entry.Name
		}
		return ""
	})
}

func loadEmbeddedLanguage(name string) *gotreesitter.Language  { return grammarruntime.Language(name) }
func loadPreferredLanguage(name string) *gotreesitter.Language { return grammarruntime.Language(name) }
func defaultTokenSourceFactory(name string) func([]byte, *gotreesitter.Language) gotreesitter.TokenSource {
	return grammarruntime.TokenSourceFactory(name)
}
