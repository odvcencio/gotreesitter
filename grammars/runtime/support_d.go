//go:build !grammar_subset || grammar_subset_d

package grammarruntime

import "sync"

var dRuntimeOnce sync.Once

// RegisterDSupport registers the runtime support for d.
func RegisterDSupport() {
	dRuntimeOnce.Do(func() {
		registerDScanner()
		registerDLexExact()
		registerDExternalLexStates()
		RegisterExternalScanner("d", DExternalScanner{})
	})
}
