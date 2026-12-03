//go:build !grammar_subset || grammar_subset_vimdoc

package grammarruntime

import "sync"

var vimdocRuntimeOnce sync.Once

// RegisterVimdocSupport registers the runtime support for vimdoc.
func RegisterVimdocSupport() {
	vimdocRuntimeOnce.Do(func() {
		registerVimdocLexExact()
	})
}
