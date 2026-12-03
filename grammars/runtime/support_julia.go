//go:build !grammar_subset || grammar_subset_julia

package grammarruntime

import "sync"

var juliaRuntimeOnce sync.Once

// RegisterJuliaSupport registers the runtime support for julia.
func RegisterJuliaSupport() {
	juliaRuntimeOnce.Do(func() {
		registerJuliaScanner()
		registerJuliaLexExact()
		registerJuliaExternalLexStates()
		RegisterExternalScanner("julia", JuliaExternalScanner{})
	})
}
