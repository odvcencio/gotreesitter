//go:build !grammar_subset || grammar_subset_rust

package grammarruntime

import "sync"

var rustRuntimeOnce sync.Once

// RegisterRustSupport registers the runtime support for rust.
func RegisterRustSupport() {
	rustRuntimeOnce.Do(func() {
		registerRustScanner()
		registerRustLexExact()
		registerRustExternalLexStates()
		RegisterExternalScanner("rust", RustExternalScanner{})
	})
}
