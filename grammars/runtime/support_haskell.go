//go:build !grammar_subset || grammar_subset_haskell

package grammarruntime

import "sync"

var haskellRuntimeOnce sync.Once

// RegisterHaskellSupport registers the runtime support for haskell.
func RegisterHaskellSupport() {
	haskellRuntimeOnce.Do(func() {
		registerHaskellScanner()
		registerHaskellLexExact()
		RegisterExternalScanner("haskell", HaskellExternalScanner{})
	})
}
