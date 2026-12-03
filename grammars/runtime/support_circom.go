//go:build !grammar_subset || grammar_subset_circom

package grammarruntime

import "sync"

var circomRuntimeOnce sync.Once

// RegisterCircomSupport registers the runtime support for circom.
func RegisterCircomSupport() {
	circomRuntimeOnce.Do(func() {
		registerCircomLexExact()
	})
}
