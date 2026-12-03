//go:build !grammar_subset || grammar_subset_just

package grammarruntime

import "sync"

var justRuntimeOnce sync.Once

// RegisterJustSupport registers the runtime support for just.
func RegisterJustSupport() {
	justRuntimeOnce.Do(func() {
		registerJustScanner()
		registerJustLexExact()
		registerJustExternalLexStates()
		RegisterExternalScanner("just", JustExternalScanner{})
	})
}
