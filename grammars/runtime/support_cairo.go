//go:build !grammar_subset || grammar_subset_cairo

package grammarruntime

import "sync"

var cairoRuntimeOnce sync.Once

// RegisterCairoSupport registers the runtime support for cairo.
func RegisterCairoSupport() {
	cairoRuntimeOnce.Do(func() {
		registerCairoScanner()
		registerCairoLexExact()
		registerCairoExternalLexStates()
		RegisterExternalScanner("cairo", CairoExternalScanner{})
	})
}
