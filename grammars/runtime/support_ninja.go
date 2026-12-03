//go:build !grammar_subset || grammar_subset_ninja

package grammarruntime

import "sync"

var ninjaRuntimeOnce sync.Once

// RegisterNinjaSupport registers the runtime support for ninja.
func RegisterNinjaSupport() {
	ninjaRuntimeOnce.Do(func() {
		registerNinjaLexExact()
	})
}
