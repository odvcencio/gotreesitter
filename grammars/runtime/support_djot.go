//go:build !grammar_subset || grammar_subset_djot

package grammarruntime

import "sync"

var djotRuntimeOnce sync.Once

// RegisterDjotSupport registers the runtime support for djot.
func RegisterDjotSupport() {
	djotRuntimeOnce.Do(func() {
		registerDjotScanner()
		registerDjotLexExact()
		RegisterExternalScanner("djot", DjotExternalScanner{})
	})
}
