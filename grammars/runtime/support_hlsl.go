//go:build !grammar_subset || grammar_subset_hlsl

package grammarruntime

import "sync"

var hlslRuntimeOnce sync.Once

// RegisterHlslSupport registers the runtime support for hlsl.
func RegisterHlslSupport() {
	hlslRuntimeOnce.Do(func() {
		registerHlslScanner()
		registerHlslLexExact()
		registerHlslExternalLexStates()
		RegisterExternalScanner("hlsl", HlslExternalScanner{})
	})
}
