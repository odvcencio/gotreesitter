//go:build !grammar_subset || grammar_subset_matlab

package grammarruntime

import "sync"

var matlabRuntimeOnce sync.Once

// RegisterMatlabSupport registers the runtime support for matlab.
func RegisterMatlabSupport() {
	matlabRuntimeOnce.Do(func() {
		registerMatlabScanner()
		registerMatlabLexExact()
		registerMatlabExternalLexStates()
		RegisterExternalScanner("matlab", MatlabExternalScanner{})
	})
}
