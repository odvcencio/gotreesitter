//go:build !grammar_subset || grammar_subset_hyprlang

package grammarruntime

import "sync"

var hyprlangRuntimeOnce sync.Once

// RegisterHyprlangSupport registers the runtime support for hyprlang.
func RegisterHyprlangSupport() {
	hyprlangRuntimeOnce.Do(func() {
		registerHyprlangLexExact()
	})
}
