//go:build !grammar_subset || grammar_subset_v

package grammarruntime

import "sync"

var vRuntimeOnce sync.Once

// RegisterVSupport registers the runtime support for v.
func RegisterVSupport() {
	vRuntimeOnce.Do(func() {
		registerVLexExact()
	})
}
