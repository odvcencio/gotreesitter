//go:build !grammar_subset || grammar_subset_fish

package grammarruntime

import "sync"

var fishRuntimeOnce sync.Once

// RegisterFishSupport registers the runtime support for fish.
func RegisterFishSupport() {
	fishRuntimeOnce.Do(func() {
		registerFishScanner()
		RegisterExternalScanner("fish", FishExternalScanner{})
	})
}
