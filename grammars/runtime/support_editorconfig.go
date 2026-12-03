//go:build !grammar_subset || grammar_subset_editorconfig

package grammarruntime

import "sync"

var editorconfigRuntimeOnce sync.Once

// RegisterEditorconfigSupport registers the runtime support for editorconfig.
func RegisterEditorconfigSupport() {
	editorconfigRuntimeOnce.Do(func() {
		registerEditorconfigScanner()
		registerEditorconfigLexExact()
		registerEditorconfigExternalLexStates()
		RegisterExternalScanner("editorconfig", EditorconfigExternalScanner{})
	})
}
