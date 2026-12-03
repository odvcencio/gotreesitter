//go:build !grammar_subset || grammar_subset_doxygen

package grammarruntime

import "sync"

var doxygenRuntimeOnce sync.Once

// RegisterDoxygenSupport registers the runtime support for doxygen.
func RegisterDoxygenSupport() {
	doxygenRuntimeOnce.Do(func() {
		registerDoxygenScanner()
		registerDoxygenLexExact()
		RegisterExternalScanner("doxygen", DoxygenExternalScanner{})
	})
}
