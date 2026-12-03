//go:build !grammar_subset || grammar_subset_astro

package grammarruntime

import "sync"

var astroRuntimeOnce sync.Once

// RegisterAstroSupport registers the runtime support for astro.
func RegisterAstroSupport() {
	astroRuntimeOnce.Do(func() {
		registerAstroScanner()
		registerAstroLexExact()
		registerAstroExternalLexStates()
		RegisterExternalScanner("astro", AstroExternalScanner{})
	})
}
