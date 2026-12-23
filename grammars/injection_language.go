//go:build !grammar_subset

package grammars

import (
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// injectedLanguageEntry finds the grammar for the name that a document gives to a piece
// of code in it. The name can be that of the language ("kotlin"), an alias ("c++") or a
// file extension ("kt").
func injectedLanguageEntry(name string) *LangEntry {
	switch name {
	case "":
		return nil
	case "txt": // plain text, but also an extension of Vim help files
		return nil
	case "fs": // F#, but also an extension of Forth
		name = "fsharp"
	case "pcss", "postcss":
		name = "css"
	}
	if entry := DetectLanguageByName(name); entry != nil {
		return entry
	}
	return DetectLanguage("code." + name)
}

// resolveInjectedLanguage is the gotreesitter.HighlighterInjectionResolver of all
// grammars that this package registers injections for.
func resolveInjectedLanguage(hint string) (lang *gotreesitter.Language, highlightQuery string, tokenSourceFactory func(source []byte) gotreesitter.TokenSource, ok bool) {
	entry := injectedLanguageEntry(strings.TrimSpace(strings.ToLower(hint)))
	if entry == nil || strings.TrimSpace(entry.HighlightQuery) == "" {
		return nil, "", nil, false
	}

	lang = entry.Language()
	if lang == nil {
		return nil, "", nil, false
	}

	if entry.TokenSourceFactory != nil {
		factory := entry.TokenSourceFactory
		tokenSourceFactory = func(source []byte) gotreesitter.TokenSource {
			return factory(source, lang)
		}
	}

	return lang, entry.HighlightQuery, tokenSourceFactory, true
}
