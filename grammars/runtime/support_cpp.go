//go:build !grammar_subset || grammar_subset_cpp

package grammarruntime

import "sync"

var cppRuntimeOnce sync.Once

// RegisterCppSupport registers the runtime support for cpp.
func RegisterCppSupport() {
	cppRuntimeOnce.Do(func() {
		registerCppScanner()
		registerCppExternalLexStates()
		RegisterExternalScanner("cpp", CppExternalScanner{})
	})
}
