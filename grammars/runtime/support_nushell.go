//go:build !grammar_subset || grammar_subset_nushell

package grammarruntime

import "sync"

var nushellRuntimeOnce sync.Once

// RegisterNushellSupport registers the runtime support for nushell.
func RegisterNushellSupport() {
	nushellRuntimeOnce.Do(func() {
		registerNushellScanner()
		registerNushellLexExact()
		registerNushellExternalLexStates()
		RegisterExternalScanner("nushell", NushellExternalScanner{})
	})
}
