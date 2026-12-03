//go:build !grammar_subset || grammar_subset_ada

package grammarruntime

import "sync"

var adaRuntimeOnce sync.Once

// RegisterAdaSupport registers the runtime support for ada.
func RegisterAdaSupport() {
	adaRuntimeOnce.Do(func() {
		registerAdaLexExact()
	})
}
