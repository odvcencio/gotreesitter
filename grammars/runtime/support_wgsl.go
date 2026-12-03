//go:build !grammar_subset || grammar_subset_wgsl

package grammarruntime

import "sync"

var wgslRuntimeOnce sync.Once

// RegisterWgslSupport registers the runtime support for wgsl.
func RegisterWgslSupport() {
	wgslRuntimeOnce.Do(func() {
		registerWgslScanner()
		registerWgslLexExact()
		registerWgslExternalLexStates()
		RegisterExternalScanner("wgsl", WgslExternalScanner{})
	})
}
