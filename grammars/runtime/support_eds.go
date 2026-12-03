//go:build !grammar_subset || grammar_subset_eds

package grammarruntime

import "sync"

var edsRuntimeOnce sync.Once

// RegisterEdsSupport registers the runtime support for eds.
func RegisterEdsSupport() {
	edsRuntimeOnce.Do(func() {
		registerEdsLexExact()
	})
}
