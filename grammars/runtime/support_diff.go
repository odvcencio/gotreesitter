//go:build !grammar_subset || grammar_subset_diff

package grammarruntime

import "sync"

var diffRuntimeOnce sync.Once

// RegisterDiffSupport registers the runtime support for diff.
func RegisterDiffSupport() {
	diffRuntimeOnce.Do(func() {
		registerDiffLexExact()
	})
}
