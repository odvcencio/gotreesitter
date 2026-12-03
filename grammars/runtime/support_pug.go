//go:build !grammar_subset || grammar_subset_pug

package grammarruntime

import "sync"

var pugRuntimeOnce sync.Once

// RegisterPugSupport registers the runtime support for pug.
func RegisterPugSupport() {
	pugRuntimeOnce.Do(func() {
		registerPugScanner()
		registerPugLexExact()
		registerPugExternalLexStates()
		RegisterExternalScanner("pug", PugExternalScanner{})
	})
}
