//go:build !grammar_subset || grammar_subset_gdscript

package grammarruntime

import "sync"

var gdscriptRuntimeOnce sync.Once

// RegisterGdscriptSupport registers the runtime support for gdscript.
func RegisterGdscriptSupport() {
	gdscriptRuntimeOnce.Do(func() {
		registerGdscriptScanner()
		registerGdscriptLexExact()
		registerGdscriptExternalLexStates()
		RegisterExternalScanner("gdscript", GdscriptExternalScanner{})
	})
}
