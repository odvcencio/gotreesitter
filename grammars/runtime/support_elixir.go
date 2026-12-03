//go:build !grammar_subset || grammar_subset_elixir

package grammarruntime

import "sync"

var elixirRuntimeOnce sync.Once

// RegisterElixirSupport registers the runtime support for elixir.
func RegisterElixirSupport() {
	elixirRuntimeOnce.Do(func() {
		registerElixirScanner()
		registerElixirLexExact()
		registerElixirExternalLexStates()
		RegisterExternalScanner("elixir", ElixirExternalScanner{})
	})
}
