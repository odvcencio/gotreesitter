//go:build !grammar_subset || grammar_subset_blade

package grammarruntime

import "sync"

var bladeRuntimeOnce sync.Once

// RegisterBladeSupport registers the runtime support for blade.
func RegisterBladeSupport() {
	bladeRuntimeOnce.Do(func() {
		registerBladeScanner()
		registerBladeLexExact()
		registerBladeExternalLexStates()
		RegisterExternalScanner("blade", BladeExternalScanner{})
	})
}
