//go:build !grammar_subset || grammar_subset_elisp

package grammarruntime

import "sync"

var elispRuntimeOnce sync.Once

// RegisterElispSupport registers the runtime support for elisp.
func RegisterElispSupport() {
	elispRuntimeOnce.Do(func() {
		registerElispLexExact()
	})
}
