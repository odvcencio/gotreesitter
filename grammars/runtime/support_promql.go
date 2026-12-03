//go:build !grammar_subset || grammar_subset_promql

package grammarruntime

import "sync"

var promqlRuntimeOnce sync.Once

// RegisterPromqlSupport registers the runtime support for promql.
func RegisterPromqlSupport() {
	promqlRuntimeOnce.Do(func() {
		registerPromqlLexExact()
	})
}
