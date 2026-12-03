//go:build !grammar_subset || grammar_subset_ql

package grammarruntime

import "sync"

var qlRuntimeOnce sync.Once

// RegisterQlSupport registers the runtime support for ql.
func RegisterQlSupport() {
	qlRuntimeOnce.Do(func() {
		registerQlLexExact()
	})
}
