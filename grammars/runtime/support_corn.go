//go:build !grammar_subset || grammar_subset_corn

package grammarruntime

import "sync"

var cornRuntimeOnce sync.Once

// RegisterCornSupport registers the runtime support for corn.
func RegisterCornSupport() {
	cornRuntimeOnce.Do(func() {
		registerCornLexExact()
	})
}
