//go:build !grammar_subset || grammar_subset_erlang

package grammarruntime

import "sync"

var erlangRuntimeOnce sync.Once

// RegisterErlangSupport registers the runtime support for erlang.
func RegisterErlangSupport() {
	erlangRuntimeOnce.Do(func() {
		registerErlangScanner()
		registerErlangLexExact()
		registerErlangExternalLexStates()
		RegisterExternalScanner("erlang", ErlangExternalScanner{})
	})
}
