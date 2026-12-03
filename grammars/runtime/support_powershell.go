//go:build !grammar_subset || grammar_subset_powershell

package grammarruntime

import "sync"

var powershellRuntimeOnce sync.Once

// RegisterPowershellSupport registers the runtime support for powershell.
func RegisterPowershellSupport() {
	powershellRuntimeOnce.Do(func() {
		registerPowershellScanner()
		registerPowershellLexExact()
		registerPowershellExternalLexStates()
		RegisterExternalScanner("powershell", PowershellExternalScanner{})
	})
}
