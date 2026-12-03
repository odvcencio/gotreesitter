//go:build !grammar_subset || grammar_subset_linkerscript

package grammarruntime

import "sync"

var linkerscriptRuntimeOnce sync.Once

// RegisterLinkerscriptSupport registers the runtime support for linkerscript.
func RegisterLinkerscriptSupport() {
	linkerscriptRuntimeOnce.Do(func() {
		registerLinkerscriptLexExact()
	})
}
