//go:build !grammar_subset || grammar_subset_luau

package grammarruntime

import "sync"

var luauRuntimeOnce sync.Once

// RegisterLuauSupport registers the runtime support for luau.
func RegisterLuauSupport() {
	luauRuntimeOnce.Do(func() {
		registerLuauScanner()
		registerLuauLexExact()
		registerLuauExternalLexStates()
		RegisterExternalScanner("luau", LuauExternalScanner{})
	})
}
