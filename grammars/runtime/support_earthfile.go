//go:build !grammar_subset || grammar_subset_earthfile

package grammarruntime

import "sync"

var earthfileRuntimeOnce sync.Once

// RegisterEarthfileSupport registers the runtime support for earthfile.
func RegisterEarthfileSupport() {
	earthfileRuntimeOnce.Do(func() {
		registerEarthfileScanner()
		registerEarthfileExternalLexStates()
		RegisterExternalScanner("earthfile", EarthfileExternalScanner{})
	})
}
