//go:build !grammar_subset || grammar_subset_purescript

package grammarruntime

import "sync"

var purescriptRuntimeOnce sync.Once

// RegisterPurescriptSupport registers the runtime support for purescript.
func RegisterPurescriptSupport() {
	purescriptRuntimeOnce.Do(func() {
		registerPurescriptScanner()
		registerPurescriptExternalLexStates()
		RegisterExternalScanner("purescript", PurescriptExternalScanner{})
	})
}
