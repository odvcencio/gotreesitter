//go:build !grammar_subset || grammar_subset_wolfram

package grammarruntime

import "sync"

var wolframRuntimeOnce sync.Once

// RegisterWolframSupport registers the runtime support for wolfram.
func RegisterWolframSupport() {
	wolframRuntimeOnce.Do(func() {
		registerWolframScanner()
		registerWolframLexExact()
		RegisterExternalScanner("wolfram", WolframExternalScanner{})
	})
}
