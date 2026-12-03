//go:build !grammar_subset || grammar_subset_pkl

package grammarruntime

import "sync"

var pklRuntimeOnce sync.Once

// RegisterPklSupport registers the runtime support for pkl.
func RegisterPklSupport() {
	pklRuntimeOnce.Do(func() {
		registerPklScanner()
		registerPklLexExact()
		registerPklExternalLexStates()
		registerPklReservedWords()
		RegisterExternalScanner("pkl", PklExternalScanner{})
	})
}
