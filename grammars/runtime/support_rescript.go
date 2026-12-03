//go:build !grammar_subset || grammar_subset_rescript

package grammarruntime

import "sync"

var rescriptRuntimeOnce sync.Once

// RegisterRescriptSupport registers the runtime support for rescript.
func RegisterRescriptSupport() {
	rescriptRuntimeOnce.Do(func() {
		registerRescriptScanner()
		registerRescriptLexExact()
		registerRescriptExternalLexStates()
		RegisterExternalScanner("rescript", RescriptExternalScanner{})
	})
}
