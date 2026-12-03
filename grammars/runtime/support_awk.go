//go:build !grammar_subset || grammar_subset_awk

package grammarruntime

import "sync"

var awkRuntimeOnce sync.Once

// RegisterAwkSupport registers the runtime support for awk.
func RegisterAwkSupport() {
	awkRuntimeOnce.Do(func() {
		registerAwkScanner()
		registerAwkLexExact()
		registerAwkExternalLexStates()
		RegisterExternalScanner("awk", AwkExternalScanner{})
	})
}
