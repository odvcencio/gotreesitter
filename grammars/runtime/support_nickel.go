//go:build !grammar_subset || grammar_subset_nickel

package grammarruntime

import "sync"

var nickelRuntimeOnce sync.Once

// RegisterNickelSupport registers the runtime support for nickel.
func RegisterNickelSupport() {
	nickelRuntimeOnce.Do(func() {
		registerNickelScanner()
		registerNickelExternalLexStates()
		RegisterExternalScanner("nickel", NickelExternalScanner{})
	})
}
