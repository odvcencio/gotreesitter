//go:build !grammar_subset || grammar_subset_gn

package grammarruntime

import "sync"

var gnRuntimeOnce sync.Once

// RegisterGnSupport registers the runtime support for gn.
func RegisterGnSupport() {
	gnRuntimeOnce.Do(func() {
		registerGnScanner()
		registerGnExternalLexStates()
		RegisterExternalScanner("gn", GnExternalScanner{})
	})
}
