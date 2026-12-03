//go:build !grammar_subset || grammar_subset_gomod

package grammarruntime

import "sync"

var gomodRuntimeOnce sync.Once

// RegisterGomodSupport registers the runtime support for gomod.
func RegisterGomodSupport() {
	gomodRuntimeOnce.Do(func() {
		registerGomodLexExact()
	})
}
