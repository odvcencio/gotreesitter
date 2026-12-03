//go:build !grammar_subset || grammar_subset_lua

package grammarruntime

import "sync"

var luaRuntimeOnce sync.Once

// RegisterLuaSupport registers the runtime support for lua.
func RegisterLuaSupport() {
	luaRuntimeOnce.Do(func() {
		registerLuaScanner()
		registerLuaLexExact()
		RegisterExternalScanner("lua", LuaExternalScanner{})
		RegisterExternalLexStates("lua", luaExternalLexStates)
	})
}
