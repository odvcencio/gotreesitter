//go:build !grammar_subset || grammar_subset_brightscript

package grammarruntime

import "sync"

var brightscriptRuntimeOnce sync.Once

// RegisterBrightscriptSupport registers the runtime support for brightscript.
func RegisterBrightscriptSupport() {
	brightscriptRuntimeOnce.Do(func() {
		registerBrightscriptLexExact()
	})
}
