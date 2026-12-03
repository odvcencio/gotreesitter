//go:build !grammar_subset || grammar_subset_starlark

package grammarruntime

import "sync"

var starlarkRuntimeOnce sync.Once

// RegisterStarlarkSupport registers the runtime support for starlark.
func RegisterStarlarkSupport() {
	starlarkRuntimeOnce.Do(func() {
		registerStarlarkScannerSpec()
		registerStarlarkScanMode()
		registerStarlarkLexExact()
		registerStarlarkExternalLexStates()
		RegisterExternalScanner("starlark", StarlarkExternalScanner{})
	})
}
