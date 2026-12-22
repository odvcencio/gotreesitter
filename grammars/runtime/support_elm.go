//go:build !grammar_subset || grammar_subset_elm

package grammarruntime

import "sync"

var elmRuntimeOnce sync.Once

// RegisterElmSupport registers the runtime support for elm.
func RegisterElmSupport() {
	elmRuntimeOnce.Do(func() {
		registerElmScanner()
		registerElmExternalLexStates()
		RegisterExternalScanner("elm", ElmExternalScanner{})
	})
}
