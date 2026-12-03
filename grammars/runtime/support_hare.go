//go:build !grammar_subset || grammar_subset_hare

package grammarruntime

import "sync"

var hareRuntimeOnce sync.Once

// RegisterHareSupport registers the runtime support for hare.
func RegisterHareSupport() {
	hareRuntimeOnce.Do(func() {
		registerHareLexExact()
	})
}
