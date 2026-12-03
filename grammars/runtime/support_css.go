//go:build !grammar_subset || grammar_subset_css

package grammarruntime

import "sync"

var cssRuntimeOnce sync.Once

// RegisterCssSupport registers the runtime support for css.
func RegisterCssSupport() {
	cssRuntimeOnce.Do(func() {
		registerCssScanner()
		registerCssLexExact()
		registerCssExternalLexStates()
		RegisterExternalScanner("css", CssExternalScanner{})
	})
}
