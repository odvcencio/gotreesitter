//go:build !grammar_subset || grammar_subset_ron

package grammarruntime

import "sync"

var ronRuntimeOnce sync.Once

// RegisterRonSupport registers the runtime support for ron.
func RegisterRonSupport() {
	ronRuntimeOnce.Do(func() {
		registerRonScanner()
		registerRonLexExact()
		registerRonExternalLexStates()
		RegisterExternalScanner("ron", RonExternalScanner{})
	})
}
