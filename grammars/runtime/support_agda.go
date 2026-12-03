//go:build !grammar_subset || grammar_subset_agda

package grammarruntime

import "sync"

var agdaRuntimeOnce sync.Once

// RegisterAgdaSupport registers the runtime support for agda.
func RegisterAgdaSupport() {
	agdaRuntimeOnce.Do(func() {
		registerAgdaScanner()
		registerAgdaLexExact()
		RegisterExternalScanner("agda", AgdaExternalScanner{})
	})
}
