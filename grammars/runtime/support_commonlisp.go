//go:build !grammar_subset || grammar_subset_commonlisp

package grammarruntime

import "sync"

var commonlispRuntimeOnce sync.Once

// RegisterCommonlispSupport registers the runtime support for commonlisp.
func RegisterCommonlispSupport() {
	commonlispRuntimeOnce.Do(func() {
		registerCommonlispLexExact()
	})
}
