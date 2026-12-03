//go:build !grammar_subset || grammar_subset_prolog

package grammarruntime

import "sync"

var prologRuntimeOnce sync.Once

// RegisterPrologSupport registers the runtime support for prolog.
func RegisterPrologSupport() {
	prologRuntimeOnce.Do(func() {
		registerPrologLexExact()
	})
}
