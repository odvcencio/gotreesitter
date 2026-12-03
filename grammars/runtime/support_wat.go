//go:build !grammar_subset || grammar_subset_wat

package grammarruntime

import "sync"

var watRuntimeOnce sync.Once

// RegisterWatSupport registers the runtime support for wat.
func RegisterWatSupport() {
	watRuntimeOnce.Do(func() {
		registerWatLexExact()
	})
}
