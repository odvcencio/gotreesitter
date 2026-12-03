//go:build !grammar_subset || grammar_subset_firrtl

package grammarruntime

import "sync"

var firrtlRuntimeOnce sync.Once

// RegisterFirrtlSupport registers the runtime support for firrtl.
func RegisterFirrtlSupport() {
	firrtlRuntimeOnce.Do(func() {
		registerFirrtlScanner()
		registerFirrtlLexExact()
		registerFirrtlExternalLexStates()
		RegisterExternalScanner("firrtl", FirrtlExternalScanner{})
	})
}
