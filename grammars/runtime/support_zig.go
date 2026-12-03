//go:build !grammar_subset || grammar_subset_zig

package grammarruntime

import "sync"

var zigRuntimeOnce sync.Once

// RegisterZigSupport registers the runtime support for zig.
func RegisterZigSupport() {
	zigRuntimeOnce.Do(func() {
		registerZigLexExact()
	})
}
