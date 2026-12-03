//go:build !grammar_subset || grammar_subset_uxntal

package grammarruntime

import "sync"

var uxntalRuntimeOnce sync.Once

// RegisterUxntalSupport registers the runtime support for uxntal.
func RegisterUxntalSupport() {
	uxntalRuntimeOnce.Do(func() {
		registerUxntalScanner()
		registerUxntalExternalLexStates()
		RegisterExternalScanner("uxntal", UxntalExternalScanner{})
	})
}
