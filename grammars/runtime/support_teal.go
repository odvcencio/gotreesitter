//go:build !grammar_subset || grammar_subset_teal

package grammarruntime

import "sync"

var tealRuntimeOnce sync.Once

// RegisterTealSupport registers the runtime support for teal.
func RegisterTealSupport() {
	tealRuntimeOnce.Do(func() {
		registerTealScannerSpec()
		registerTealScanMode()
		registerTealLexExact()
		registerTealExternalLexStates()
		RegisterExternalScanner("teal", TealExternalScanner{})
	})
}
