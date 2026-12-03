//go:build !grammar_subset || grammar_subset_fennel

package grammarruntime

import "sync"

var fennelRuntimeOnce sync.Once

// RegisterFennelSupport registers the runtime support for fennel.
func RegisterFennelSupport() {
	fennelRuntimeOnce.Do(func() {
		registerFennelScanner()
		registerFennelLexExact()
		registerFennelExternalLexStates()
		RegisterExternalScanner("fennel", FennelExternalScanner{})
	})
}
