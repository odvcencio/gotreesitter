//go:build !grammar_subset || grammar_subset_cpon

package grammarruntime

import "sync"

var cponRuntimeOnce sync.Once

// RegisterCponSupport registers the runtime support for cpon.
func RegisterCponSupport() {
	cponRuntimeOnce.Do(func() {
		registerCponLexExact()
	})
}
