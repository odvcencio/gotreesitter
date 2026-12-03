//go:build !grammar_subset || grammar_subset_dart

package grammarruntime

import "sync"

var dartRuntimeOnce sync.Once

// RegisterDartSupport registers the runtime support for dart.
func RegisterDartSupport() {
	dartRuntimeOnce.Do(func() {
		registerDartScanner()
		registerDartLexExact()
		registerDartExternalLexStates()
		RegisterExternalScanner("dart", DartExternalScanner{})
	})
}
