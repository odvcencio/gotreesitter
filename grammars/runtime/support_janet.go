//go:build !grammar_subset || grammar_subset_janet

package grammarruntime

import "sync"

var janetRuntimeOnce sync.Once

// RegisterJanetSupport registers the runtime support for janet.
func RegisterJanetSupport() {
	janetRuntimeOnce.Do(func() {
		registerJanetScanner()
		registerJanetLexExact()
		registerJanetExternalLexStates()
		RegisterExternalScanner("janet", JanetExternalScanner{})
	})
}
