//go:build !grammar_subset || grammar_subset_less

package grammarruntime

import "sync"

var lessRuntimeOnce sync.Once

// RegisterLessSupport registers the runtime support for less.
func RegisterLessSupport() {
	lessRuntimeOnce.Do(func() {
		registerLessScanner()
		registerLessLexExact()
		registerLessExternalLexStates()
		RegisterExternalScanner("less", LessExternalScanner{})
	})
}
