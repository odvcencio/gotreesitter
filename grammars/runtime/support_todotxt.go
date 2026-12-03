//go:build !grammar_subset || grammar_subset_todotxt

package grammarruntime

import "sync"

var todotxtRuntimeOnce sync.Once

// RegisterTodotxtSupport registers the runtime support for todotxt.
func RegisterTodotxtSupport() {
	todotxtRuntimeOnce.Do(func() {
		registerTodotxtLexExact()
	})
}
