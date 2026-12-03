//go:build !grammar_subset || grammar_subset_odin

package grammarruntime

import "sync"

var odinRuntimeOnce sync.Once

// RegisterOdinSupport registers the runtime support for odin.
func RegisterOdinSupport() {
	odinRuntimeOnce.Do(func() {
		registerOdinScanner()
		registerOdinLexExact()
		registerOdinExternalLexStates()
		RegisterExternalScanner("odin", OdinExternalScanner{})
	})
}
