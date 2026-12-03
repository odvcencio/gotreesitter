//go:build !grammar_subset || grammar_subset_perl

package grammarruntime

import "sync"

var perlRuntimeOnce sync.Once

// RegisterPerlSupport registers the runtime support for perl.
func RegisterPerlSupport() {
	perlRuntimeOnce.Do(func() {
		registerPerlScanner()
		registerPerlExternalLexStates()
		RegisterExternalScanner("perl", PerlExternalScanner{})
	})
}
