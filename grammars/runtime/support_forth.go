//go:build !grammar_subset || grammar_subset_forth

package grammarruntime

import "sync"

var forthRuntimeOnce sync.Once

// RegisterForthSupport registers the runtime support for forth.
func RegisterForthSupport() {
	forthRuntimeOnce.Do(func() {
		registerForthLexExact()
	})
}
