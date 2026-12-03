//go:build !grammar_subset || grammar_subset_eex

package grammarruntime

import "sync"

var eexRuntimeOnce sync.Once

// RegisterEexSupport registers the runtime support for eex.
func RegisterEexSupport() {
	eexRuntimeOnce.Do(func() {
		registerEexLexExact()
	})
}
