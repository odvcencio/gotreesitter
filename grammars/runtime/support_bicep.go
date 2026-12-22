//go:build !grammar_subset || grammar_subset_bicep

package grammarruntime

import "sync"

var bicepRuntimeOnce sync.Once

// RegisterBicepSupport registers the runtime support for bicep.
func RegisterBicepSupport() {
	bicepRuntimeOnce.Do(func() {
		registerBicepScanner()
		registerBicepExternalLexStates()
		RegisterExternalScanner("bicep", BicepExternalScanner{})
	})
}
