//go:build !grammar_subset || grammar_subset_mojo

package grammarruntime

import "sync"

var mojoRuntimeOnce sync.Once

// RegisterMojoSupport registers the runtime support for mojo.
func RegisterMojoSupport() {
	mojoRuntimeOnce.Do(func() {
		registerMojoScannerSpec()
		registerMojoScanMode()
		registerMojoLexExact()
		registerMojoExternalLexStates()
		RegisterExternalScanner("mojo", MojoExternalScanner{})
	})
}
