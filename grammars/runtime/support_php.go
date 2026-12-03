//go:build !grammar_subset || grammar_subset_php

package grammarruntime

import "sync"

var phpRuntimeOnce sync.Once

// RegisterPhpSupport registers the runtime support for php.
func RegisterPhpSupport() {
	phpRuntimeOnce.Do(func() {
		registerPhpScanner()
		registerPhpLexExact()
		registerPhpExternalLexStates()
		registerPhpReservedWords()
		RegisterExternalScanner("php", PhpExternalScanner{})
	})
}
