//go:build !grammar_subset || grammar_subset_scss

package grammarruntime

import "sync"

var scssRuntimeOnce sync.Once

// RegisterScssSupport registers the runtime support for scss.
func RegisterScssSupport() {
	scssRuntimeOnce.Do(func() {
		registerScssScanner()
		registerScssLexExact()
		RegisterExternalScanner("scss", ScssExternalScanner{})
		RegisterExternalLexStates("scss", [][]bool{
			{false, false, false, false},
			{true, true, true, true},
			{false, true, false, false},
			{true, true, false, true},
			{true, true, false, false},
			{false, false, false, true},
		})
	})
}
