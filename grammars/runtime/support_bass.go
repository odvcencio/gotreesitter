//go:build !grammar_subset || grammar_subset_bass

package grammarruntime

import "sync"

var bassRuntimeOnce sync.Once

// RegisterBassSupport registers the runtime support for bass.
func RegisterBassSupport() {
	bassRuntimeOnce.Do(func() {
		registerBassLexExact()
	})
}
