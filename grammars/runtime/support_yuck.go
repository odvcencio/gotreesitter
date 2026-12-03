//go:build !grammar_subset || grammar_subset_yuck

package grammarruntime

import "sync"

var yuckRuntimeOnce sync.Once

// RegisterYuckSupport registers the runtime support for yuck.
func RegisterYuckSupport() {
	yuckRuntimeOnce.Do(func() {
		registerYuckScanner()
		registerYuckLexExact()
		RegisterExternalScanner("yuck", YuckExternalScanner{})
	})
}
