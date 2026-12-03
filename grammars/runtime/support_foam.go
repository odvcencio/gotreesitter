//go:build !grammar_subset || grammar_subset_foam

package grammarruntime

import "sync"

var foamRuntimeOnce sync.Once

// RegisterFoamSupport registers the runtime support for foam.
func RegisterFoamSupport() {
	foamRuntimeOnce.Do(func() {
		registerFoamScanner()
		registerFoamLexExact()
		registerFoamExternalLexStates()
		RegisterExternalScanner("foam", FoamExternalScanner{})
	})
}
