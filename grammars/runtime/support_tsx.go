//go:build !grammar_subset || grammar_subset_tsx

package grammarruntime

import "sync"

var tsxRuntimeOnce sync.Once

// RegisterTsxSupport registers the runtime support for tsx.
func RegisterTsxSupport() {
	tsxRuntimeOnce.Do(func() {
		registerTsxScanner()
		registerTsxScanMode()
		registerTsxExternalLexStates()
		RegisterExternalScanner("tsx", TsxExternalScanner{})
	})
}
