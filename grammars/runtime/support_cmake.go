//go:build !grammar_subset || grammar_subset_cmake

package grammarruntime

import "sync"

var cmakeRuntimeOnce sync.Once

// RegisterCmakeSupport registers the runtime support for cmake.
func RegisterCmakeSupport() {
	cmakeRuntimeOnce.Do(func() {
		registerCmakeScanner()
		registerCmakeLexExact()
		registerCmakeExternalLexStates()
		RegisterExternalScanner("cmake", CmakeExternalScanner{})
	})
}
