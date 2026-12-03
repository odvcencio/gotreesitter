//go:build !grammar_subset || grammar_subset_pascal

package grammarruntime

import "sync"

var pascalRuntimeOnce sync.Once

// RegisterPascalSupport registers the runtime support for pascal.
func RegisterPascalSupport() {
	pascalRuntimeOnce.Do(func() {
		registerPascalLexExact()
	})
}
