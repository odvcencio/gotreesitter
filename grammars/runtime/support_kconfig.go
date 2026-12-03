//go:build !grammar_subset || grammar_subset_kconfig

package grammarruntime

import "sync"

var kconfigRuntimeOnce sync.Once

// RegisterKconfigSupport registers the runtime support for kconfig.
func RegisterKconfigSupport() {
	kconfigRuntimeOnce.Do(func() {
		registerKconfigScanner()
		registerKconfigLexExact()
		registerKconfigExternalLexStates()
		RegisterExternalScanner("kconfig", KconfigExternalScanner{})
	})
}
