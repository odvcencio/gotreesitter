//go:build !grammar_subset || grammar_subset_typescript

package grammarruntime

import "sync"

var typescriptRuntimeOnce sync.Once

// RegisterTypescriptSupport registers the runtime support for typescript.
func RegisterTypescriptSupport() {
	typescriptRuntimeOnce.Do(func() {
		registerTypescriptScanner()
		registerTypescriptScanMode()
		registerTypescriptExternalLexStates()
		RegisterExternalScanner("typescript", TypeScriptExternalScanner{})
	})
}
