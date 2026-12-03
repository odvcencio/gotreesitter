//go:build !grammar_subset || grammar_subset_liquid

package grammarruntime

import "sync"

var liquidRuntimeOnce sync.Once

// RegisterLiquidSupport registers the runtime support for liquid.
func RegisterLiquidSupport() {
	liquidRuntimeOnce.Do(func() {
		registerLiquidScanner()
		registerLiquidExternalLexStates()
		RegisterExternalScanner("liquid", LiquidExternalScanner{})
	})
}
