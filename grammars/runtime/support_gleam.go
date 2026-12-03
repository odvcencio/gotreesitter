//go:build !grammar_subset || grammar_subset_gleam

package grammarruntime

import "sync"

var gleamRuntimeOnce sync.Once

// RegisterGleamSupport registers the runtime support for gleam.
func RegisterGleamSupport() {
	gleamRuntimeOnce.Do(func() {
		registerGleamScanner()
		registerGleamLexExact()
		registerGleamExternalLexStates()
		RegisterExternalScanner("gleam", GleamExternalScanner{})
	})
}
