//go:build !grammar_subset || grammar_subset_bash

package grammarruntime

import "sync"

var bashRuntimeOnce sync.Once

// RegisterBashSupport registers the runtime support for bash.
func RegisterBashSupport() {
	bashRuntimeOnce.Do(func() {
		registerBashScanner()
		registerBashLexExact()
		registerBashExternalLexStates()
		RegisterExternalScanner("bash", BashExternalScanner{})
	})
}
