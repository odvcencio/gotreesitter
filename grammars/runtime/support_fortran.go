//go:build !grammar_subset || grammar_subset_fortran

package grammarruntime

import "sync"

var fortranRuntimeOnce sync.Once

// RegisterFortranSupport registers the runtime support for fortran.
func RegisterFortranSupport() {
	fortranRuntimeOnce.Do(func() {
		registerFortranScanner()
		registerFortranLexExact()
		registerFortranExternalLexStates()
		RegisterExternalScanner("fortran", FortranExternalScanner{})
	})
}
