//go:build !grammar_subset || grammar_subset_r

package grammarruntime

import "sync"

var rRuntimeOnce sync.Once

// RegisterRSupport registers the runtime support for r.
func RegisterRSupport() {
	rRuntimeOnce.Do(func() {
		registerRScanner()
		registerRLexExact()
		registerRExternalLexStates()
		RegisterExternalScanner("r", RExternalScanner{})
	})
}
