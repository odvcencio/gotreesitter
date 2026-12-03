//go:build !grammar_subset || grammar_subset_faust

package grammarruntime

import "sync"

var faustRuntimeOnce sync.Once

// RegisterFaustSupport registers the runtime support for faust.
func RegisterFaustSupport() {
	faustRuntimeOnce.Do(func() {
		registerFaustLexExact()
	})
}
